package devices

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/device"
	"nelan/internal/ui/kit"
)

func (f *fakeController) CheckExit(ctx context.Context, exit device.ExitSelection) error {
	if exit != f.Snapshot().Selection() {
		return device.ErrExitChanged
	}
	return f.Check(ctx)
}

func (f *fakeController) ConfirmDirectFor(ctx context.Context, exit device.ExitSelection, apply device.Takeover) error {
	if exit != f.Snapshot().Selection() {
		return device.ErrExitChanged
	}
	return f.ConfirmDirect(ctx, apply)
}

func notificationFixture() *fakeController {
	f := fixture()
	st := &f.state
	st.Self, st.Peers[0].Node = st.Peers[0].Node, st.Self
	st.Peers[0].Online = false
	st.Peers[0].Connections, st.Peers[0].Secure = 0, 0
	st.Peers[1].Name = st.Peers[0].Name // only the stable ID identifies A
	st.Peers[0], st.Peers[1] = st.Peers[1], st.Peers[0]
	st.Mode, st.Blocked, st.ExitRevision = device.Remote, true, 2
	st.Exit, st.Reason = device.Exit{Node: st.Peers[1].Node}, device.ErrOffline.Error()
	return f
}

func TestNotificationPanelCheckAndPrompt(t *testing.T) {
	f := notificationFixture()
	exit := f.Snapshot().Selection()
	request := ui.NewSignal(&NotificationRequest{Exit: exit, Action: OpenPanel})
	var releases atomic.Int32
	opts := Options{Service: f, Notification: request, Takeover: func(context.Context, bool) error {
		releases.Add(1)
		return nil
	}}
	var c *ui.Context
	tt := ui.NewTester(func() {
		c = ui.Current()
		c.SetTheme(kit.LightTheme())
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { Page(opts) })
	}, 1080, 832)
	defer tt.Close()
	defer assertCleanReactiveGraph(t, tt)
	tt.Advance(300 * time.Millisecond)
	selected := func() {
		t.Helper()
		if request.Peek() != nil || !tt.HasText("本机 · 代理终端") || !tt.HasText("Windows · node-A") {
			t.Fatalf("did not open the blocked host: %q", tt.Texts())
		}
	}
	selected()
	if tt.HasExactText("确认直连") || f.checks.Load() != 0 {
		t.Fatal("ordinary click performed a notification action")
	}
	click(t, tt, "共享本机出口")
	click(t, tt, "搜索设备或 IP")
	tt.Type("Linux")
	tt.Advance(240 * time.Millisecond)
	if !tt.HasText("Linux · node-D") {
		t.Fatal("test did not filter out A", tt.Texts())
	}
	request.Set(&NotificationRequest{Exit: exit, Action: CheckStatus})
	waitFor(t, tt, func() bool {
		b, ok := tt.AccessNamed("检查 A 状态")
		return f.checks.Load() == 1 && ok && !b.Disabled
	})
	selected()
	if tt.HasExactText("确认直连") || releases.Load() != 0 {
		t.Fatal("check changed local capture")
	}
	render(t, tt, "notification-panel")
	request.Set(&NotificationRequest{Exit: exit, Action: PromptDirect})
	tt.Advance(300 * time.Millisecond)
	if !tt.HasText(identity(f.state.Exit.Node)) || !tt.HasText("受保护目标") || !tt.HasText("分流规则将不再执行") {
		t.Fatal("missing target or consequences", tt.Texts())
	}
	for _, size := range []struct {
		name string
		w, h float32
		dark bool
	}{
		{"light", 1080, 832, false}, {"compact", 520, 480, false},
		{"narrow-dark", 320, 560, true}, {"dark", 1080, 832, true},
	} {
		tt.Resize(size.w, size.h)
		if size.dark {
			tt.SetDark(true)
			c.Post(func() { c.SetTheme(kit.DarkTheme()) })
		}
		tt.Advance(300 * time.Millisecond)
		render(t, tt, "notification-"+size.name)
		for _, label := range []string{"取消", "确认直连"} {
			r, ok := tt.Find(label)
			if !ok || r.X < 0 || r.Y < 0 || r.W <= 0 || r.H <= 0 || r.X+r.W > size.w+1 || r.Y+r.H > size.h+1 {
				t.Fatalf("%s clipped in %s: %+v", label, size.name, r)
			}
		}
	}
	click(t, tt, "取消")
	if f.checks.Load() != 1 || releases.Load() != 0 || !f.Snapshot().Blocked || request.Peek() != nil {
		t.Fatal("canceled prompt changed capture or repeated the check")
	}
}

func TestNotificationAndOpenConfirmationExpireTogether(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*device.Snapshot)
	}{
		{"another exit", func(st *device.Snapshot) { st.Exit.Node = st.Peers[0].Node }},
		{"recovered", func(st *device.Snapshot) { st.Blocked, st.Recovered = false, true }},
		{"same exit blocked again", func(st *device.Snapshot) { st.ExitRevision += 2 }},
		{"local", func(st *device.Snapshot) { st.Mode, st.Blocked, st.Exit = device.Direct, false, device.Exit{} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := notificationFixture()
			old := f.Snapshot().Selection()
			request := ui.NewSignal(&NotificationRequest{Exit: old, Action: PromptDirect})
			var releases atomic.Int32
			tt := mount(t, Options{Service: f, Notification: request, Takeover: func(context.Context, bool) error {
				releases.Add(1)
				return nil
			}}, 812, 645)
			defer assertCleanReactiveGraph(t, tt)
			if !tt.HasExactText("确认直连") {
				t.Fatal("missing initial prompt", tt.Texts())
			}
			f.change(tc.change)
			waitFor(t, tt, func() bool { return !tt.HasExactText("确认直连") })
			for _, action := range []NotificationAction{CheckStatus, PromptDirect} {
				request.Set(&NotificationRequest{Exit: old, Action: action})
				tt.Advance(300 * time.Millisecond)
				if request.Peek() != nil || tt.HasExactText("确认直连") || releases.Load() != 0 || f.checks.Load() != 0 {
					t.Fatal("stale notification acted on the replacement state", tt.Texts())
				}
			}
		})
	}
}

type waitingCheck struct {
	*fakeController
	started, canceled chan struct{}
}

func (f *waitingCheck) CheckExit(ctx context.Context, target device.ExitSelection) error {
	if target != f.Snapshot().Selection() {
		return device.ErrExitChanged
	}
	if f.checks.Add(1) == 1 {
		close(f.started)
		<-ctx.Done()
		close(f.canceled)
	}
	return ctx.Err()
}

func TestNotificationUnmountCancelsCheckAndDropsQueuedConfirmation(t *testing.T) {
	f := &waitingCheck{notificationFixture(), make(chan struct{}), make(chan struct{})}
	// The selected offline exit is absent from the network map. Showing a
	// different peer's details here would make the handling panel misleading.
	f.state.Peers = f.state.Peers[:1]
	exit := f.Snapshot().Selection()
	request := ui.NewSignal(&NotificationRequest{Exit: exit, Action: CheckStatus})
	visible := ui.NewSignal(true)
	tt := ui.NewTester(func() {
		ui.Show(visible, func() {
			Page(Options{Service: f, Notification: request, Takeover: func(context.Context, bool) error {
				t.Error("unexpected capture change")
				return nil
			}})
		})
	}, 520, 704)
	defer tt.Close()
	defer assertCleanReactiveGraph(t, tt)
	waitFor(t, tt, func() bool { return f.checks.Load() == 1 })
	<-f.started
	if !tt.HasText("Windows · node-A") || tt.HasExactText("使用此出口") {
		t.Fatalf("lost the blocked device: %q", tt.Texts())
	}
	request.Set(&NotificationRequest{Exit: exit, Action: PromptDirect})
	tt.Advance(200 * time.Millisecond)
	if request.Peek() != nil || tt.HasExactText("确认直连") {
		t.Fatal("prompt was not queued on this page")
	}
	visible.Set(false)
	waitFor(t, tt, func() bool {
		select {
		case <-f.canceled:
			return true
		default:
			return false
		}
	})
	visible.Set(true)
	tt.Advance(300 * time.Millisecond)
	if f.checks.Load() != 1 || tt.HasExactText("确认直连") || !tt.HasText("转发已暂停") {
		t.Fatal("remount replayed a consumed notification", tt.Texts())
	}
	request.Set(&NotificationRequest{Exit: exit, Action: PromptDirect})
	tt.Advance(300 * time.Millisecond)
	if !tt.HasExactText("确认直连") {
		t.Fatal("fresh action did not open confirmation")
	}
	visible.Set(false)
	tt.Advance(300 * time.Millisecond)
	visible.Set(true)
	tt.Advance(300 * time.Millisecond)
	if tt.HasExactText("确认直连") {
		t.Fatal("open confirmation survived leaving the page")
	}
}
