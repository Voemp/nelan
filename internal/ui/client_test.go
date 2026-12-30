package workspace

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"nelan/internal/access"
	"nelan/internal/app"
	"nelan/internal/client"
	"nelan/internal/device"
	"nelan/internal/mihomo"
)

type viewEngine struct {
	client.Engine
	status mihomo.Status
	choice string
}

func (f *viewEngine) Status() mihomo.Status { return f.status }
func (f *viewEngine) Reload(ctx context.Context, raw []byte) error {
	if !f.status.Running {
		return mihomo.ErrNotRunning
	}
	return f.Apply(ctx, raw)
}
func (f *viewEngine) Check(ctx context.Context, _ []byte) error { return ctx.Err() }
func (f *viewEngine) Apply(ctx context.Context, _ []byte) error {
	f.status = mihomo.Status{Running: true, StartedAt: time.Now(), PID: 8, Version: "v1.19.36"}
	f.choice = "DIRECT"
	return ctx.Err()
}
func (f *viewEngine) Stop(context.Context) error                         { f.status = mihomo.Status{}; return nil }
func (f *viewEngine) Select(_ context.Context, group, node string) error { f.choice = node; return nil }
func (f *viewEngine) Snapshot(ctx context.Context) (mihomo.Snapshot, error) {
	return mihomo.Snapshot{Status: f.status, At: time.Now(), Proxies: map[string]mihomo.Proxy{"默认": {Now: f.choice, All: []string{"DIRECT", "REJECT"}}}}, ctx.Err()
}

const uiSample = "# keep comments\nmode: rule\nproxy-groups:\n  - name: 默认\n    type: select\n    proxies: [DIRECT, REJECT]\nrules:\n  - DOMAIN,example.org,默认\n  - MATCH,DIRECT\n"

type clientTester struct {
	*ui.Tester
	*ClientOptions
	t       *testing.T
	ctrl    *Controller
	service *app.Service
}

func mountClient(t *testing.T, width, height float32) *clientTester {
	t.Helper()
	dir := t.TempDir()
	secrets := testSecrets{}
	svc, err := app.Open(filepath.Join(dir, "config.json"), secrets, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	m, err := client.Open(client.Options{Dir: filepath.Join(dir, "mihomo"), Core: &viewEngine{}, Service: svc, Access: access.New(svc)})
	if err != nil {
		t.Fatal(err)
	}
	mesh, err := device.New(device.Options{Dir: dir, Secrets: secrets})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "sample.yaml")
	if err := os.WriteFile(path, []byte(uiSample), 0600); err != nil {
		t.Fatal(err)
	}
	o := &ClientOptions{Manager: m, Mesh: mesh, Secrets: secrets, Dir: dir, PickYAML: func(context.Context) (string, error) { return path, nil }}
	w := &clientTester{ClientOptions: o, ctrl: &Controller{}, t: t, service: svc}
	t.Cleanup(func() {
		if w.Tester != nil {
			assertCleanUI(t, w.Tester)
			w.Close()
		}
		if err := m.Close(context.Background()); err != nil {
			t.Error(err)
		}
		if err := mesh.Close(); err != nil {
			t.Error(err)
		}
		if w.ctrl.ShowDevices() {
			t.Error("handler survived teardown")
		}
	})
	w.Tester = ui.NewTester(View(svc, "", NetworkOptions{Controller: w.ctrl, Client: o}), width, height)
	w.await("启动检查", func() bool { return !w.has("正在检查启动状态") })
	return w
}
func (w *clientTester) has(label string) bool { _, ok := w.Find(label); return ok }
func (w *clientTester) await(label string, ok func() bool) {
	w.t.Helper()
	end := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(end) {
			w.t.Fatalf("等待 %s 超时 %q", label, w.Texts())
		}
		w.Advance(16 * time.Millisecond)
		runtime.Gosched()
	}
	w.Advance(240 * time.Millisecond)
}
func (w *clientTester) press(label string) {
	w.t.Helper()
	if err := w.Click(label); err != nil {
		w.t.Fatalf("%q %v, 界面: %q", label, err, w.Texts())
	}
	w.Advance(240 * time.Millisecond)
}
func (w *clientTester) importFile() {
	w.t.Helper()
	w.press("导入已有 YAML")
	w.await("预览", func() bool { return w.has("确认应用全部") })
	if w.Manager.State().Document != nil {
		w.t.Fatal("未确认已经应用")
	}
	w.press("确认应用全部")
	w.await("应用", func() bool { return w.has("停止内核") })
	if !bytes.Equal(client.Raw(w.Manager.State().Document), []byte(uiSample)) {
		w.t.Fatal("未保留 YAML 原文")
	}
}

func TestClientWelcomeAndPages(t *testing.T) {
	w := mountClient(t, 1360, 860)
	for _, text := range []string{"使用另一台设备", "导入已有 YAML", "粘贴机场订阅"} {
		if !w.has(text) {
			t.Fatal(text)
		}
	}
	if w.has("停止内核") || w.has("管理接入点") || w.has("代理节点") {
		t.Fatal("unexpected new user state")
	}
	w.importFile()
	for _, d := range destinations {
		t.Log("page", d.name)
		w.press(d.name)
		assertCleanUI(t, w.Tester)
	}
	w.press("收起侧边栏")
	w.press("展开侧边栏")
	w.Key(ui.Cmd, ui.KeyK)
	w.Advance(250 * time.Millisecond)
	if !w.has("全局搜索") {
		t.Fatal("搜索未打开")
	}
	w.Key(0, ui.KeyEscape)
	w.Advance(250 * time.Millisecond)
	w.ctrl.ShowDevices()
	w.Advance(250 * time.Millisecond)
	w.ctrl.ShowSettings()
	w.Advance(250 * time.Millisecond)
	w.press("深色")
	w.await("主题设置落盘", func() bool { return w.service.Appearance().Theme == "dark" })
	w.press("MCP 与诊断授权")
	w.press("返回诊断")
	w.press("首页")
	w.press("停止内核")
	w.press("停止内核")
	w.await("暂停", func() bool { return w.has("启动内核") })
	w.press("启动内核")
	w.await("启动", func() bool { return w.has("停止内核") })
}

func TestClientCompactWelcomeAndAccess(t *testing.T) {
	w := mountClient(t, 840, 560)
	for _, s := range []string{"使用另一台设备", "粘贴机场订阅", "导入已有 YAML", "设置"} {
		r, ok := w.Find(s)
		if !ok || r.Y < 0 || r.Y+r.H > 560 || r.X+r.W > 840 {
			t.Errorf("%s: %v", s, r)
		}
	}
	w.press("安全接入")
	w.press("启用安全接入")
	w.press("启用")
	w.await("独立安全接入", func() bool {
		return w.service.AccessEnabled() && strings.Contains(strings.Join(w.Texts(), ""), "添加接入点")
	})
	for _, s := range []string{"应用", "覆写", "日志", "首页", "配置编辑器"} {
		w.press(s)
	}
}

func TestClientEditorShortcutReturnsToPageAndPreservesDraft(t *testing.T) {
	w := mountClient(t, 1360, 860)
	w.importFile()
	w.press("规则")
	w.Resize(840, 560)
	w.Advance(240 * time.Millisecond)
	for _, label := range []string{"设置", "收起侧边栏", "放大编辑器"} {
		if r, ok := w.Find(label); !ok || r.Y < 0 || r.Y+r.H > 560 {
			t.Fatalf("%s after resize: %v", label, r)
		}
	}
	w.Key(ui.Cmd, ui.KeyPeriod)
	w.await("放大编辑器", func() bool { return w.has("返回工作区") })
	if err := w.Focus("最终配置 YAML，可直接编辑"); err != nil {
		t.Fatal(err)
	}
	w.Key(ui.Cmd, ui.KeyA)
	w.Type(uiSample + "# shortcut draft\n")
	w.Advance(240 * time.Millisecond)
	w.Key(ui.Cmd, ui.KeyPeriod)
	w.await("回到规则", func() bool { return w.has("上游差异") && w.has("放大编辑器") && w.has("草稿") })
	w.Key(ui.Cmd, ui.KeyComma)
	w.await("打开设置", func() bool { return w.has("外观与配置") })
	w.Key(ui.Cmd, ui.KeyPeriod)
	w.await("保留草稿", func() bool { return w.has("返回工作区") && w.has("草稿") })
	w.Key(ui.Cmd, ui.KeyZ)
	w.Advance(240 * time.Millisecond)
	if w.has("草稿") || string(w.Manager.State().Document.Raw) != uiSample {
		t.Fatal("editor lost undo history or wrote to disk", w.Texts())
	}
}

func TestClientDraftChangedDuringReview(t *testing.T) {
	w := mountClient(t, 1080, 700)
	w.importFile()
	replace := func(raw string) {
		t.Helper()
		if err := w.Focus("最终配置 YAML，可直接编辑"); err != nil {
			t.Fatal(err)
		}
		w.Key(ui.Cmd, ui.KeyA)
		w.Type(raw)
		w.Advance(200 * time.Millisecond)
	}
	w.press("放大编辑器")
	replace(uiSample + "# old\n")
	w.Key(ui.Cmd, ui.KeyS)
	w.await("第一次预览", func() bool { return w.has("确认应用全部") })
	newest := uiSample + "# revised in sidebar\n"
	replace(newest)
	w.press("确认应用全部")
	if !w.has("草稿已更新") || string(w.Manager.State().Document.Raw) != uiSample {
		t.Fatal("误用了旧草稿", w.Texts())
	}
	w.press("重新预览")
	w.await("复核新草稿", func() bool { return w.has("确认应用全部") && !w.has("正在比较配置") })
	w.press("确认应用全部")
	w.await("应用最新版本", func() bool { return string(w.Manager.State().Document.Raw) == newest })
}
