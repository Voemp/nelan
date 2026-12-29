//go:build e2e

package e2e

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/proxy"
	"nelan/tests/testutil"
)

type liveClient struct {
	*autoClient
	t         *testing.T
	id        int
	dir, size string
}

func startWorkspace(t *testing.T, exe, size string) *liveClient {
	t.Helper()
	dir := t.TempDir()
	sockDir, err := os.MkdirTemp("", "mg-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(sockDir) })
	socket := filepath.Join(sockDir, "a.sock")
	cmd := exec.Command(exe)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.Env = append(os.Environ(), "NELAN_DISABLE_AUTO_UPDATE=1", "NELAN_CONFIG_DIR="+dir,
		"NELAN_E2E_SIZE="+size, "MYGO_AUTOMATION="+socket)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait(); close(done) }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		select {
		case <-done:
			if t.Failed() {
				t.Log(stderr.String())
			}
		case <-time.After(8 * time.Second):
			t.Error("窗口进程未能退出")
		}
	})
	c := dialAutomationSocket(t, socket, done)
	t.Cleanup(func() { c.Close() })
	for deadline := time.Now().Add(12 * time.Second); time.Now().Before(deadline); {
		for _, x := range c.windows(t) {
			if x.Kind == "content" && x.Visible {
				w := &liveClient{c, t, x.ID, dir, size}
				w.until("首页", func(tr autoTree) bool {
					return treeHasKey(tr, "start-import") && !treeHasLabel(tr, "正在检查启动状态")
				})
				return w
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatal("未创建主窗口")
	return nil
}
func (w *liveClient) until(label string, check func(autoTree) bool) autoTree {
	w.t.Helper()
	var tr autoTree
	for deadline := time.Now().Add(12 * time.Second); time.Now().Before(deadline); {
		w.idle(w.t, w.id)
		tr = w.tree(w.t, w.id)
		if check(tr) {
			return tr
		}
		time.Sleep(40 * time.Millisecond)
	}
	var labels []string
	for _, x := range tr.Nodes {
		if x.Label != "" {
			labels = append(labels, x.Label)
		}
	}
	w.t.Fatalf("等待 %s 超时 %v", label, labels)
	return tr
}
func (w *liveClient) wait(key string) autoNode {
	w.t.Helper()
	tr := w.until(key, func(tr autoTree) bool { return treeHasKey(tr, key) })
	return findNodeByKey(w.t, tr, key)
}
func (w *liveClient) press(key string) {
	w.t.Helper()
	w.pressKey(w.t, w.id, key)
	w.idle(w.t, w.id)
}
func (w *liveClient) input(events ...map[string]any) {
	w.t.Helper()
	w.call(w.t, "input", map[string]any{"window": w.id, "events": events})
	w.idle(w.t, w.id)
}
func (w *liveClient) key(key string) { w.input(map[string]any{"type": "key", "key": key}) }
func (w *liveClient) shot(name string) {
	w.t.Helper()
	if os.Getenv("NELAN_SCREENSHOT_DIR") != "" {
		w.idle(w.t, w.id)
		testutil.SavePNGIfConfigured(w.t, "client_"+w.size+"_"+name+".png", w.capturePNG(w.t, w.id))
	}
}

func TestE2EClientWorkspace(t *testing.T) {
	name := "nelan-workspace"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	bin := filepath.Join(t.TempDir(), name)
	build := exec.Command("go", "build", "-tags", "e2e", "-o", bin, "../..")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	for _, size := range []string{"1360x860", "1080x700", "840x560"} {
		t.Run(size, func(t *testing.T) {
			w := startWorkspace(t, bin, size)
			tr := w.tree(t, w.id)
			last := 0.0
			for i, id := range []string{"home", "proxies", "connections", "rules", "subscriptions", "devices", "diagnostics"} {
				want := []string{"首页", "代理", "连接", "规则", "订阅", "设备", "诊断"}[i]
				n := findNodeByKey(t, tr, "nav-"+id)
				if n.Label != want || n.Bounds.Y <= last {
					t.Fatalf("导航 %s %+v", want, n)
				}
				last = n.Bounds.Y
			}
			for _, key := range []string{"start-subscription", "start-import", "start-device", "start-access", "nav-settings"} {
				n := findNodeByKey(t, tr, key)
				if n.Bounds.Width < 1 || n.Bounds.Y < 0 || n.Bounds.Y+n.Bounds.Height > findNodeByKey(t, tr, "sidebar").Bounds.Height+33 {
					t.Fatalf("入口超出窗口 %s %+v", key, n.Bounds)
				}
			}
			w.shot("welcome")
			w.key("CmdOrCtrl+K")
			w.wait("global-query")
			w.setValue(t, w.id, "global-query", "设备")
			w.key("Enter")
			w.wait("page-devices")
			w.key("CmdOrCtrl+1")
			w.wait("start-import")
			if size != "840x560" {
				edge := w.wait("sidebar-resize").Bounds
				event := func(kind string, x float64) map[string]any {
					return map[string]any{"type": kind, "x": x, "y": edge.Y + 90}
				}
				w.input(event("pointerDown", edge.X+2), event("pointerMove", edge.X+42), event("pointerUp", edge.X+42))
				assertNear(t, "侧栏调宽", w.wait("sidebar").Bounds.Width, 288, 1)
				click := event("click", w.wait("sidebar-resize").Bounds.X+2)
				click["clicks"] = 2
				w.input(click)
				assertNear(t, "侧栏复位", w.wait("sidebar").Bounds.Width, 248, 1)
			}
			if os.Getenv("NELAN_MIHOMO_TEST_BINARY") == "" {
				t.Log("未指定本地内核，仅验证原生界面")
				return
			}
			w.exerciseCore()
		})
	}
}

func (w *liveClient) exerciseCore() {
	t := w.t
	addr := testutil.MixedLoopback(t)
	raw := fmt.Sprintf("# 保留这一行注释\nmixed-port: %d\nallow-lan: false\nbind-address: 127.0.0.1\nmode: rule\nipv6: false\ngeo-auto-update: false\nlog-level: silent\nfind-process-mode: off\ndns: {enable: false}\ntun: {enable: false}\nproxy-groups:\n  - name: 本地验证\n    type: select\n    proxies: [DIRECT, REJECT]\nrules:\n  - MATCH,本地验证\n", addr.Port)
	if err := os.WriteFile(filepath.Join(w.dir, "sample.yaml"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(w.dir, "mihomo", "config.yaml")
	w.press("start-import")
	w.wait("review-apply")
	w.shot("review")
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatal("确认之前不得安装候选")
	}
	apply := func(expected string) {
		t.Helper()
		w.press("review-apply")
		w.until("内核启动", func(tr autoTree) bool { return treeHasKey(tr, "core-power") && treeHasLabel(tr, "停止内核") })
		if data, err := os.ReadFile(dest); err != nil || !bytes.Equal(data, []byte(expected)) {
			t.Fatalf("启用的原文不符 %v", err)
		}
	}
	apply(raw)
	w.shot("home")
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		if c, e := ln.Accept(); e == nil {
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(90 * time.Second))
			_, _ = io.Copy(c, c)
		}
	}()
	d, err := proxy.SOCKS5("tcp4", addr.String(), nil, &net.Dialer{Timeout: 3 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := d.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	ping := []byte("verified through the workspace")
	if _, err := conn.Write(ping); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(ping))
	if _, err := io.ReadFull(conn, got); err != nil || !bytes.Equal(got, ping) {
		t.Fatalf("本机回包 %v", err)
	}
	w.wait("recent-0")
	w.shot("traffic")
	w.press("recent-0")
	w.wait("connection-topology")
	w.shot("connection")
	w.press("connection-topology")
	w.wait("topology-back")
	w.shot("topology")
	w.press("topology-back")
	w.wait("connection-diagnose")
	w.press("connection-diagnose")
	w.wait("diagnostics-assist")
	w.shot("diagnosis")
	w.press("diagnostics-assist")
	w.wait("back-diagnosis")
	w.shot("assist")
	for _, id := range []string{"proxies", "rules", "subscriptions", "devices", "settings"} {
		w.press("nav-" + id)
		w.wait("page-" + id)
		w.shot(id)
	}
	w.press("theme-dark")
	w.press("nav-home")
	w.shot("dark")
	w.press("yaml-expand")
	w.wait("editor-history")
	w.shot("editor")
	if w.size == "1360x860" {
		next := strings.Replace(raw, "保留这一行注释", "从编辑器修改", 1)
		w.input(map[string]any{"type": "key", "key": "CmdOrCtrl+A"}, map[string]any{"type": "text", "text": next})
		w.key("CmdOrCtrl+S")
		w.wait("review-apply")
		apply(next)
		w.press("yaml-expand")
		w.press("editor-history")
		key := fmt.Sprintf("history-preview-%x", sha256.Sum256([]byte(raw)))
		w.wait(key)
		w.shot("history")
		w.press(key)
		w.wait("review-apply")
		apply(raw)
	} else {
		w.press("nav-home")
	}
	w.press("core-power")
	w.wait("client-confirm")
	w.press("client-confirm")
	w.until("内核停止", func(tr autoTree) bool { return treeHasLabel(tr, "启动内核") })
	if c, e := net.DialTimeout("tcp4", addr.String(), 100*time.Millisecond); e == nil {
		c.Close()
		t.Fatal("停止后仍在监听")
	}
}
