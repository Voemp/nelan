package devices

import (
	"context"
	"image/png"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/device"
	"nelan/internal/ui/kit"
)

type fakeController struct {
	mu     sync.Mutex
	state  device.Snapshot
	events chan struct{}
	checks atomic.Int32
}

func fixture() *fakeController {
	f := &fakeController{events: make(chan struct{}, 1)}
	f.state = device.Snapshot{
		Enabled: true, Sharing: true, HostReady: true, SecureReady: true,
		Self: device.Node{ID: "node-A", Name: "家中主机 A", OS: "Windows", Online: true, IP: netip.MustParseAddr("100.90.0.8")},
		Peers: []device.Peer{
			{Node: device.Node{ID: "node-B", Name: "随身电脑 B", OS: "macOS", Online: true, IP: netip.MustParseAddr("100.90.0.24")},
				Connections: 4, Secure: 1, Permissions: device.Permissions{Exit: true, Secure: true}},
			{Node: device.Node{ID: "node-C", Name: "手机", OS: "iOS", Online: true, IP: netip.MustParseAddr("100.90.0.52")}},
			{Node: device.Node{ID: "node-D", Name: "存储服务器", OS: "Linux", IP: netip.MustParseAddr("100.90.0.72")}},
		},
	}
	return f
}

func (f *fakeController) Snapshot() device.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	st := f.state
	st.Peers = slices.Clone(st.Peers)
	st.Hosted = slices.Clone(st.Hosted)
	st.Forwarded = slices.Clone(st.Forwarded)
	return st
}

func (f *fakeController) change(fn func(*device.Snapshot)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(&f.state)
	select {
	case f.events <- struct{}{}:
	default:
	}
}

func (f *fakeController) Subscribe() (<-chan struct{}, func()) { return f.events, func() {} }
func (f *fakeController) LoginURL() string                     { return "" }
func (f *fakeController) SetEnabled(on bool) error {
	f.change(func(st *device.Snapshot) { st.Enabled, st.Self.Online = on, on })
	return nil
}
func (f *fakeController) SetSharing(on bool) error {
	f.change(func(st *device.Snapshot) { st.Sharing = on })
	return nil
}
func (f *fakeController) SetPermissions(id string, g device.Permissions) error {
	f.change(func(st *device.Snapshot) {
		for i := range st.Peers {
			if st.Peers[i].ID == id {
				st.Peers[i].Permissions = g
			}
		}
	})
	return nil
}
func (f *fakeController) Check(context.Context) error { f.checks.Add(1); return nil }
func (f *fakeController) Probe(_ context.Context, id string) (device.Exit, error) {
	peer, _ := f.Snapshot().Peer(id)
	return device.Exit{
		Node: peer.Node, Sharing: true, Ready: true, SecureReady: true, Latency: 22 * time.Millisecond,
		Permissions: device.Permissions{Exit: true, Secure: true, Config: true, Diagnostics: true},
	}, nil
}
func (f *fakeController) UseRemote(ctx context.Context, id string, apply device.Takeover) error {
	exit, _ := f.Probe(ctx, id)
	if err := apply(ctx, true); err != nil {
		return err
	}
	f.change(func(st *device.Snapshot) { st.Mode, st.Exit = device.Remote, exit })
	return nil
}
func (f *fakeController) ConfirmDirect(ctx context.Context, apply device.Takeover) error {
	if err := apply(ctx, false); err != nil {
		return err
	}
	f.change(func(st *device.Snapshot) {
		st.Mode, st.Exit, st.Blocked = device.Direct, device.Exit{}, false
	})
	return nil
}
func (f *fakeController) DownloadConfig(context.Context, string) ([]byte, error) {
	return []byte("rules: []"), nil
}
func (f *fakeController) Diagnostics(context.Context, string) ([]byte, error) {
	return []byte("redacted"), nil
}

func mount(t *testing.T, opts Options, width, height float32) *ui.Tester {
	t.Helper()
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(kit.LightTheme())
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			Page(opts)
		})
	}, width, height)
	t.Cleanup(tt.Close)
	tt.Advance(300 * time.Millisecond)
	return tt
}

func assertCleanReactiveGraph(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if got := tt.Untracked(); len(got) != 0 {
		t.Errorf("untracked reads %v", got)
	}
	if got := tt.StaticEffects(); len(got) != 0 {
		t.Errorf("static effects %v", got)
	}
	if got := tt.OwnedWrites(); len(got) != 0 {
		t.Errorf("owned writes %v", got)
	}
}

func click(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	tt.Advance(300 * time.Millisecond)
}

func waitFor(t *testing.T, tt *ui.Tester, visible func() bool) {
	t.Helper()
	for range 300 {
		runtime.Gosched()
		tt.Advance(16 * time.Millisecond)
		if visible() {
			tt.Advance(300 * time.Millisecond)
			return
		}
	}
	t.Fatalf("condition not met, page %v", tt.Texts())
}

func render(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	img := tt.Image()
	if img == nil || img.Bounds().Empty() {
		t.Fatal("empty render")
	}
	if dir := os.Getenv("NELAN_SCREENSHOT_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "devices-"+name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
	}
}

func TestHostNavigationSearchAndPermissionConfirmation(t *testing.T) {
	f := fixture()
	tt := mount(t, Options{Service: f}, 1080, 832)
	render(t, tt, "host")
	if !tt.HasText("设备") || !tt.HasText("4 条连接") {
		t.Fatalf("missing host details %v", tt.Texts())
	}
	click(t, tt, "选择设备 手机")
	if !tt.HasText("未获出口授权") || !tt.HasText("需先授予出口权限。") {
		t.Fatalf("did not change selected device %v", tt.Texts())
	}
	click(t, tt, "授权使用本机出口")
	if peer, _ := f.Snapshot().Peer("node-C"); peer.Permissions.Exit {
		t.Fatal("granted before confirmation")
	}
	render(t, tt, "grant")
	click(t, tt, "取消")
	click(t, tt, "授权使用本机出口")
	click(t, tt, "授权此设备")
	waitFor(t, tt, func() bool { return tt.HasText("出口已授权") })
	if peer, _ := f.Snapshot().Peer("node-C"); !peer.Permissions.Exit || peer.Permissions.Secure {
		t.Fatal("grant applied to wrong role")
	}
	click(t, tt, "复制组网地址 100.90.0.52")
	if tt.Clipboard() != "100.90.0.52" {
		t.Fatalf("wrong IP %q", tt.Clipboard())
	}
	click(t, tt, "搜索设备或 IP")
	tt.Type("Linux")
	if !tt.HasText("设备离线") {
		t.Fatalf("search did not update topology %v", tt.Texts())
	}
	tt.Type("zzz")
	click(t, tt, "清除搜索")
	click(t, tt, "允许设备使用本机出口")
	click(t, tt, "停止共享")
	waitFor(t, tt, func() bool { return tt.HasText("共享已关闭") })
	assertCleanReactiveGraph(t, tt)
}

func TestTerminalProbeDownloadAndConfirmDirect(t *testing.T) {
	f := fixture()
	f.state.Self, f.state.Peers[0].Node = f.state.Peers[0].Node, f.state.Self
	f.state.Peers[0].Connections, f.state.Peers[0].Secure = 0, 0
	var switches atomic.Int32
	var config, diagnostics string
	tt := mount(t, Options{Service: f, Takeover: func(_ context.Context, remote bool) error {
		if remote {
			switches.Add(1)
		} else {
			switches.Add(-1)
		}
		return nil
	}, OnConfig: func(n device.Node, b []byte) {
		config = n.ID + string(b)
	}, OnDiagnostics: func(n device.Node, b []byte) {
		diagnostics = n.ID + string(b)
	}}, 812, 645)
	click(t, tt, "使用远程出口")
	if switches.Load() != 0 || tt.HasExactText("下载配置") {
		t.Fatal("tab switch caused capture or advertised ungranted actions")
	}
	click(t, tt, "检查授权")
	waitFor(t, tt, func() bool { return tt.HasExactText("下载配置") })
	click(t, tt, "下载配置")
	if config != "" {
		t.Fatal("downloaded without confirmation")
	}
	click(t, tt, "下载并审阅")
	waitFor(t, tt, func() bool { return config == "node-Arules: []" })
	click(t, tt, "查看诊断")
	click(t, tt, "获取诊断")
	waitFor(t, tt, func() bool { return diagnostics == "node-Aredacted" })
	click(t, tt, "使用此出口")
	if switches.Load() != 0 {
		t.Fatal("capture installed before confirmation")
	}
	click(t, tt, "确认切换")
	waitFor(t, tt, func() bool { return tt.HasText("经 A 转发") })
	if !tt.HasText("组网 · 22 ms") || switches.Load() != 1 {
		t.Fatal("missing latency or capture")
	}
	render(t, tt, "terminal")
	f.change(func(st *device.Snapshot) {
		st.Blocked = true
		st.Reason = "组网设备离线"
		st.Exit.Online, st.Peers[0].Online = false, false
	})
	waitFor(t, tt, func() bool { return tt.HasText("转发已暂停") })
	if tt.HasExactText("下载配置") || tt.HasExactText("查看诊断") {
		t.Fatal("offline peer kept stale export actions")
	}
	render(t, tt, "blocked")
	click(t, tt, "检查 A 状态")
	waitFor(t, tt, func() bool { return f.checks.Load() == 1 })
	click(t, tt, "切换到本地直连")
	if switches.Load() != 1 {
		t.Fatal("capture released before confirmation")
	}
	render(t, tt, "confirm")
	click(t, tt, "取消")
	click(t, tt, "切换到本地直连")
	click(t, tt, "确认直连")
	waitFor(t, tt, func() bool { return tt.HasText("不经过 A") })
	if switches.Load() != 0 || !tt.HasText("由本机 B 直连") || tt.HasText("转发已暂停") {
		t.Fatalf("local path not shown %v", tt.Texts())
	}
	render(t, tt, "direct")
	assertCleanReactiveGraph(t, tt)
}

func TestResponsiveTopologyAndTheme(t *testing.T) {
	f := fixture()
	var c *ui.Context
	tt := ui.NewTester(func() {
		c = ui.Current()
		c.SetTheme(kit.LightTheme())
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			Page(Options{Service: f})
		})
	}, 812, 645)
	defer tt.Close()
	tt.Advance(200 * time.Millisecond)
	render(t, tt, "small")
	for _, size := range []struct {
		width, height float32
		name          string
	}{{660, 525, "medium"}, {394, 720, "narrow"}, {320, 580, "tiny"}, {1080, 832, "dark"}} {
		tt.Resize(size.width, size.height)
		tt.Advance(300 * time.Millisecond)
		if size.name == "dark" {
			tt.SetDark(true)
			c.Post(func() { c.SetTheme(kit.DarkTheme()) })
			tt.Advance(300 * time.Millisecond)
		}
		render(t, tt, size.name)
		for _, label := range []string{"设备", "互联网", "安全接入", "Tailscale 组网", "允许设备使用本机出口"} {
			r, ok := tt.Find(label)
			if !ok || r.X < 0 || r.X+r.W > size.width+1 || r.W < 1 {
				t.Errorf("%s clipped at %.0f: %v", label, size.width, r)
			}
		}
	}
	assertCleanReactiveGraph(t, tt)
}

func TestDisabledAndWaitingLogin(t *testing.T) {
	f := fixture()
	f.state = device.Snapshot{}
	tt := mount(t, Options{Service: f}, 814, 658)
	render(t, tt, "welcome")
	click(t, tt, "开启 Tailscale 组网")
	waitFor(t, tt, func() bool { return tt.HasText("暂无其他设备") })
	f.change(func(st *device.Snapshot) {
		st.Self.Online, st.LoginRequired = false, true
	})
	waitFor(t, tt, func() bool { return tt.HasText("打开登录页") })
	f.change(func(st *device.Snapshot) {
		st.LoginRequired, st.ApprovalRequired = false, true
	})
	waitFor(t, tt, func() bool { return tt.HasText("等待设备批准") })
	assertCleanReactiveGraph(t, tt)
}

func TestLiveUpdatesCoalesceAndStopOnUnmount(t *testing.T) {
	f := fixture()
	var c *ui.Context
	visible := ui.NewSignal(true)
	tt := ui.NewTester(func() {
		c = ui.Current()
		ui.Show(visible, func() { Page(Options{Service: f}) })
	}, 850, 660)
	defer tt.Close()
	tt.Advance(100 * time.Millisecond)
	for i := 1; i <= 500; i++ {
		f.change(func(st *device.Snapshot) { st.Peers[0].Connections = i })
	}
	waitFor(t, tt, func() bool { return tt.HasExactText("500 条连接") })
	c.Post(func() { visible.Set(false) })
	tt.Advance(300 * time.Millisecond)
	f.change(func(st *device.Snapshot) { st.Peers[0].Connections = 12 })
	tt.Advance(100 * time.Millisecond)
	if tt.HasText("条连接") {
		t.Fatal("updates rendered off-page")
	}
	c.Post(func() { visible.Set(true) })
	tt.Advance(300 * time.Millisecond)
	if !tt.HasExactText("12 条连接") {
		t.Fatal("stale snapshot on remount")
	}
	assertCleanReactiveGraph(t, tt)
}
