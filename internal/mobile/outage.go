package mobile

import (
	"sync"

	"github.com/egoist/mygo/ui"

	"nelan/internal/device"
	"nelan/internal/mobile/peers"
)

// The OS may deliver an action while the previous screen is being destroyed.
// Store the latest outage in the application. The channel is only a wakeup,
// so an unread callback can never evict a more recent outage.
type outageInbox struct {
	mu      sync.Mutex
	wake    chan struct{}
	event   device.Notification
	request *peers.RecoveryRequest
	retired uint64
	tapped  bool

	show   func(device.Notification, func(device.ExitSelection, string))
	retire func(uint64)
}

func (q *outageInbox) signal() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (a *phoneApp) notify(n device.Notification) {
	if !n.Blocked || n.PeerID == "" || n.Revision == 0 || a.mesh == nil || a.mesh.Selection() != n.ExitSelection {
		return
	}
	q := &a.alerts
	q.mu.Lock()
	if n.Revision <= q.retired || n.Revision <= q.event.Revision {
		q.mu.Unlock()
		return
	}
	q.event, q.request, q.tapped = n, nil, false
	q.mu.Unlock()
	q.signal()
	// Showing a notification can wait for permission. The in-app banner and
	// device page must continue to work when it is denied or unavailable.
	if q.show != nil {
		q.show(n, q.action)
	}
}

func (q *outageInbox) action(exit device.ExitSelection, action string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.tapped || q.event.ExitSelection != exit || exit.Revision <= q.retired {
		return
	}
	q.request = &peers.RecoveryRequest{Exit: exit, Action: action}
	q.tapped = true
	q.signal()
}

// The exit can recover while Android has no mounted Activity. Remember the
// revision even if its matching notification callback has not arrived yet.
func (q *outageInbox) retireThrough(revision uint64) {
	q.mu.Lock()
	if revision <= q.retired {
		q.mu.Unlock()
		return
	}
	q.retired = revision
	if q.event.Revision <= revision {
		q.event, q.request = device.Notification{}, nil
	}
	q.mu.Unlock()
	q.signal()
	if q.retire != nil {
		go q.retire(revision)
	}
}

// Observe recoveries independently of VPN polling. In particular a permission
// sheet can stall a native call while the remote host becomes available.
func (v *phoneView) watchOutages() {
	updates, unsubscribe := v.mesh.Subscribe()
	defer unsubscribe()
	for {
		select {
		case <-v.ctx.Done():
			return
		case _, ok := <-updates:
			if !ok {
				return
			}
		case <-v.alerts.wake:
		}
		done := make(chan struct{})
		v.c.Post(func() {
			defer close(done)
			if v.ctx.Err() == nil {
				v.syncOutage()
			}
		})
		select {
		case <-v.ctx.Done():
			return
		case <-done:
		}
	}
}

func (v *phoneView) syncOutage() {
	q := &v.alerts
	q.mu.Lock()
	n, req := q.event, q.request
	q.request = nil
	q.mu.Unlock()
	remote := v.mesh.Remote()
	v.remote.Set(remote)
	if n.Revision == 0 || !remote || v.mesh.Selection() != n.ExitSelection {
		v.notice.Set(device.Notification{})
		q.retireThrough(n.Revision)
		return
	}
	v.notice.Set(n)
	if req != nil {
		v.openOutage(req.Exit, req.Action)
	}
}

// Keep an import, permission request or review on screen. A notification tap
// during that flow leaves a visible banner, not a delayed network action.
func (v *phoneView) canOpenOutage() bool {
	if v.working() {
		return false
	}
	switch v.router.Path() {
	case "/home", "/proxies", "/connections", "/devices", "/diagnostics", "/rules":
		return true
	}
	return false
}

func (v *phoneView) openOutage(exit device.ExitSelection, action string) {
	if !ui.Untrack(v.canOpenOutage) || !exit.Blocked || v.notice.Peek().ExitSelection != exit {
		return
	}
	v.alerts.retireThrough(exit.Revision)
	v.notice.Set(device.Notification{})
	if !v.mesh.Remote() || v.mesh.Selection() != exit {
		return
	}
	v.tab("devices")
	v.recovery.Set(&peers.RecoveryRequest{Exit: exit, Action: action})
}
