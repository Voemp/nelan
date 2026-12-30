package mobile

import (
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"nelan/internal/device"
	"nelan/internal/mobile/peers"
)

type outageMesh struct {
	mu      sync.Mutex
	current device.ExitSelection
	events  chan struct{}
	opened  []peers.RecoveryRequest
}

func (m *outageMesh) Selection() device.ExitSelection {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.current
}
func (m *outageMesh) Remote() bool                         { return m.Selection().PeerID != "" }
func (*outageMesh) Foreground()                            {}
func (*outageMesh) Background()                            {}
func (*outageMesh) Close() error                           { return nil }
func (m *outageMesh) Subscribe() (<-chan struct{}, func()) { m.pulse(); return m.events, func() {} }
func (m *outageMesh) pulse() {
	select {
	case m.events <- struct{}{}:
	default:
	}
}
func (m *outageMesh) change(exit device.ExitSelection) {
	m.mu.Lock()
	m.current = exit
	m.mu.Unlock()
	m.pulse()
}
func (m *outageMesh) PageWithRecovery(_ func(string, []byte), requests *ui.Signal[*peers.RecoveryRequest]) {
	ui.Text("出口处理面板")
	ui.Watch(requests.Get, func(req, _ *peers.RecoveryRequest) {
		if req != nil {
			m.opened = append(m.opened, *req)
			requests.Set(nil)
		}
	})
}

func drop(rev uint64) device.Notification {
	return device.Notification{ExitSelection: device.ExitSelection{PeerID: "A", Revision: rev, Blocked: true},
		Title: "家中主机 A 暂时不可用", Body: "已暂停经 A 转发的流量。恢复连接后将自动继续。"}
}

func TestOutageRecoveredWithoutMountedScreen(t *testing.T) {
	m, _, _ := phone(t, "ios")
	a := newApp(m, t.TempDir(), documents{})
	mesh := &outageMesh{events: make(chan struct{}, 1)}
	a.mesh = mesh
	shown := 0
	a.alerts.show = func(device.Notification, func(device.ExitSelection, string)) { shown++ }
	first, next := drop(4), drop(6)
	mesh.change(first.ExitSelection)
	a.alerts.retireThrough(first.Revision)
	a.notify(first)
	if shown != 0 {
		t.Fatal("late callback showed retired outage")
	}
	mesh.change(next.ExitSelection)
	a.notify(next)
	a.alerts.action(next.ExitSelection, "direct")
	a.alerts.retireThrough(first.Revision + 1)
	if shown != 1 || a.alerts.event != next || a.alerts.request == nil {
		t.Fatal("earlier recovery withdrew newer action")
	}
	a.alerts.retireThrough(next.Revision)
	a.alerts.action(next.ExitSelection, "direct")
	if a.alerts.event.Revision != 0 || a.alerts.request != nil {
		t.Fatal("outage survived recovery with no Activity")
	}
}

func notificationScreen(t *testing.T, prepare func(*phoneApp)) (*phoneHarness, *outageMesh) {
	m, f, _ := phone(t, "android")
	peers := &outageMesh{events: make(chan struct{}, 1)}
	a := newApp(m, t.TempDir(), documents{})
	a.mesh = peers
	m.remote = peers.Remote
	if prepare != nil {
		prepare(a)
	}
	p := &phoneHarness{t: t, app: a, f: f, width: 360, height: 700}
	p.Tester = ui.NewTester(func() { p.v = a.mount() }, 360, 700)
	t.Cleanup(p.Close)
	t.Cleanup(func() { assertCleanUI(t, p.Tester) })
	p.Advance(time.Second)
	return p, peers
}

func TestOutageBannerTracksNewestEvenIfDeliveryBlocks(t *testing.T) {
	showing, allow := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(allow) })
	defer release()
	retired := make(chan uint64, 4)
	p, mesh := notificationScreen(t, func(a *phoneApp) {
		a.alerts.show = func(n device.Notification, open func(device.ExitSelection, string)) {
			if n.Revision == 1 {
				close(showing)
				<-allow
				open(n.ExitSelection, "direct")
			}
		}
		a.alerts.retire = func(revision uint64) { retired <- revision }
	})
	old, current := drop(1), drop(3)
	mesh.change(old.ExitSelection)
	done := make(chan struct{})
	go func() { defer close(done); p.app.notify(old) }()
	<-showing
	p.wait(func() bool { return p.HasText(old.Title) })
	mesh.change(current.ExitSelection)
	p.app.notify(current)
	p.app.notify(old)
	release()
	<-done
	p.wait(func() bool { return p.v.notice.Peek() == current })
	if len(mesh.opened) > 0 || p.v.router.Path() != "/home" {
		t.Fatal("old prompt changed the current screen")
	}
	mesh.change(device.ExitSelection{PeerID: "A", Revision: 4})
	p.wait(func() bool { return !p.HasText(old.Title) })
	select {
	case rev := <-retired:
		if rev != 1 && rev != 3 {
			t.Fatal("wrong revision retired", rev)
		}
		if rev == 1 {
			select {
			case got := <-retired:
				if got != 3 {
					t.Fatal(got)
				}
			case <-time.After(time.Second):
				t.Fatal("missing recovery dismissal")
			}
		}
	case <-time.After(time.Second):
		t.Fatal("missing recovery dismissal")
	}
	if !p.v.remote.Peek() {
		t.Fatal("recovery disabled remote mode")
	}
	p.app.alerts.action(current.ExitSelection, "direct")
	p.Advance(time.Second)
	if len(mesh.opened) > 0 || p.HasText(current.Title) {
		t.Fatal("superseded notification was replayed")
	}
}

func TestOutageNativeActionsAndDismissal(t *testing.T) {
	for _, key := range []string{"", "direct", "check"} {
		t.Run("tap-"+key, func(t *testing.T) {
			var open func(device.ExitSelection, string)
			sent := 0
			p, mesh := notificationScreen(t, func(a *phoneApp) {
				a.alerts.show = func(n device.Notification, fn func(device.ExitSelection, string)) { sent++; open = fn }
			})
			n := drop(7)
			mesh.change(n.ExitSelection)
			p.app.notify(n)
			p.app.notify(n)
			p.wait(func() bool { return p.HasText("查看出口") })
			open(n.ExitSelection, key)
			open(n.ExitSelection, "direct")
			p.wait(func() bool { return len(mesh.opened) == 1 })
			p.app.notify(n)
			mesh.pulse()
			p.Advance(time.Second)
			if sent != 1 || p.HasText(n.Title) || len(mesh.opened) != 1 || mesh.opened[0] != (peers.RecoveryRequest{Exit: n.ExitSelection, Action: key}) {
				t.Fatal("bad notification dispatch", sent, mesh.opened)
			}
		})
	}
}

func TestOutageCannotReplacePendingReview(t *testing.T) {
	p, mesh := notificationScreen(t, nil)
	p.v.c.Post(func() { p.v.propose("手动编辑", []byte(sampleYAML)) })
	p.at("review")
	review := p.v.plan.Peek()
	n := drop(2)
	mesh.change(n.ExitSelection)
	p.app.notify(n)
	p.app.alerts.action(n.ExitSelection, "direct")
	p.wait(func() bool { return p.HasText(n.Title) && p.HasText("稍后可在设备页查看") })
	if p.v.plan.Peek() != review || p.v.router.Path() != "/review" || len(mesh.opened) > 0 {
		t.Fatal("discarded candidate or opened old action")
	}
	p.tap("返回")
	p.at("home")
	p.tap("查看出口")
	p.wait(func() bool { return len(mesh.opened) == 1 })
	if mesh.opened[0].Action != "" {
		t.Fatal("deferred action was replayed", mesh.opened)
	}
}
