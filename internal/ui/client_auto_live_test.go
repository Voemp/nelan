package workspace

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"nelan/internal/app"
	"nelan/internal/client"
	"nelan/internal/mihomo"
	"nelan/internal/network"
	"nelan/tests/testutil"
)

type autoLiveRoute struct {
	name  string
	delay time.Duration
	port  int
	heads atomic.Int32
}

type autoLiveWorkspace struct {
	*clientTester
	core       *mihomo.Engine
	raw        []byte
	origin     string
	slow, fast autoLiveRoute
	dials      atomic.Int32
}

// Only the two test proxies may reach this server. Associate each accepted
// request with the actual outgoing TCP socket, independently of the UI and
// the controller's reported selection.
func (w *autoLiveWorkspace) startRoutes() {
	t := w.t
	t.Helper()
	var peers sync.Map
	target := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		peer, ok := peers.Load(r.RemoteAddr)
		if !ok {
			t.Errorf("request bypassed the test proxies: %s", r.RemoteAddr)
			rw.WriteHeader(http.StatusForbidden)
			return
		}
		route := peer.(*autoLiveRoute)
		switch {
		case r.Method == http.MethodHead && r.RequestURI == "/measured":
			route.heads.Add(1)
			// The real kernel measures wall time. Keep both samples above
			// its millisecond resolution and well outside the switch margin.
			select {
			case <-time.After(route.delay):
			case <-r.Context().Done():
				return
			}
		case r.Method == http.MethodGet && r.RequestURI == "/egress":
			rw.Header().Set("X-Test-Route", route.name)
		default:
			t.Errorf("unexpected request via %s: %s %s", route.name, r.Method, r.RequestURI)
			rw.WriteHeader(http.StatusBadRequest)
			return
		}
		rw.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(target.Close)
	w.origin = target.URL
	addr := target.Listener.Addr().String()
	for _, route := range []*autoLiveRoute{&w.slow, &w.fast} {
		proxy, err := network.ListenSOCKS("127.0.0.1:0", func(ctx context.Context, proto, dest string) (net.Conn, error) {
			w.dials.Add(1)
			if proto != "tcp" || dest != addr {
				err := fmt.Errorf("refusing unexpected %s destination %q via %s", proto, dest, route.name)
				t.Error(err)
				return nil, err
			}
			conn, err := new(net.Dialer).DialContext(ctx, "tcp", addr)
			if err == nil {
				peers.Store(conn.LocalAddr().String(), route)
			}
			return conn, err
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = proxy.Close() })
		route.port = proxy.Addr().(*net.TCPAddr).Port
	}
}

func mountAutoLive(t *testing.T) *autoLiveWorkspace {
	t.Helper()
	bin := os.Getenv("NELAN_MIHOMO_TEST_BINARY")
	if bin == "" {
		t.Skip("set NELAN_MIHOMO_TEST_BINARY to a verified local sidecar")
	}
	if !filepath.IsAbs(bin) {
		t.Fatal("NELAN_MIHOMO_TEST_BINARY must be an absolute path")
	}
	dir := t.TempDir()
	t.Setenv("NELAN_CONFIG_DIR", dir)
	secrets := testSecrets{}
	svc, err := app.Open(filepath.Join(dir, "config.json"), secrets, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	w := &autoLiveWorkspace{
		clientTester: &clientTester{t: t, service: svc},
		core:         mihomo.New(filepath.Join(dir, "resources"), bin),
		slow:         autoLiveRoute{name: "Slow", delay: 150 * time.Millisecond},
		fast:         autoLiveRoute{name: "Fast", delay: 12 * time.Millisecond},
	}
	w.startRoutes()
	// A plain selector never schedules health checks. Give it a separate
	// loopback URL so using it instead of the approved target fails locally.
	w.raw = []byte(fmt.Sprintf(`# keep this comment and the original member order
mixed-port: %d
allow-lan: false
bind-address: 127.0.0.1
mode: rule
ipv6: false
geo-auto-update: false
log-level: silent
find-process-mode: off
unified-delay: false
dns: {enable: false}
tun: {enable: false}
proxies:
  - {name: Fast, type: socks5, server: 127.0.0.1, port: %d}
  - {name: Slow, type: socks5, server: 127.0.0.1, port: %d}
proxy-groups:
  - name: Work
    type: select
    url: %s/group-only
    proxies:
      - Slow
      - REJECT
      - Fast
rules:
  - IP-CIDR,127.0.0.1/32,Work,no-resolve
  - MATCH,REJECT
`, testutil.MixedLoopback(t).Port, w.fast.port, w.slow.port, w.origin))
	path := filepath.Join(dir, "input.yaml")
	if err := os.WriteFile(path, w.raw, 0600); err != nil {
		t.Fatal(err)
	}
	// No system-proxy, TUN, account, mesh or update backends are installed.
	m, err := client.Open(client.Options{Dir: filepath.Join(dir, "mihomo"), Core: w.core, Service: svc})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	w.ClientOptions = &ClientOptions{Manager: m, Dir: dir, Secrets: secrets,
		PickYAML: func(context.Context) (string, error) { return path, nil }}
	w.Tester = ui.NewTester(View(svc, "", NetworkOptions{Client: w.ClientOptions}), 1360, 860)
	t.Cleanup(func() { assertCleanUI(t, w.Tester); w.Close() })
	w.awaitLive("启动检查", func() bool { return !w.has("正在检查启动状态") })
	w.press("导入已有 YAML")
	w.awaitLive("预览", func() bool { return w.has("确认应用全部") })
	w.press("确认应用全部")
	w.awaitLive("真实内核启动", func() bool { return w.has("停止内核") })
	w.press("代理")
	return w
}

// The controller and HTTP probes run on wall time. Pace the Tester's 16 ms
// frames so its round and switch deadlines cannot outrun the real sidecar.
func (w *autoLiveWorkspace) awaitLive(label string, ready func() bool) {
	w.t.Helper()
	tick := time.NewTicker(16 * time.Millisecond)
	defer tick.Stop()
	deadline := time.NewTimer(30 * time.Second)
	defer deadline.Stop()
	for !ready() {
		select {
		case <-tick.C:
			w.Advance(0)
		case <-deadline.C:
			w.t.Fatalf("等待 %s 超时 %q", label, w.Texts())
		}
	}
	w.Advance(240 * time.Millisecond)
}

func (w *autoLiveWorkspace) checkSelection(want string) {
	t := w.t
	t.Helper()
	s := w.Manager.State()
	snap, err := w.core.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	g := snap.Proxies["Work"]
	if !s.Running || s.Proxy || s.Tun || s.Terminal || s.Proxies["Work"].Now != want || g.Now != want ||
		!slices.Equal(g.All, []string{"Slow", "REJECT", "Fast"}) || !w.Checked("Work · "+want) {
		t.Fatalf("want %s, core %+v, manager %+v, UI %q", want, g, s.Proxies["Work"], w.Texts())
	}
	var prev ui.Rect
	for i, name := range g.All {
		card, ok := w.Find("Work · " + name)
		if !ok || i > 0 && (card.Y < prev.Y || card.Y == prev.Y && card.X <= prev.X) {
			t.Fatalf("member %s out of file order: previous=%+v current=%+v", name, prev, card)
		}
		prev = card
	}
	disk, err := os.ReadFile(filepath.Join(w.Manager.Dir(), "config.yaml"))
	if err != nil || !bytes.Equal(disk, w.raw) || !bytes.Equal(client.Raw(s.Document), w.raw) {
		t.Fatalf("approved YAML changed with %s selected: %v", want, err)
	}
}

func (w *autoLiveWorkspace) checkRoute(want string) {
	t := w.t
	t.Helper()
	w.checkSelection(want)
	// Force a fresh connection through the production mixed listener.
	httpClient := http.Client{Transport: &http.Transport{DialContext: w.Manager.DialContext, DisableKeepAlives: true}, Timeout: 5 * time.Second}
	resp, err := httpClient.Get(w.origin + "/egress")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if got := resp.Header.Get("X-Test-Route"); resp.StatusCode != http.StatusNoContent || got != want {
		t.Fatalf("new connection used %q (%s), want %s", got, resp.Status, want)
	}
}

func (w *autoLiveWorkspace) beginSelection() {
	w.t.Helper()
	w.press("自动选择Work线路")
	w.press("自动选择测试目标")
	w.Type(w.origin + "/measured")
}

func (w *autoLiveWorkspace) checkProbes(want int32) {
	w.t.Helper()
	if slow, fast := w.slow.heads.Load(), w.fast.heads.Load(); slow != want || fast != want {
		w.t.Fatalf("HEAD /measured via Slow=%d Fast=%d, want %d each: %q", slow, fast, want, w.Texts())
	}
}

func TestClientAutoLiveSelectionAndUndo(t *testing.T) {
	w := mountAutoLive(t)
	w.checkRoute("Slow")
	w.beginSelection()
	w.press("核对候选")
	if !w.HasExactText(w.origin+"/measured") || !w.HasText("当前 Slow") ||
		!w.HasText("2 个节点符合条件，每个测 3 次，共 1 轮，最多 6 次探测") ||
		!w.HasText("排除 · 不属于可选代理") || !w.HasText("Slow · 原选择") || !w.HasExactText("Fast") {
		t.Fatal("incomplete selection scope", w.Texts())
	}
	w.checkProbes(0)
	w.press("确认并自动选择")
	w.awaitLive("自动选择结果", func() bool { return w.has("关闭") && !w.has("停止自动选择") })
	w.checkProbes(3)
	var chosen, other float64
	summaries := 0
	for _, line := range w.Texts() {
		switch {
		case strings.HasPrefix(line, "本轮选择 · 得分 "):
			fmt.Sscanf(line, "本轮选择 · 得分 %f", &chosen)
		case strings.HasPrefix(line, "得分 "):
			fmt.Sscanf(line, "得分 %f", &other)
		case strings.Contains(line, "失败 0/3 · 抖动"):
			summaries++
		}
	}
	if !w.HasText("内核已确认 Slow → Fast") || !w.HasText("按失败率、时延和波动综合选择") ||
		!(chosen > 0 && chosen < other) || summaries != 2 ||
		!w.HasText(w.origin+"/…") || w.HasText("/measured") {
		t.Fatal("missing comparison or confirmation", w.Texts())
	}
	state := w.Manager.State()
	if len(state.Selections) != 1 || state.Selections[0].Group != "Work" || !strings.HasPrefix(state.Selections[0].Reason, "自动选择") ||
		state.Selections[0].Previous != "Slow" || state.Selections[0].Next != "Fast" {
		t.Fatalf("actual switch not recorded: %+v", state.Selections)
	}
	change := state.Change
	if change.Revision == 0 || change.Title != "Work" || change.Before != "Slow" || change.After != "Fast" ||
		change.Path != "proxy-groups[0].proxies[2]" {
		t.Fatalf("incorrect undo or member reference: %+v", change)
	}
	w.checkRoute("Fast")
	// Undo from the still-open report. A toast can have its own close
	// button, so dismiss the dialog with Escape only after this selection.
	w.press("撤销切换")
	w.awaitLive("撤销选路", func() bool {
		return w.Checked("Work · Slow") && !w.has("正在撤销") && !w.has("正在切换代理")
	})
	state = w.Manager.State()
	if state.Change.Revision != 0 || len(state.Selections) != 2 || state.Selections[1].Reason != "撤销切换" {
		t.Fatal("report undo created another selection", state.Change, state.Selections)
	}
	w.Key(0, ui.KeyEscape)
	w.Advance(240 * time.Millisecond)
	w.checkRoute("Slow")
	if w.has("自动选择线路") || w.has("撤销Work切换") {
		t.Fatal("selection report or group undo still active", w.Texts())
	}

	// Make a fresh manual choice, then use the workspace's undo action.
	w.press("Work · Fast")
	w.awaitLive("手动切换", func() bool { return w.Checked("Work · Fast") && !w.has("正在切换代理") })
	w.checkRoute("Fast")
	w.press("撤销切换")
	w.awaitLive("顶栏撤销", func() bool { return w.Checked("Work · Slow") && !w.has("正在撤销") })
	w.checkRoute("Slow")
	w.checkProbes(3)
	if w.Manager.State().Change.Revision != 0 || w.has("撤销Work切换") {
		t.Fatal("undo still pending after restoring Slow", w.Texts())
	}
}

func TestClientAutoLiveCancelAndUnsatisfiedConstraints(t *testing.T) {
	w := mountAutoLive(t)
	checkIdle := func() {
		t.Helper()
		w.Advance(4 * time.Minute)
		w.checkSelection("Slow") // no verification GET in this test
		w.checkProbes(0)
		s := w.Manager.State()
		if w.has("自动选择线路") || w.dials.Load() != 0 || s.Change.Revision != 0 || len(s.Selections) != 0 {
			t.Fatalf("unexpected activity after cancellation: dials=%d change=%+v selections=%v UI=%q",
				w.dials.Load(), s.Change, s.Selections, w.Texts())
		}
	}

	w.beginSelection()
	w.press("连续 3 轮，每轮结束后间隔 30 秒")
	w.press("核对候选")
	if !w.has("确认并自动选择") || !w.HasText("共 3 轮，最多 18 次探测") {
		t.Fatal("missing scope for cancellation", w.Texts())
	}
	w.press("取消")
	checkIdle()

	// Slow has confirmed local attributes. Fast has no evidence for either
	// attribute. Neither may be used as a fallback for a hard constraint.
	w.press("查看Work · Slow详情")
	w.press("核实节点属性")
	w.press("已核实地区")
	w.Type("CA")
	w.press("已核实运营商")
	w.Type("Local")
	w.press("确认本地记录")
	w.press("关闭代理详情")
	for _, tc := range []struct{ field, value, excluded, unknown string }{
		{"固定地区", "JP", "地区不符", "地区未知"},
		{"固定运营商", "Other", "运营商不符", "运营商未知"},
		{"固定节点", "Absent", "已固定其他线路", ""},
		{"自动选择指定中转", "Slow", "不经指定中转", ""},
	} {
		w.beginSelection()
		if tc.field == "自动选择指定中转" {
			w.press("自动选择中转条件")
			w.press("经指定中转")
		}
		w.press(tc.field)
		w.Type(tc.value)
		w.press("核对候选")
		if w.has("确认并自动选择") || !w.HasText("没有满足全部条件的候选") ||
			!w.HasText("排除 · "+tc.excluded) || tc.unknown != "" && !w.HasText("排除 · "+tc.unknown) {
			t.Fatalf("unexpected scope for %s: %q", tc.field, w.Texts())
		}
		w.press("取消")
		checkIdle()
	}
}
