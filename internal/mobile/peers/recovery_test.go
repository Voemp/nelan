package peers

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"nelan/internal/device"
)

func TestRecoveryActionsUseCurrentOutageAndRequireConsent(t *testing.T) {
	f := readyPhone()
	c := controllerFor(t, f, idle)
	addr := startRemote(t, c)
	f.update(func(st *device.Snapshot) { st.Blocked = true })
	exit := c.Selection()
	requests := ui.NewSignal(&RecoveryRequest{Exit: exit, Action: "direct"})
	tt := mount(t, 360, 676, false, func() { c.PageWithRecovery(nil, requests) })
	if !tt.HasText("确认切回") || requests.Peek() != nil || !c.Remote() {
		t.Fatal("notification must only open the prompt", tt.Texts())
	}
	tap(t, tt, "取消")
	connect(t, addr, false)
	request := func(key string) {
		t.Helper()
		requests.Set(&RecoveryRequest{Exit: exit, Action: key})
		tt.Advance(350 * time.Millisecond)
		if requests.Peek() != nil {
			t.Fatal("action not consumed")
		}
	}
	request("check")
	until(t, tt, func() bool {
		a, ok := tt.AccessByRole(ui.RoleButton, "检查出口")
		return ok && !a.Disabled && slices.Contains(f.history(), "check")
	})
	history := f.history()
	tap(t, tt, "关闭组网")
	request("direct")
	if !tt.HasText("确认关闭") || tt.HasText("确认切回") {
		t.Fatal("replaced an unrelated consent dialog", tt.Texts())
	}
	tap(t, tt, "取消")
	f.update(func(st *device.Snapshot) { st.Blocked, st.Recovered = false, true })
	until(t, tt, func() bool { return tt.HasText("出口已恢复") })
	f.update(func(st *device.Snapshot) { st.Blocked = true })
	until(t, tt, func() bool { return tt.HasText("转发暂停") })
	request("check")
	request("direct")
	if err := c.checkExit(t.Context(), exit); !errors.Is(err, device.ErrExitChanged) {
		t.Fatal("expired check accepted", err)
	}
	if tt.HasText("确认切回") || !c.Remote() || !slices.Equal(f.history(), history) {
		t.Fatal("expired action affected new outage", f.history(), tt.Texts())
	}
	exit = c.Selection()
	request("unknown")
	if tt.HasText("确认切回") || !slices.Equal(f.history(), history) {
		t.Fatal("unknown action was not passive")
	}
	request("direct")
	if !tt.HasText("确认切回") || !c.Remote() {
		t.Fatal(tt.Texts())
	}
	tap(t, tt, "确认切回")
	until(t, tt, func() bool { return !c.Remote() && tt.HasText("已切回本地") })
}

func TestPendingRecoveryWaitsForForegroundAndRechecksRevision(t *testing.T) {
	f := readyPhone()
	c := controllerFor(t, f, idle)
	startRemote(t, c)
	f.update(func(st *device.Snapshot) { st.Blocked = true })
	c.Background()
	requests := ui.NewSignal(&RecoveryRequest{Exit: c.Selection(), Action: "direct"})
	tt := mount(t, 390, 760, true, func() { c.PageWithRecovery(nil, requests) })
	if tt.HasText("确认切回") || requests.Peek() != nil {
		t.Fatal(tt.Texts())
	}
	f.update(func(st *device.Snapshot) { st.Blocked, st.Recovered = false, true })
	c.Foreground()
	until(t, tt, func() bool { return tt.HasText("出口已恢复") && slices.Contains(f.history(), "check") })
	if tt.HasText("确认切回") || !c.Remote() {
		t.Fatal("replayed after recovery")
	}
}
