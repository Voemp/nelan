//go:build e2e

package e2e

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"nelan/tests/testutil"
)

// Watch both node endpoints. A preview may fetch the source on request, but
// neither a preview nor switching a selector should connect to a proxy.
func watchedNode(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
			t.Errorf("未经请求连接了回环节点 %s", ln.Addr())
		}
	}()
	t.Cleanup(func() {
		ln.Close()
		<-done
	})
	return ln.Addr().(*net.TCPAddr).Port
}

func (w *liveClient) pressLabel(label string) {
	w.t.Helper()
	var id string
	w.until(label, func(tr autoTree) bool {
		for _, n := range tr.Nodes {
			if n.Label == label && slices.Contains(n.Actions, "press") && !nodeHasState(n, "offscreen") && !nodeHasState(n, "disabled") {
				id = n.ID
				return true
			}
		}
		return false
	})
	w.pressID(w.t, w.id, id)
	w.idle(w.t, w.id)
}

func visibleLabel(tr autoTree, label string) (autoNode, bool) {
	for _, n := range tr.Nodes {
		if n.Label == label && !nodeHasState(n, "offscreen") && n.Bounds.Width > 0 && n.Bounds.Height > 0 {
			return n, true
		}
	}
	return autoNode{}, false
}

func TestE2EFirstSubscription(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "nelan-subscription")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build := exec.Command("go", "build", "-tags", "e2e", "-o", bin, "../..")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}

	// Both the fixed-route template and the full feed use a free loopback
	// port. The groups and members deliberately aren't in lexical order.
	addr := testutil.MixedLoopback(t)
	feed := fmt.Sprintf(`mixed-port: %d
allow-lan: false
bind-address: 127.0.0.1
mode: rule
ipv6: false
geo-auto-update: false
find-process-mode: off
dns: {enable: false}
tun: {enable: false}
proxies:
  - {name: "Zulu", type: socks5, server: 127.0.0.1, port: %d}
  - {name: Alpha, type: socks5, server: 127.0.0.1, port: %d}
proxy-groups:
  - {name: 默认, type: select, proxies: [Alpha]}
  - {name: 备用, type: select, proxies: ["Zulu", Alpha]}
rules:
  - IP-CIDR,127.0.0.1/32,备用,no-resolve
  - MATCH,REJECT
`, addr.Port, watchedNode(t), watchedNode(t))
	nextFeed := strings.NewReplacer("Zulu", "Tango", "proxies: [Alpha]", "proxies: [Tango]",
		"127.0.0.1/32,备用", "127.0.0.1/32,REJECT").Replace(feed)
	var updated atomic.Bool
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/feed" {
			t.Errorf("未预期的请求 %s %s", r.Method, r.URL.Path)
			http.NotFound(rw, r)
			return
		}
		if updated.Load() {
			fmt.Fprint(rw, nextFeed)
		} else {
			fmt.Fprint(rw, feed)
		}
	}))
	t.Cleanup(server.Close)
	w := startWorkspace(t, bin, "1360x860")
	dest := filepath.Join(w.dir, "mihomo", "config.yaml")
	assertPreview := func(wantReads int32) {
		t.Helper()
		if _, err := os.Stat(dest); !os.IsNotExist(err) {
			t.Fatalf("首次确认前不应安装 YAML，stat = %v", err)
		}
		if got := reads.Load(); got != wantReads {
			t.Fatalf("订阅读取次数 = %d，预期 %d", got, wantReads)
		}
	}
	w.press("start-subscription")
	w.wait("sub-url")
	w.setValue(t, w.id, "sub-name", "本机订阅")
	w.setValue(t, w.id, "sub-url", server.URL+"/feed")
	w.press("sub-advanced")
	w.wait("sub-groups")
	w.setValue(t, w.id, "sub-groups", "备用")
	w.press("sub-save")
	w.wait("sub-sources")
	assertPreview(0)

	w.pressLabel("预览更新")
	w.until("完整配置候选", func(tr autoTree) bool {
		return treeHasKey(tr, "sub-submit") && treeHasLabel(tr, "以完整 YAML 建立配置") && treeHasLabel(tr, "2 个输出节点")
	})
	assertPreview(1)
	w.press("sub-policy")
	w.wait("sub-template")
	w.press("sub-template")
	w.wait("sub-mixed-port")
	w.setValue(t, w.id, "sub-mixed-port", fmt.Sprint(addr.Port))
	w.press("sub-route-mode")
	w.pressLabel("指定线路")
	w.wait("sub-condition")
	w.setValue(t, w.id, "sub-condition", "Alpha")
	w.press("sub-policy-apply")
	tr := w.until("指定线路的新手模板", func(tr autoTree) bool {
		return treeHasKey(tr, "sub-submit") && treeHasLabel(tr, "使用新手模板") && treeHasLabel(tr, "MATCH,代理") &&
			treeHasLabel(tr, fmt.Sprintf("混合端口 %d", addr.Port))
	})
	if treeHasLabel(tr, "url-test") || !treeHasLabel(tr, "按已确认条件固定") || !treeHasLabel(tr, "创建手动选择组“备用”") {
		t.Fatal("新手模板应仅包含固定线路和手动组")
	}
	assertPreview(1)
	w.shot("subscription-template")
	w.press("sub-submit")
	if n := w.wait("review-apply"); os.Getenv("NELAN_MIHOMO_TEST_BINARY") != "" && nodeHasState(n, "disabled") {
		t.Fatal("自选可用端口的新手模板无法确认")
	}
	w.pressLabel("顺序与引用")
	w.until("首次候选的组、节点与规则", func(tr autoTree) bool {
		return treeHasLabel(tr, "1 条规则、2 个策略组和 2 个节点") && treeHasLabel(tr, "引用第 2 个节点")
	})
	assertPreview(1)
	w.shot("subscription-review")
	w.press("review-cancel")
	w.until("撤回候选", func(tr autoTree) bool {
		return treeHasKey(tr, "sub-sources") && treeHasLabel(tr, "未采纳") && treeHasLabel(tr, "已跟踪 0 个节点")
	})
	assertPreview(1)

	if os.Getenv("NELAN_MIHOMO_TEST_BINARY") == "" {
		t.Log("未指定本地内核，已验证订阅候选、审阅与撤回")
		return
	}
	w.pressLabel("预览更新")
	w.until("重新预览完整来源", func(tr autoTree) bool {
		return treeHasKey(tr, "sub-submit") && treeHasLabel(tr, "以完整 YAML 建立配置")
	})
	w.press("sub-submit")
	w.wait("review-apply")
	assertPreview(2)
	w.press("review-apply")
	tr = w.until("首次订阅启用内核", func(tr autoTree) bool {
		return treeHasKey(tr, "core-power") && treeHasLabel(tr, "停止内核")
	})
	for _, key := range []string{"client-proxy", "client-tun", "client-mesh"} {
		if nodeHasState(findNodeByKey(t, tr, key), "checked") {
			t.Fatalf("首次启用不应自动打开 %s", key)
		}
	}
	assertActive := func(want string, wantReads int32) {
		t.Helper()
		if data, err := os.ReadFile(dest); err != nil || string(data) != want {
			t.Fatalf("生效 YAML 与预期不符，读取错误 %v\n%s", err, data)
		}
		if got := reads.Load(); got != wantReads {
			t.Fatalf("订阅读取次数 = %d，预期 %d", got, wantReads)
		}
	}
	assertActive(feed, 2)
	w.press("nav-proxies")
	w.wait("proxies-list")
	waitChoice := func(want string, undo bool) {
		t.Helper()
		w.until("备用组选择 "+want, func(tr autoTree) bool {
			main, ok := visibleLabel(tr, "默认 · Alpha")
			zulu, okZ := visibleLabel(tr, "备用 · Zulu")
			alpha, okA := visibleLabel(tr, "备用 · Alpha")
			if !ok || !okZ || !okA || !nodeHasState(main, "selected") ||
				nodeHasState(zulu, "selected") != (want == "Zulu") || nodeHasState(alpha, "selected") != (want == "Alpha") ||
				treeHasKey(tr, "change-undo") != undo {
				return false
			}
			if main.Bounds.Y >= zulu.Bounds.Y || zulu.Bounds.Y > alpha.Bounds.Y ||
				zulu.Bounds.Y == alpha.Bounds.Y && zulu.Bounds.X >= alpha.Bounds.X {
				t.Fatal("代理组或组内节点没有按照订阅顺序显示")
			}
			return true
		})
		assertActive(feed, 2)
	}
	waitChoice("Zulu", false)
	w.pressLabel("备用 · Alpha")
	waitChoice("Alpha", true)
	w.shot("subscription-switch")
	w.press("change-undo")
	waitChoice("Zulu", false)

	// Follow both sides of a group membership, including an explicit
	// request to locate its reference and then its definition. Neither
	// navigation nor inspection should select a different node.
	w.press("proxies-dependencies")
	w.wait("dependency-objects")
	w.pressLabel("查看策略组 备用")
	w.wait("dependency-links")
	w.pressLabel("定位组成员 2 · Alpha")
	w.until("小编辑器定位组内引用", func(tr autoTree) bool { return treeHasLabel(tr, "查看说明 · 组内引用") })
	w.pressLabel("追踪组成员 2 · Alpha")
	w.pressLabel("定位定义")
	w.until("两处反向引用", func(tr autoTree) bool {
		return treeHasLabel(tr, "查看说明 · 节点定义") && treeHasLabel(tr, "追踪组成员 1 · 默认") && treeHasLabel(tr, "追踪组成员 2 · 备用")
	})
	w.shot("subscription-dependencies")
	w.pressLabel("上一级")
	w.pressLabel("被引用")
	w.pressLabel("追踪规则出口 · 规则 1")
	w.pressLabel("定位定义")
	w.until("小编辑器定位来源规则", func(tr autoTree) bool { return treeHasLabel(tr, "查看说明 · 目标地址段") })
	w.shot("subscription-rule-reference")
	w.pressLabel("返回代理")
	waitChoice("Zulu", false)

	w.press("nav-rules")
	w.until("按来源顺序展示规则", func(tr autoTree) bool {
		first, ok := visibleLabel(tr, "第 1 条，IP-CIDR,127.0.0.1/32,备用,no-resolve")
		last, okLast := visibleLabel(tr, "第 2 条，MATCH,REJECT")
		return ok && okLast && first.Bounds.Y < last.Bounds.Y
	})
	w.shot("subscription-rules")
	w.press("nav-subscriptions")
	w.until("核对来源已批准", func(tr autoTree) bool {
		return treeHasKey(tr, "sub-origins") && treeHasLabel(tr, "已跟踪 2 个节点") && treeHasLabel(tr, "已批准")
	})
	assertActive(feed, 2)

	// Add a local rule and another reference to Zulu through the real editor.
	// A later upstream rename should follow both references, but leave the
	// hand-edited groups, rules and comments intact.
	manual := strings.NewReplacer("proxies: [Alpha]", `proxies: [Alpha, "Zulu"]`,
		"rules:\n", "rules:\n  # 本地优先规则\n  - IP-CIDR,127.0.0.2/32,默认,no-resolve\n").Replace(feed)
	w.press("yaml-expand")
	w.wait("editor-history")
	w.input(map[string]any{"type": "key", "key": "CmdOrCtrl+A"}, map[string]any{"type": "text", "text": manual})
	w.key("CmdOrCtrl+S")
	w.wait("review-apply")
	assertActive(feed, 2)
	w.press("review-apply")
	w.until("手改配置启用", func(tr autoTree) bool { return treeHasKey(tr, "core-power") && treeHasLabel(tr, "停止内核") })
	assertActive(manual, 2)
	updated.Store(true)
	w.press("nav-subscriptions")
	w.wait("sub-origins")
	assertActive(manual, 2)
	w.pressLabel("预览更新")
	tr = w.until("仅更新节点及引用", func(tr autoTree) bool {
		return treeHasKey(tr, "sub-submit") && treeHasLabel(tr, "仅更新节点") && treeHasLabel(tr, "Zulu → Tango")
	})
	if treeHasKey(tr, "sub-policy") || !treeHasLabel(tr, "1 项变更") {
		t.Fatal("已有配置的订阅更新只应提议节点变更")
	}
	assertActive(manual, 3)
	w.shot("subscription-update")
	// Hit-test at the button center. An accessibility press would bypass
	// floating messages still covering the footer after a quick undo.
	b := w.wait("sub-submit").Bounds
	w.input(map[string]any{"type": "click", "x": b.X + b.Width/2, "y": b.Y + b.Height/2})
	w.wait("review-apply")
	assertActive(manual, 3)
	w.press("review-apply")
	w.until("更新来源基线", func(tr autoTree) bool {
		return treeHasKey(tr, "sub-origins") && treeHasLabel(tr, "Tango") && treeHasLabel(tr, "已批准")
	})
	want := strings.ReplaceAll(manual, "Zulu", "Tango")
	assertActive(want, 3)
	w.press("nav-proxies")
	w.until("内核已加载改名的节点", func(tr autoTree) bool {
		_, first := visibleLabel(tr, "默认 · Tango")
		current, second := visibleLabel(tr, "备用 · Tango")
		return first && second && nodeHasState(current, "selected")
	})
	w.press("nav-rules")
	w.until("更新后保留本地优先级", func(tr autoTree) bool {
		return treeHasLabel(tr, "第 1 条，IP-CIDR,127.0.0.2/32,默认,no-resolve") &&
			treeHasLabel(tr, "第 2 条，IP-CIDR,127.0.0.1/32,备用,no-resolve") && treeHasLabel(tr, "第 3 条，MATCH,REJECT")
	})
	w.press("nav-home")
	w.press("core-power")
	w.wait("client-confirm")
	w.press("client-confirm")
	w.until("停止内核", func(tr autoTree) bool { return treeHasLabel(tr, "启动内核") })
	assertActive(want, 3)
}
