package devices

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/device"
	"nelan/internal/ui/kit"
)

func evidenceFixture() *fakeController {
	f := fixture()
	st := &f.state
	st.Self, st.Peers[0].Node = st.Peers[0].Node, st.Self
	st.Peers[0].Connections, st.Peers[0].Secure = 0, 0
	st.Mode = device.Remote
	st.Exit = device.Exit{Node: st.Peers[0].Node, Permissions: device.Permissions{Exit: true, Secure: true},
		Sharing: true, Ready: true, SecureReady: true, Sessions: true, Details: true, Latency: 18 * time.Millisecond}
	first := device.Evidence{
		SessionID: "AAAAAAAAAAAAAAAAAAAAAAAAAA", HostID: st.Exit.ID, TerminalID: st.Self.ID,
		Target: "docs.example.org:443", Network: "tcp", Matched: true, Outcome: device.HostDirect,
		AcceptedAt: time.Date(2026, 12, 28, 12, 34, 56, 0, time.Local),
		HostBytes:  4208, TerminalBytes: 4208,
		Details: device.Details{Rule: "DomainSuffix", SourcePort: 54462, InboundPort: 7890,
			TrackerID: "12345678-abcd-4021-8899-0123456789ab"},
	}
	second := first
	second.SessionID, second.Target = "TK545YEMRADNZR5ETVGAHBVIC2", "assets.example.org:443"
	second.Outcome, second.Closed, second.TerminalBytes = device.HostProxy, true, 0
	second.Details.SourcePort, second.Details.Rule = 54461, "Match"
	second.Details.ExitRef = "ba5ef10044e265c2"
	second.Details.TrackerID = "11223344-abcd-4021-8899-0123456789ab"
	other := first
	other.SessionID, other.TerminalID, other.Target = "CPEPUMXLH76RNN56QSWMZGOVDZ", "node-C", "unrelated.test:443"
	st.Forwarded = []device.Evidence{other, first, second}
	return f
}

func TestSessionEvidenceSelectionReceiptsAndRevocation(t *testing.T) {
	f := evidenceFixture()
	tt := mount(t, Options{Service: f}, 1080, 832)
	for _, text := range []string{"会话证据", "由 A 直连", "由 A 分流", "命中 DomainSuffix", "已确认回程",
		"A 收到 4208 字节", "B 实收 4208 字节", "终端 node-B", "主机 node-A", "54462", "7890",
		"AAAAAAAAAAAAAAAAAAAAAAAAAA", "12345678-abcd-4021-8899-0123456789ab"} {
		if !tt.HasText(text) {
			t.Fatalf("missing %q in %v", text, tt.Texts())
		}
	}
	render(t, tt, "evidence")
	click(t, tt, "选择转发会话")
	if tt.HasText("unrelated.test") {
		t.Fatal("another device's request appeared in the selector")
	}
	click(t, tt, "assets.example.org:443 · TK545YEM")
	if !tt.HasExactText("经 A 的代理出口") || !tt.HasText("出口代号 ba5ef10044e265c2") || !tt.HasText("B 尚未确认收到") || !tt.HasText("已结束") ||
		tt.HasText("由 A 分流") || tt.HasText("54462") || tt.HasText("已确认回程") {
		t.Fatalf("mixed evidence after selection: %v", tt.Texts())
	}
	render(t, tt, "partial-return")
	f.change(func(st *device.Snapshot) {
		st.Forwarded[2].TerminalBytes = 81
		st.Exit.Details = false // even a stale detail object must disappear
	})
	waitFor(t, tt, func() bool { return tt.HasText("B 实收 81 字节") })
	if !tt.HasText("B 已收到部分回程数据") || !tt.HasText("需要 A 授予诊断权限") || tt.HasText("SOCKS5") || tt.HasText("11223344-") || tt.HasText("命中 Match") || tt.HasText("出口代号") {
		t.Fatalf("stale diagnostic grant: %v", tt.Texts())
	}
	click(t, tt, "选择设备 手机")
	if tt.HasText("会话证据") || tt.HasText("assets.example.org") {
		t.Fatal("selected peer inherited the active exit's session")
	}
	click(t, tt, "选择设备 家中主机 A")
	f.change(func(st *device.Snapshot) {
		st.Blocked, st.Reason = true, "已撤销授权"
	})
	waitFor(t, tt, func() bool { return tt.HasText("转发已暂停") })
	if tt.HasText("会话证据") || tt.HasText("由 A 直连") || tt.HasText("由 A 分流") {
		t.Fatal("blocked exit still showed a live result")
	}
	f.change(func(st *device.Snapshot) {
		st.Mode, st.Exit, st.Blocked = device.Direct, device.Exit{}, false
	})
	waitFor(t, tt, func() bool { return tt.HasText("由本机 B 直连") })
	if tt.HasText("会话证据") || tt.HasText("由 A 直连") || !tt.HasText("不经过 A") {
		t.Fatal("local and host direct access were conflated")
	}
	assertCleanReactiveGraph(t, tt)
}

func TestSessionUnknownAndSecureAreNotMihomoProof(t *testing.T) {
	f := evidenceFixture()
	st := &f.state
	st.Forwarded = st.Forwarded[1:2]
	e := &st.Forwarded[0]
	e.Outcome, e.Matched, e.Details = device.Unknown, false, device.Details{}
	tt := mount(t, Options{Service: f}, 812, 645)
	if !tt.HasText("证据不足") || tt.HasText("由 A 分流") || tt.HasText("由 A 直连") || !tt.HasText("B 实收 4208 字节") {
		t.Fatalf("unmatched bytes became proof: %v", tt.Texts())
	}
	render(t, tt, "insufficient")
	f.change(func(st *device.Snapshot) { st.Forwarded[0].Outcome = device.HostSecure })
	waitFor(t, tt, func() bool { return tt.HasExactText("经 A 安全接入") })
	if tt.HasText("由 A 分流") || tt.HasText("规则已命中") {
		t.Fatal("plugin session presented as Mihomo match")
	}
	f.change(func(st *device.Snapshot) { st.Exit.Permissions.Secure = false })
	waitFor(t, tt, func() bool { return !tt.HasExactText("会话证据") })
	if tt.HasText("docs.example.org") || !tt.HasText("尚未取得会话证据") {
		t.Fatal("revoked secure session remained visible")
	}
	assertCleanReactiveGraph(t, tt)
}

func TestHostShowsOnlySelectedDeviceAndNeverClaimsTerminalRead(t *testing.T) {
	f := fixture()
	f.state.Hosted = evidenceFixture().state.Forwarded
	tt := mount(t, Options{Service: f}, 1080, 832)
	if !tt.HasText("命中 DomainSuffix") || !tt.HasText("B 实收量仅在终端可见") ||
		tt.HasText("B 实收 4208") || tt.HasText("由 A 分流") || tt.HasText("unrelated.test") {
		t.Fatalf("incorrect host view: %v", tt.Texts())
	}
	render(t, tt, "host-evidence")
	click(t, tt, "选择设备 手机")
	if tt.HasText("会话证据") || tt.HasText("docs.example.org") || tt.HasText("unrelated.test") {
		t.Fatal("showed history for a peer without exit permission")
	}
	f.change(func(st *device.Snapshot) { st.Peers[1].Permissions.Exit = true })
	waitFor(t, tt, func() bool { return tt.HasText("unrelated.test") })
	f.change(func(st *device.Snapshot) { st.Sharing = false })
	waitFor(t, tt, func() bool { return tt.HasText("共享已关闭") })
	if tt.HasText("会话证据") || tt.HasText("unrelated.test") {
		t.Fatal("ended sharing left a peer's evidence visible")
	}
	assertCleanReactiveGraph(t, tt)
}

func TestSessionLayoutNarrowAndDark(t *testing.T) {
	f := evidenceFixture()
	var c *ui.Context
	tt := ui.NewTester(func() {
		c = ui.Current()
		c.SetTheme(kit.LightTheme())
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { Page(Options{Service: f}) })
	}, 394, 720)
	defer tt.Close()
	tt.Advance(300 * time.Millisecond)
	tt.Scroll(ui.Point{X: 180, Y: 550}, 0, 400)
	tt.Advance(300 * time.Millisecond)
	render(t, tt, "evidence-narrow")
	for _, label := range []string{"会话证据", "选择转发会话", "A 收到 4208 字节", "B 实收 4208 字节", "由 A 直连"} {
		r, ok := tt.Find(label)
		if !ok || r.W <= 0 || r.X < 0 || r.X+r.W > 395 {
			t.Fatalf("evidence clipped on small screen: %s at %v", label, r)
		}
	}
	tt.Resize(1080, 832)
	tt.SetDark(true)
	c.Post(func() { c.SetTheme(kit.DarkTheme()) })
	tt.Advance(300 * time.Millisecond)
	render(t, tt, "evidence-dark")
	assertCleanReactiveGraph(t, tt)
}
