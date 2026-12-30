package peers

import (
	"context"
	"fmt"
	"image/png"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/device"
	"nelan/internal/ui/kit"
)

func assertCleanUI(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if len(tt.Untracked())+len(tt.StaticEffects())+len(tt.OwnedWrites()) != 0 {
		t.Errorf("untracked reads %v, static effects %v, owned writes %v", tt.Untracked(), tt.StaticEffects(), tt.OwnedWrites())
	}
}

func mount(t *testing.T, width, height float32, dark bool, view func()) *ui.Tester {
	t.Helper()
	tt := ui.NewTesterWith(func() {
		theme := kit.LightTheme()
		if dark {
			theme = kit.DarkTheme()
		}
		ui.Current().SetTheme(theme)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(view)
	}, width, height, ui.TesterOptions{Dark: dark})
	t.Cleanup(tt.Close)
	t.Cleanup(func() { assertCleanUI(t, tt) })
	tt.SetInsets(0, 0, 0, 0)
	tt.Advance(time.Second)
	return tt
}

func until(t *testing.T, tt *ui.Tester, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		runtime.Gosched()
		tt.Advance(16 * time.Millisecond)
		if ready() {
			tt.Advance(350 * time.Millisecond)
			return
		}
	}
	t.Fatalf("condition not met, page %q", tt.Texts())
}

func tap(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	b, ok := tt.AccessByRole(ui.RoleButton, label)
	if !ok || b.Disabled || b.Offscreen || b.Bounds.H < 20 {
		t.Fatalf("button %q inaccessible %+v, page %q", label, b, tt.Texts())
	}
	center := b.Bounds.Center()
	tt.FingerDown(center)
	tt.FingerUp(center)
	tt.Advance(350 * time.Millisecond)
}

func render(t *testing.T, tt *ui.Tester, stage string) {
	t.Helper()
	img := tt.Image()
	if img == nil || img.Bounds().Empty() {
		t.Fatal("empty phone render")
	}
	width := img.Bounds().Dx()
	for _, a := range tt.AccessAll() {
		r := a.UnclippedBounds
		if a.Role == ui.RoleButton && (r.X < 0 || r.X+r.W > float32(width)+1 || r.H < kit.ControlHeight(kit.SizeLG)-1) {
			t.Errorf("%s: %q outside phone bounds or too short %+v", stage, a.Name, r)
		}
	}
	if dir := os.Getenv("NELAN_SCREENSHOT_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, fmt.Sprintf("peers-%d-%s.png", width, stage)))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDiagnosticsRecoveryDoesNotClaimConfirmedProxy(t *testing.T) {
	text := diagnostics([]byte(`{"running":true,"tunnel":false,"systemProxy":true,"attention":true,"recovery":true}`))
	if !strings.Contains(text, "接管状态未确认") || strings.Contains(text, "系统代理　已开启") {
		t.Fatal(text)
	}
}

func TestLoginRequiresUserAction(t *testing.T) {
	f := readyPhone()
	f.st = device.Snapshot{}
	c := controllerFor(t, f, idle)
	tt := mount(t, 360, 636, false, func() { c.Page(nil) })
	render(t, tt, "start")
	if len(f.history()) != 0 || len(tt.OpenedURLs()) != 0 {
		t.Fatal(f.history())
	}
	tap(t, tt, "开启组网")
	until(t, tt, func() bool { return tt.HasText("连接中") })
	f.update(func(st *device.Snapshot) { st.LoginRequired = true })
	until(t, tt, func() bool { return tt.HasText("待登录") })
	if len(tt.OpenedURLs()) != 0 || tt.HasText("placeholder") {
		t.Fatal("login leaked or started automatically")
	}
	tap(t, tt, "打开登录页")
	until(t, tt, func() bool { return len(tt.OpenedURLs()) == 1 })
	if !slices.Equal(f.history(), []string{"toggle", "login"}) || tt.HasText("placeholder") {
		t.Fatal(f.history(), tt.Texts())
	}
	f.update(func(st *device.Snapshot) { st.LoginRequired = false; st.ApprovalRequired = true })
	until(t, tt, func() bool { return tt.HasText("待批准") })
	tap(t, tt, "关闭组网")
	until(t, tt, func() bool { return tt.HasText("未组网") })
}

func TestTouchTerminalFlow(t *testing.T) {
	for _, tc := range []struct {
		width, height float32
		dark          bool
	}{{360, 640, false}, {390, 745, true}, {430, 812, false}} {
		t.Run(fmt.Sprint(tc.width), func(t *testing.T) {
			f := readyPhone()
			f.st.Peers = append(f.st.Peers, device.Peer{Node: device.Node{ID: "C", IP: netip.MustParseAddr("fd7a:115c:a1e0::aa:bb:cc:dd"), Name: strings.Repeat("长设备名", 18)}})
			c := controllerFor(t, f, idle)
			tt := mount(t, tc.width, tc.height, tc.dark, func() { c.Page(func(string, []byte) { t.Error("unexpected config read") }) })
			render(t, tt, "online")
			tap(t, tt, "选择设备 家中主机")
			if len(f.history()) != 0 || tt.HasExactText("使用此出口") {
				t.Fatal("selecting a peer issued a request or showed unverified rights")
			}
			tap(t, tt, "检查授权")
			until(t, tt, func() bool { return tt.HasExactText("使用此出口") })
			render(t, tt, "grants")
			tap(t, tt, "使用此出口")
			if c.Remote() || !tt.HasText("系统 DNS") || !tt.HasText("无密码端口") {
				t.Fatal(tt.Texts())
			}
			render(t, tt, "confirm")
			tap(t, tt, "取消")
			if !slices.Equal(f.history(), []string{"probe A"}) {
				t.Fatal(f.history())
			}
			tap(t, tt, "使用此出口")
			tap(t, tt, "确认启用")
			until(t, tt, func() bool { return tt.HasText("前台就绪") })
			tap(t, tt, "复制代理地址")
			e, _ := c.entry()
			if !c.Remote() || tt.Clipboard() != e.address || e.address == "" {
				t.Fatal(e, tt.Clipboard())
			}
			tap(t, tt, "查看会话结果")
			if !tt.HasText("暂无会话") || tt.HasText("由主机分流") {
				t.Fatal(tt.Texts())
			}
			f.update(func(st *device.Snapshot) { st.Forwarded = []device.Evidence{sampleReceipt()} })
			until(t, tt, func() bool { return tt.HasText("由主机分流") })
			render(t, tt, "result")
			f.update(func(st *device.Snapshot) { st.Blocked = true; st.Reason = device.ErrOffline.Error() })
			until(t, tt, func() bool { return tt.HasText("转发暂停") })
			if tt.HasText("origin.invalid") || !tt.HasText("不会自动直连") || !tt.HasText(e.address) {
				t.Fatal(tt.Texts())
			}
			render(t, tt, "blocked")
			tap(t, tt, "检查出口")
			until(t, tt, func() bool { a, ok := tt.AccessNamed("切回本地"); return ok && !a.Disabled })
			f.update(func(st *device.Snapshot) { st.Blocked = false; st.Recovered = true; st.Reason = "" })
			until(t, tt, func() bool { return tt.HasText("出口已恢复") })
			tap(t, tt, "切回本地")
			if !c.Remote() || !tt.HasText("受保护的目标可能无法访问") {
				t.Fatal(tt.Texts())
			}
			tap(t, tt, "确认切回")
			until(t, tt, func() bool { return tt.HasText("已切回本地") })
			if c.Remote() || tt.HasText(e.address) || !slices.Equal(f.history(), []string{"probe A", "use A", "check", "direct"}) {
				t.Fatal(f.history(), tt.Texts())
			}
		})
	}
}

func sampleReceipt() device.Evidence {
	return device.Evidence{HostID: "A", TerminalID: "B", SessionID: "sample", Network: "tcp", Target: "origin.invalid:443",
		AcceptedAt: time.Unix(10, 0), Matched: true, Outcome: device.HostProxy, HostBytes: 568, TerminalBytes: 500,
		Details: device.Details{Rule: "DomainSuffix", ExitRef: "abcdef0123456789"}}
}

func TestAuthorizedReadsAndUIReview(t *testing.T) {
	f := readyPhone()
	f.exit.Permissions.Exit = false
	f.st.Peers[0].Permissions.Exit = true // an unrelated grant in the opposite direction
	c := controllerFor(t, f, nil)
	var source, raw string
	var win *ui.Context
	tt := mount(t, 390, 755, true, func() {
		win = ui.Current()
		c.Page(func(s string, b []byte) {
			if ui.Current() != win {
				t.Error("configuration did not reach the page's UI thread")
			}
			source, raw = s, string(b)
		})
	})
	tap(t, tt, "选择设备 家中主机")
	tap(t, tt, "检查授权")
	until(t, tt, func() bool { return tt.HasText("单独授权") })
	if tt.HasText("使用此出口") {
		t.Fatal("host did not grant exit access")
	}
	tap(t, tt, "查看诊断")
	if !slices.Equal(f.history(), []string{"probe A"}) {
		t.Fatal(f.history())
	}
	tap(t, tt, "获取诊断")
	until(t, tt, func() bool { return tt.HasText("主机诊断摘要") })
	if tt.HasText("private") || !tt.HasText("系统代理　已开启") {
		t.Fatal(tt.Texts())
	}
	render(t, tt, "diagnostics")
	tap(t, tt, "知道了")
	tap(t, tt, "下载 YAML")
	if raw != "" || !tt.HasText("订阅地址") || !slices.Equal(f.history(), []string{"probe A", "diagnostics A"}) {
		t.Fatal(f.history())
	}
	tap(t, tt, "下载并审阅")
	until(t, tt, func() bool { return raw != "" })
	if raw != "mode: rule\n" || !strings.Contains(source, "家中主机") || !strings.Contains(source, "(A)") ||
		tt.HasText("mode: rule") || !slices.Equal(f.history(), []string{"probe A", "diagnostics A", "config A"}) {
		t.Fatal(f.history(), source, tt.Texts())
	}
}

func TestUnmountCancelsConfigRead(t *testing.T) {
	f := readyPhone()
	started, canceled := make(chan struct{}), make(chan struct{})
	f.onConfig = func(ctx context.Context) ([]byte, error) {
		close(started)
		<-ctx.Done()
		close(canceled)
		return []byte("discard"), nil
	}
	c := controllerFor(t, f, idle)
	var visible *ui.Signal[bool]
	tt := mount(t, 390, 760, false, func() {
		visible = ui.NewSignal(true)
		ui.Show(visible, func() { c.Page(func(string, []byte) { t.Error("delivered canceled download") }) })
	})
	tap(t, tt, "选择设备 家中主机")
	tap(t, tt, "检查授权")
	until(t, tt, func() bool { return tt.HasText("使用此出口") })
	tap(t, tt, "下载 YAML")
	tap(t, tt, "下载并审阅")
	waitFor(t, started)
	visible.Set(false)
	tt.Advance(16 * time.Millisecond)
	waitFor(t, canceled)
	visible.Set(true)
	tt.Advance(time.Second)
	if !tt.HasText("组网设备") || tt.HasText("已授权") {
		t.Fatal(tt.Texts())
	}
}

func TestPhoneScrollAndSearch(t *testing.T) {
	f := readyPhone()
	for i := range 18 {
		id := fmt.Sprintf("node-%02d", i)
		n := device.Node{ID: id, Name: id, IP: netip.AddrFrom4([4]byte{100, 92, 0, byte(i + 1)})}
		f.st.Peers = append(f.st.Peers, device.Peer{Node: n})
	}
	c := controllerFor(t, f, idle)
	tt := mount(t, 360, 500, true, func() { c.Page(nil) })
	tt.SetInsets(24, 0, 16, 0)
	render(t, tt, "many")
	first, _ := tt.Find("组网设备")
	tt.FingerDown(ui.Point{X: 150, Y: 420})
	for y := 400; y >= 110; y -= 20 {
		tt.FingerMove(ui.Point{X: 150, Y: float32(y)})
		tt.Advance(20 * time.Millisecond)
	}
	tt.FingerUp(ui.Point{X: 150, Y: 110})
	tt.Advance(2 * time.Second)
	moved, _ := tt.Find("组网设备")
	if first.Y-moved.Y < 200 || len(f.history()) != 0 {
		t.Fatal("drag failed or issued an action", first, moved, f.history())
	}
	tt.Scroll(ui.Point{X: 150, Y: 220}, 0, 3000)
	tt.Advance(time.Second)
	tap(t, tt, "显示更多设备")
	tt.Scroll(ui.Point{X: 150, Y: 220}, 0, -3000)
	tt.Advance(time.Second)
	if err := tt.Click("搜索设备"); err != nil {
		t.Fatal(err)
	}
	tt.Type("node-17")
	tt.Advance(350 * time.Millisecond)
	if tt.HasExactText("家中主机") || !tt.HasExactText("1 台") {
		t.Fatal(tt.Texts())
	}
	tap(t, tt, "选择设备 node-17")
	if !tt.HasText("设备离线") || tt.HasExactText("检查授权") || len(f.history()) != 0 {
		t.Fatal(tt.Texts(), f.history())
	}
}

func TestRevocationDuringConfirmationAndOfflineRelease(t *testing.T) {
	f := readyPhone()
	c := controllerFor(t, f, idle)
	addr := startRemote(t, c)
	tt := mount(t, 360, 760, false, func() { c.Page(func(string, []byte) { t.Error("revoked configuration delivered") }) })
	tap(t, tt, "选择设备 家中主机")
	until(t, tt, func() bool { b, ok := tt.AccessByRole(ui.RoleButton, "下载 YAML"); return ok && !b.Offscreen })
	tap(t, tt, "下载 YAML")
	if !tt.HasText("下载并审阅") {
		t.Fatal(tt.Texts())
	}
	f.update(func(st *device.Snapshot) { st.Exit.Permissions.Config = false })
	until(t, tt, func() bool { return !tt.HasText("下载并审阅") })
	if _, ok := tt.AccessByRole(ui.RoleButton, "下载 YAML"); ok {
		t.Fatal("revoked action still present")
	}
	tap(t, tt, "查看诊断")
	tap(t, tt, "获取诊断")
	until(t, tt, func() bool { return tt.HasText("主机诊断摘要") })
	f.update(func(st *device.Snapshot) { st.Blocked = true; st.Exit = device.Exit{Node: st.Exit.Node} })
	until(t, tt, func() bool { return tt.HasText("当前授权待核验") && !tt.HasText("主机诊断摘要") })
	if tt.HasExactText("未授权") || !slices.Equal(f.history(), []string{"use A", "diagnostics A"}) {
		t.Fatal(tt.Texts(), f.history())
	}
	tt.Scroll(ui.Point{X: 160, Y: 240}, 0, -1800)
	tt.Advance(time.Second)
	tap(t, tt, "关闭组网")
	if !f.Snapshot().Enabled || !tt.HasText("确认关闭") {
		t.Fatal(tt.Texts())
	}
	tap(t, tt, "确认关闭")
	until(t, tt, func() bool { return tt.HasText("未组网") })
	if !tt.HasText(addr) || !c.Remote() {
		t.Fatal("closing mesh released the entry")
	}
	connect(t, addr, false)
	tap(t, tt, "切回本地")
	tap(t, tt, "确认切回")
	until(t, tt, func() bool { return tt.HasText("已切回本地") })
}

func TestDirectDialogExpiresAcrossRecoveryOfSameHost(t *testing.T) {
	f := readyPhone()
	c := controllerFor(t, f, idle)
	addr := startRemote(t, c)
	f.update(func(st *device.Snapshot) { st.Blocked = true })
	tt := mount(t, 360, 760, true, func() { c.Page(nil) })
	tap(t, tt, "切回本地")
	if !tt.HasText("确认切回") {
		t.Fatal("missing release prompt")
	}
	expired := f.Snapshot().Selection()
	// The UI may receive only the latest state of two rapid transitions.
	f.update(func(st *device.Snapshot) { st.Blocked = false })
	f.update(func(st *device.Snapshot) { st.Blocked = true })
	until(t, tt, func() bool { return !tt.HasText("确认切回") })
	if err := c.direct(t.Context(), expired); err != errChanged || !c.Remote() || !tt.HasText(addr) {
		t.Fatal("expired dialog released the same host after a new outage", err)
	}
	connect(t, addr, false)
	f.update(func(st *device.Snapshot) { st.Blocked, st.Recovered = false, true })
	until(t, tt, func() bool { return tt.HasText("出口已恢复") })
	conn := connect(t, addr, true)
	tap(t, tt, "切回本地")
	tap(t, tt, "确认切回")
	until(t, tt, func() bool { return !c.Remote() && tt.HasText("已切回本地") })
	expectEnded(t, conn)
}

func TestLocalStatusAndForegroundChangesWhileMounted(t *testing.T) {
	f := readyPhone()
	c := controllerFor(t, f, nil)
	tt := mount(t, 360, 552, false, func() { c.Page(nil) })
	tap(t, tt, "选择设备 家中主机")
	tap(t, tt, "检查授权")
	until(t, tt, func() bool { return tt.HasText("状态未确定") })
	btn, ok := tt.AccessByRole(ui.RoleButton, "使用此出口")
	if !ok || !btn.Disabled || c.Remote() {
		t.Fatal(btn)
	}
	c.Background()
	until(t, tt, func() bool { return !tt.HasText("使用此出口") })
	c.Foreground()
	until(t, tt, func() bool { a, ok := tt.AccessByRole(ui.RoleButton, "检查授权"); return ok && !a.Disabled })
	if !slices.Equal(f.history(), []string{"probe A"}) {
		t.Fatal(f.history())
	}
}

func TestSessionVisibilityRequiresBothIdentitiesAndIndependentGrants(t *testing.T) {
	f := readyPhone()
	st := f.Snapshot()
	st.Mode, st.Exit = device.Remote, f.exit
	valid := sampleReceipt()
	foreign, reverse, secure := valid, valid, valid
	foreign.TerminalID = "other"
	reverse.TerminalID, reverse.HostID = "A", "B"
	secure.Outcome, secure.SessionID = device.HostSecure, "secure"
	st.Hosted = []device.Evidence{reverse}
	st.Forwarded = []device.Evidence{foreign, reverse, valid, secure}
	if !slices.Equal(receipts(st), []device.Evidence{valid}) {
		t.Fatal(receipts(st))
	}
	st.Exit.Permissions.Secure, st.Exit.SecureReady = true, true
	st.Exit.Details = false
	rows := receipts(st)
	if len(rows) != 2 || rows[0].Details != (device.Details{}) || rows[1].Details != (device.Details{}) ||
		st.Forwarded[2].Details.Rule == "" {
		t.Fatal(rows)
	}
	st.Exit.Permissions.Exit = false
	if len(receipts(st)) != 0 {
		t.Fatal("receipts visible after revocation")
	}
	for _, edit := range []func(*device.Evidence){
		func(e *device.Evidence) { e.Matched = false },
		func(e *device.Evidence) { e.HostBytes = 0 },
		func(e *device.Evidence) { e.TerminalBytes = 0 },
		func(e *device.Evidence) { e.Outcome = device.Unknown },
		func(e *device.Evidence) { e.AcceptedAt = time.Time{} },
	} {
		e := valid
		edit(&e)
		if strings.Contains(decision(e), "由主机分流") {
			t.Fatal("overstated receipt", e)
		}
	}
	valid.Outcome = device.HostDirect
	if !strings.Contains(decision(valid), "主机直连") {
		t.Fatal(decision(valid))
	}
	if !strings.Contains(diagnostics([]byte(`{"token":"private"}`)), "不可读") {
		t.Fatal("invalid report presented as healthy")
	}
}
