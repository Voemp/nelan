package workspace

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"nelan/internal/device"
	"nelan/internal/ui/devices"
)

// The simulated mesh uses a separate snapshot from its embedded, stopped
// service. Keep the same exit preconditions for all workspace tests.
func (m *workspaceMesh) CheckExit(ctx context.Context, expected device.ExitSelection) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	st := m.Snapshot()
	if st.Selection() != expected {
		return device.ErrExitChanged
	}
	st.Reason = "已核验出口 " + expected.PeerID
	m.publish(st)
	return device.ErrOffline
}

func (m *workspaceMesh) ConfirmDirectFor(ctx context.Context, expected device.ExitSelection, apply device.Takeover) error {
	if m.Snapshot().Selection() != expected {
		return device.ErrExitChanged
	}
	if err := m.ConfirmDirect(ctx, apply); err != nil {
		return err
	}
	st := m.Snapshot()
	st.Blocked, st.Reason = false, ""
	m.publish(st)
	return nil
}

func TestClientDeviceNotificationUsesCurrentPanelAndCapture(t *testing.T) {
	proxy := new(workspaceProxy)
	w, mesh := mountDeviceClient(t, proxy, terminalPeers(device.Independent))
	w.Resize(840, 560)
	if err := mesh.UseRemote(t.Context(), "A", w.Takeover); err != nil {
		t.Fatal(err)
	}
	entry := w.Manager.State().ProxyTarget
	st := mesh.Snapshot()
	st.Blocked, st.ExitRevision, st.Reason = true, 2, "出口离线"
	mesh.publish(st)
	send := func(action devices.NotificationAction) {
		t.Helper()
		if !w.ctrl.ShowDeviceNotification(devices.NotificationRequest{Exit: st.Selection(), Action: action}) {
			t.Fatal("client command receiver missing")
		}
		w.Advance(300 * time.Millisecond)
	}
	w.Key(ui.Cmd, ui.KeyK)
	w.Advance(300 * time.Millisecond)
	send(devices.OpenPanel)
	if w.has("全局搜索") || !w.has("检查 A 状态") || w.has("确认直连") || mesh.Snapshot().Reason != "出口离线" {
		t.Fatal("ordinary click did not open only the handling panel", w.Texts())
	}
	captureTerminal(t, w, "notification-compact-panel")
	w.press("首页")
	send(devices.CheckStatus)
	w.await("远程出口核验", func() bool { return w.HasText("已核验出口 A") })
	if w.has("确认直连") || proxy.releases.Load() != 0 {
		t.Fatal("checking the exit attempted a release")
	}
	send(devices.PromptDirect)
	if !w.has("确认直连") || !w.HasText("主机 A  ·  127.0.0.1  ·  A") || mesh.direct.Load() != 0 {
		t.Fatal("missing confirmation for A", w.Texts())
	}
	captureTerminal(t, w, "notification-compact-confirm")
	w.ctrl.ShowSettings()
	w.Advance(300 * time.Millisecond)
	w.ctrl.ShowDevices()
	w.Advance(300 * time.Millisecond)
	if !w.has("检查 A 状态") || w.has("确认直连") || mesh.direct.Load() != 0 {
		t.Fatal("confirmation survived page navigation")
	}
	send(devices.PromptDirect)
	w.press("取消")
	if mesh.direct.Load() != 0 || proxy.releases.Load() != 0 {
		t.Fatal("cancel changed capture")
	}
	proxy.hold.Store(true)
	send(devices.PromptDirect)
	w.press("确认直连")
	w.await("解除接管失败", func() bool { return w.HasText("模拟还原失败") })
	if current := w.Manager.State(); !current.Terminal || current.ProxyTarget != entry || !mesh.Snapshot().Blocked || w.has("由本机 B 直连") {
		t.Fatal("failed release lost the blocked entry", w.Texts())
	}
	// Only the proxy settings are in memory. Confirm the loopback HTTP
	// entry is still accepting requests and denying their CONNECTs.
	conn, err := net.DialTimeout("tcp4", entry, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(conn, "CONNECT blocked.test:443 HTTP/1.1\r\nHost: blocked.test:443\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatal("unexpected response for a blocked CONNECT", resp.Status)
	}
	proxy.hold.Store(false)
	send(devices.PromptDirect)
	w.press("确认直连")
	w.await("明确切换本地直连", func() bool { return w.has("由本机 B 直连") && !w.has("检查 A 状态") })
	send(devices.PromptDirect)
	send(devices.CheckStatus)
	if w.has("确认直连") || mesh.direct.Load() != 2 || proxy.releases.Load() != 2 ||
		w.Manager.State().Terminal || mesh.Snapshot().Mode != device.Direct || mesh.Snapshot().Reason != "" {
		t.Fatal("an old notification changed the local choice", w.Texts())
	}
}
