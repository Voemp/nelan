package peers

import (
	"context"
	"errors"
	"reflect"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/device"
	"nelan/internal/ui/kit"
)

type page struct {
	ctrl     *Controller
	window   *ui.Context
	ctx      context.Context
	onConfig func(string, []byte)
	scroll   ui.Element

	state              *ui.Signal[device.Snapshot]
	entry              *ui.Signal[entryState]
	localBusy, working *ui.Signal[bool]
	selected           *ui.Signal[string]
	probe              *ui.Signal[device.Exit]
	dialog             *ui.Signal[*dialog]
}

// Page mounts in a bounded content area on the UI thread. onConfig is called
// on that same thread only after a confirmed download, for local review.
// Navigating to another page does not change the user's forwarding choice.
func (c *Controller) Page(onConfig func(source string, raw []byte)) {
	c.PageWithRecovery(onConfig, nil)
}

// RecoveryRequest belongs to exactly one outage. "direct" opens the same
// confirmation as a tap on the page, never releasing the entry itself.
type RecoveryRequest struct {
	Exit   device.ExitSelection
	Action string
}

func (c *Controller) PageWithRecovery(onConfig func(string, []byte), requests *ui.Signal[*RecoveryRequest]) {
	ctx, cancel := context.WithCancel(context.Background())
	events, unsubscribe := c.service.Subscribe()
	ui.OnCleanup(func() { cancel(); unsubscribe() })
	local, changed := c.entry()
	p := &page{
		ctrl: c, window: ui.Current(), ctx: ctx, onConfig: onConfig,
		state: ui.NewSignalFunc(c.service.Snapshot(), func(a, b device.Snapshot) bool { return reflect.DeepEqual(a, b) }),
		entry: ui.NewSignal(local), localBusy: ui.NewSignal(c.localBusy()), working: ui.NewSignal(false),
		selected: ui.NewSignal(""), probe: ui.NewSignal(device.Exit{}), dialog: ui.NewSignal[*dialog](nil),
	}
	p.scroll = ui.Column().Key("peers").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.MinWidth(0),
		s.Overflow(s.Scroll), s.Background(kit.Tokens.WindowBg))
	p.scroll.Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(14), s.Padding(12, 16, 28)).Children(func() {
			ui.Show(p.remote, p.forwarding)
			p.network()
			ui.Show(func() bool { return p.state.Get().Mode == device.Direct }, func() {
				note(kit.IconGlobe, "已切回本地。请在原应用中移除 SOCKS5 地址，主机恢复后也不会自动切换。")
			})
			ui.Show(p.online, p.devices)
			p.scope()
		})
	})
	p.modal()
	if requests != nil {
		p.watchRecovery(requests)
	}
	go p.watch(events, changed)
}

// Take the request once, then keep any wait local to this mount. Do not
// replace a pending consent dialog or run a check after navigation.
func (p *page) watchRecovery(requests *ui.Signal[*RecoveryRequest]) {
	pending := ui.NewSignal[*RecoveryRequest](nil)
	ui.Watch(requests.Get, func(req, _ *RecoveryRequest) {
		if req != nil {
			requests.Set(nil)
			pending.Set(req)
		}
	})
	ui.Watch(func() *RecoveryRequest {
		if p.disabled() {
			return nil
		}
		return pending.Get()
	}, func(req, _ *RecoveryRequest) {
		if req == nil || p.ctx.Err() != nil {
			return
		}
		pending.Set(nil)
		p.refresh()
		st := p.state.Peek()
		if !req.Exit.Blocked || req.Exit.PeerID == "" || req.Exit.Revision == 0 || st.Selection() != req.Exit ||
			p.dialog.Peek() != nil || p.entry.Peek().background {
			return
		}
		p.scroll.ScrollTo(0, 0)
		switch req.Action {
		case "check":
			if st.Enabled {
				p.check()
			}
		case "direct":
			p.direct()
		}
	})
}

// Coalesce changes from the listener and device.Service into at most one
// pending UI update. Page cleanup never waits for a posted callback.
func (p *page) watch(events, changed <-chan struct{}) {
	for {
		select {
		case <-p.ctx.Done():
			return
		case _, ok := <-events:
			if !ok {
				return
			}
		case <-changed:
		}
		_, changed = p.ctrl.entry()
		posted := make(chan struct{})
		p.window.Post(func() {
			if p.ctx.Err() == nil {
				p.refresh()
			}
			close(posted)
		})
		select {
		case <-p.ctx.Done():
			return
		case <-posted:
		}
	}
}

func (p *page) online() bool {
	st := p.state.Get()
	return st.Enabled && st.Self.Online && st.Self.ID != ""
}

func (p *page) remote() bool { return p.state.Get().Mode == device.Remote }

func (p *page) disabled() bool {
	return p.working.Get() || p.entry.Get().background
}

func (p *page) refresh() {
	st := p.ctrl.service.Snapshot()
	entry, _ := p.ctrl.entry()
	id := p.selected.Peek()
	peer, found := st.Peer(id)
	changed := st.Self.ID != p.state.Peek().Self.ID
	if changed || !st.Enabled || !st.Self.Online || !found {
		p.selected.Set("")
	}
	if changed || entry.background || !st.Self.Online || !peer.Online || id == st.Exit.ID {
		p.probe.Set(device.Exit{})
	}
	p.state.Set(st)
	p.entry.Set(entry)
	p.localBusy.Set(p.ctrl.localBusy())
	if q := p.dialog.Peek(); q != nil && (changed || entry.background || q.valid != nil && !q.valid()) {
		p.dialog.Set(nil)
	}
}

func (p *page) run(work func(context.Context) error, success func()) {
	if p.working.Peek() || p.ctx.Err() != nil {
		return
	}
	ctx, cancel := p.ctrl.operation(p.ctx)
	p.working.Set(true)
	go func() {
		err := ctx.Err()
		if err == nil {
			err = work(ctx)
		}
		p.window.Post(func() {
			defer cancel()
			if p.ctx.Err() != nil {
				return
			}
			p.working.Set(false)
			p.refresh()
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				if errors.Is(err, device.ErrDenied) || errors.Is(err, device.ErrIdentity) || errors.Is(err, errChanged) {
					p.probe.Set(device.Exit{})
				}
				p.alert("操作未完成", problem(err))
			} else if success != nil {
				success()
			}
		})
	}()
}
