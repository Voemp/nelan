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
	"sync/atomic"
	"testing"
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

	// Start with a complete, offline-safe source. Only opt into the template
	// after choosing a fixed route, so no url-test group reaches Mihomo.
	feed := fmt.Sprintf(`proxies:
  - {name: Zulu, type: socks5, server: 127.0.0.1, port: %d}
  - {name: Alpha, type: socks5, server: 127.0.0.1, port: %d}
rules:
  - MATCH,REJECT
`, watchedNode(t), watchedNode(t))
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/feed" {
			t.Errorf("未预期的请求 %s %s", r.Method, r.URL.Path)
			http.NotFound(rw, r)
			return
		}
		fmt.Fprint(rw, feed)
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
	w.press("sub-route-mode")
	w.pressLabel("指定线路")
	w.wait("sub-condition")
	w.setValue(t, w.id, "sub-condition", "Alpha")
	w.press("sub-policy-apply")
	tr := w.until("指定线路的新手模板", func(tr autoTree) bool {
		return treeHasKey(tr, "sub-submit") && treeHasLabel(tr, "使用新手模板") && treeHasLabel(tr, "MATCH,代理")
	})
	if treeHasLabel(tr, "url-test") || !treeHasLabel(tr, "按已确认条件固定") || !treeHasLabel(tr, "创建手动选择组“备用”") {
		t.Fatal("新手模板应仅包含固定线路和手动组")
	}
	assertPreview(1)
	w.shot("subscription-template")
	w.press("sub-submit")
	w.wait("review-apply")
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
}
