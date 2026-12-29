package workspace

import (
	"context"
	"errors"
	"image/png"
	"net/netip"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo/ui"

	"nelan/internal/app"
	"nelan/internal/client"
	"nelan/internal/device"
)

// Use the service's subscriptions but never start a network. The simulated
// peer commits a mode only after the real local takeover callback succeeds.
type workspaceMesh struct {
	*device.Service
	current atomic.Pointer[device.Snapshot]
	direct  atomic.Int32
	toggles atomic.Int32
}

func (m *workspaceMesh) Snapshot() device.Snapshot { return *m.current.Load() }

func (m *workspaceMesh) publish(st device.Snapshot) {
	m.current.Store(&st)
	m.InvalidateAccess()
}

func (m *workspaceMesh) SetEnabled(on bool) error {
	m.toggles.Add(1)
	st := m.Snapshot()
	st.Enabled = on
	if !on {
		st.Self, st.Peers = device.Node{}, nil
		st.Sharing, st.LoginRequired, st.ApprovalRequired = false, false, false
	}
	m.publish(st)
	return nil
}

func (m *workspaceMesh) UseRemote(ctx context.Context, id string, apply device.Takeover) error {
	st := m.Snapshot()
	peer, ok := st.Peer(id)
	if !ok || !peer.Online {
		return device.ErrOffline
	}
	if err := apply(ctx, true); err != nil {
		return err
	}
	st.Mode = device.Remote
	st.Exit = device.Exit{Node: peer.Node, Permissions: device.Permissions{Exit: true}, Sharing: true, Ready: true}
	m.publish(st)
	return nil
}

func (m *workspaceMesh) ConfirmDirect(ctx context.Context, apply device.Takeover) error {
	m.direct.Add(1)
	st := m.Snapshot()
	if st.Mode != device.Remote {
		return device.ErrTakeover
	}
	if err := apply(ctx, false); err != nil {
		return err
	}
	st.Mode, st.Exit = device.Direct, device.Exit{}
	m.publish(st)
	return nil
}

type workspaceProxy struct {
	failEnable bool
	hold       atomic.Bool
	releases   atomic.Int32
}

func (p *workspaceProxy) Enable(context.Context, string) error {
	if p.failEnable {
		return errors.New("模拟写入失败")
	}
	return nil
}

func (p *workspaceProxy) Disable(context.Context) error {
	p.releases.Add(1)
	if p.hold.Load() {
		return errors.New("模拟还原失败")
	}
	return nil
}

func mountDeviceClient(t *testing.T, proxy *workspaceProxy, initial device.Snapshot) (*clientTester, *workspaceMesh) {
	t.Helper()
	dir, secrets := t.TempDir(), testSecrets{}
	svc, err := app.Open(filepath.Join(dir, "config.json"), secrets, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	mode := app.NewProxyMode(proxy, nil)
	manager, err := client.Open(client.Options{
		Dir: filepath.Join(dir, "mihomo"), Core: &viewEngine{}, Proxy: mode, Service: svc,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		proxy.hold.Store(false)
		if err := manager.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	service, err := device.New(device.Options{Dir: dir, Secrets: secrets})
	if err != nil {
		t.Fatal(err)
	}
	mesh := &workspaceMesh{Service: service}
	mesh.publish(initial)
	t.Cleanup(func() { _ = service.Close() })
	opts := &ClientOptions{Manager: manager, Mesh: mesh, Dir: dir, Secrets: secrets,
		Takeover: func(ctx context.Context, remote bool) error {
			return manager.Takeover(ctx, remote, mesh.DialContext)
		},
	}
	w := &clientTester{ClientOptions: opts, t: t, service: svc, ctrl: &Controller{}}
	w.Tester = ui.NewTester(View(svc, "", NetworkOptions{Controller: w.ctrl, Client: opts, Proxy: mode}), 1360, 860)
	t.Cleanup(func() {
		assertCleanUI(t, w.Tester)
		w.Close()
	})
	w.await("启动检查", func() bool { return !w.has("正在检查启动状态") })
	return w, mesh
}

func terminalPeers(mode device.Mode) device.Snapshot {
	return device.Snapshot{
		Enabled: true, CanReconnect: true, Mode: mode,
		Self:  device.Node{ID: "B", Name: "终端 B", Online: true, IP: netip.MustParseAddr("127.0.0.2")},
		Peers: []device.Peer{{Node: device.Node{ID: "A", Name: "主机 A", Online: true, IP: netip.MustParseAddr("127.0.0.1")}}},
	}
}

func captureTerminal(t *testing.T, w *clientTester, name string) {
	t.Helper()
	if dir := os.Getenv("NELAN_SCREENSHOT_DIR"); dir != "" {
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, w.Image()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestClientFailedTerminalReleaseNeedsFreshConfirmation(t *testing.T) {
	proxy := &workspaceProxy{failEnable: true}
	proxy.hold.Store(true)
	w, mesh := mountDeviceClient(t, proxy, terminalPeers(device.Direct))
	w.press("使用另一台设备")
	w.press("使用此出口")
	w.press("确认切换")
	w.await("待恢复的代理", func() bool { return w.has("重试解除接管") })
	recovery := w.Manager.State().TerminalRecovery
	if recovery == 0 || mesh.Snapshot().Mode != device.Direct || !w.has("入口阻断中") || w.has("由本机 B 直连") || w.has("切换到本地直连") {
		t.Fatal("failed takeover misreported the route", w.Texts())
	}
	if action, ok := w.AccessNamed("使用此出口"); !ok || !action.Disabled {
		t.Fatal("new exit can bypass recovery")
	}
	captureTerminal(t, w, "terminal-recovery")
	w.press("重试解除接管")
	if !w.HasText("本机网络直连") || !w.HasText("受保护") || proxy.releases.Load() != 1 {
		t.Fatal("release before an informed choice", w.Texts())
	}
	w.press("取消")
	if proxy.releases.Load() != 1 || !w.Manager.State().Terminal {
		t.Fatal("cancel released the entry")
	}
	w.Resize(840, 560)
	w.press("首页")
	if w.has("检查磁盘版本") || !w.has("重试解除接管") || !w.has("Tailscale 组网") {
		t.Fatal("missing recovery on compact home", w.Texts())
	}
	captureTerminal(t, w, "terminal-recovery-home")
	w.press("重试解除接管")
	captureTerminal(t, w, "terminal-recovery-confirm")
	w.press("确认解除接管")
	w.await("还原失败", func() bool { return proxy.releases.Load() == 2 && !w.has("正在还原系统代理") })
	if w.Manager.State().TerminalRecovery != recovery || !w.has("重试解除接管") || w.has("确认解除接管") {
		t.Fatal("failed retry lost the blocked state", w.Texts())
	}
	proxy.hold.Store(false)
	w.press("设备")
	w.press("重试解除接管")
	if proxy.releases.Load() != 2 {
		t.Fatal("retried without a second confirmation")
	}
	w.press("确认解除接管")
	w.await("代理已解除", func() bool { return !w.has("重试解除接管") && w.has("由本机 B 直连") })
	if st := w.Manager.State(); st.Terminal || st.Proxy || st.Problem != "" || proxy.releases.Load() != 3 || mesh.direct.Load() != 0 {
		t.Fatalf("incorrect release: %+v", st)
	}
	w.press("首页")
	if !w.has("使用另一台设备") {
		t.Fatal("home stayed in terminal mode", w.Texts())
	}
}

func TestClientRemoteReleaseStillUsesConfirmDirect(t *testing.T) {
	proxy := new(workspaceProxy)
	proxy.hold.Store(true)
	w, mesh := mountDeviceClient(t, proxy, terminalPeers(device.Independent))
	w.press("使用另一台设备")
	w.press("使用远程出口")
	w.press("使用此出口")
	w.press("确认切换")
	w.await("远程出口", func() bool { return w.has("切换到本地直连") })
	w.press("切换到本地直连")
	w.press("取消")
	if proxy.releases.Load() != 0 || mesh.direct.Load() != 0 || w.has("重试解除接管") {
		t.Fatal("released before confirmation or showed an installation failure")
	}
	w.press("切换到本地直连")
	w.press("确认直连")
	w.await("还原失败", func() bool { return w.HasText("模拟还原失败") })
	if !w.Manager.State().Terminal || mesh.Snapshot().Mode != device.Remote || w.has("重试解除接管") {
		t.Fatal("normal release failure was treated as a failed installation")
	}
	proxy.hold.Store(false)
	w.press("切换到本地直连")
	w.press("确认直连")
	w.await("正常直连", func() bool { return w.has("由本机 B 直连") })
	if mesh.direct.Load() != 2 || proxy.releases.Load() != 2 || w.Manager.State().Terminal {
		t.Fatal("bypassed normal remote release")
	}
}

func TestClientStaleTerminalConfirmationCannotReleaseAnotherEntry(t *testing.T) {
	proxy := &workspaceProxy{failEnable: true}
	proxy.hold.Store(true)
	w, mesh := mountDeviceClient(t, proxy, terminalPeers(device.Independent))
	w.press("使用另一台设备")
	w.press("使用远程出口")
	w.press("使用此出口")
	w.press("确认切换")
	w.await("接管失败", func() bool { return w.has("重试解除接管") })
	w.press("重试解除接管")

	// A different operation finishes recovery and a second entry fails
	// while the original confirmation is still visible.
	proxy.hold.Store(false)
	first := w.Manager.State().TerminalRecovery
	if err := w.Manager.RetryTerminalRelease(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	proxy.hold.Store(true)
	if err := w.Takeover(t.Context(), true); err == nil {
		t.Fatal("expected a second partial installation")
	}
	second := w.Manager.State().TerminalRecovery
	proxy.hold.Store(false)
	mesh.publish(device.Snapshot{})
	w.await("组网关闭", func() bool { return w.has("开启 Tailscale 组网") })
	w.press("确认解除接管")
	w.await("旧确认失效", func() bool { return w.HasText("系统代理入口已变化") })
	if second == 0 || second == first || w.Manager.State().TerminalRecovery != second || proxy.releases.Load() != 3 {
		t.Fatal("stale confirmation changed the new listener")
	}
	w.press("重试解除接管")
	w.press("确认解除接管")
	w.await("离线还原", func() bool { return !w.has("重试解除接管") })
	if st := mesh.Snapshot(); st.Enabled || st.Mode != device.Independent || mesh.direct.Load() != 0 || w.Manager.State().Terminal {
		t.Fatal("recovery required a mesh session or changed the device mode")
	}
}
