package assistview

import (
	"bytes"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/assist"
	"nelan/internal/traffic"
	"nelan/internal/ui/kit"
)

func assertCleanUI(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if reads := tt.Untracked(); len(reads) != 0 {
		t.Errorf("untracked: %v", reads)
	}
	if effects := tt.StaticEffects(); len(effects) != 0 {
		t.Errorf("static effects: %v", effects)
	}
	if writes := tt.OwnedWrites(); len(writes) != 0 {
		t.Errorf("owned writes: %v", writes)
	}
}

func setup(t *testing.T) *assist.Controller {
	t.Helper()
	t.Setenv(assist.SessionEnv, "")
	t.Setenv("NELAN_CONFIG_DIR", t.TempDir())
	root, err := os.MkdirTemp("", "nu-")
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(k, root)
	}
	t.Cleanup(func() {
		if err := os.Remove(root); err != nil {
			t.Error(err)
		}
	})
	c := &assist.Controller{}
	t.Cleanup(c.Revoke)
	return c
}

func evidence() assist.Selection {
	ok := true
	return assist.Selection{
		Status:       &assist.NetworkStatus{Role: "local", Scope: "system-proxy", Kernel: "running", ConfigVersion: "raw-version", KernelVersion: "v1.20.0"},
		Connection:   &traffic.Record{ID: "raw-id", Device: "raw-device", Host: "raw-host.test", App: "raw-process", Chain: []string{"raw-node"}, State: traffic.Failed, Reason: "timeout", Network: "tcp", Version: "raw-version"},
		Field:        &assist.Field{Name: "mode", Value: "rule", Source: "yaml", Line: 42},
		Change:       &assist.Change{BaseVersion: "raw-version", Field: "rules", From: 2, To: 1},
		Verification: &assist.Verification{RuleMatched: &ok},
	}
}

func click(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	tt.Advance(250 * time.Millisecond)
}

func inside(t *testing.T, tt *ui.Tester, label string, width, height float32) ui.Rect {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok || r.X < 0 || r.Y < 0 || r.W <= 0 || r.H <= 0 || r.X+r.W > width+1 || r.Y+r.H > height+1 {
		t.Errorf("%q lies outside %.0fx%.0f: %+v", label, width, height, r)
	}
	return r
}

func inspectImage(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	img := tt.Image()
	if img == nil || img.Bounds().Dx() == 0 {
		t.Fatal("empty render")
	}
	if dir := os.Getenv("NELAN_SCREENSHOT_DIR"); dir != "" {
		file, err := os.Create(filepath.Join(dir, "assist-"+name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		if err := png.Encode(file, img); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReviewGrantLogAndRevoke(t *testing.T) {
	controller := setup(t)
	input := evidence()
	reads := 0
	var copied string
	var c *ui.Context
	tt := ui.NewTester(func() {
		c = ui.Current()
		c.SetTheme(kit.LightTheme())
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(kit.Tokens.CardBg)).Children(func() {
			page(controller, func() assist.Selection { reads++; return input }, func(key string) error { copied = key; return nil })
		})
	}, 900, 600)
	defer tt.Close()
	if reads != 0 || controller.Credential() != "" || !tt.HasText("未授权") || tt.HasText("确认授权 15 分钟") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "预览所选证据")
	if reads != 1 || !tt.HasText("已选 0 / 7 项") || !tt.HasText("get_network_status") || controller.Credential() != "" {
		t.Fatal(tt.Texts())
	}
	inside(t, tt, "工具返回的完整脱敏内容", 900, 600)
	click(t, tt, "共享本机状态")
	click(t, tt, "连接证据")
	click(t, tt, "共享连接证据")
	if !tt.HasText("已选 2 / 7 项") || strings.Contains(strings.Join(tt.Texts(), ""), "raw-") {
		t.Fatal(tt.Texts())
	}
	inspectImage(t, tt, "review")
	click(t, tt, "重新预览")
	if !tt.HasText("已选 0 / 7 项") || controller.Credential() != "" {
		t.Fatal("reused selection")
	}
	click(t, tt, "本机状态")
	click(t, tt, "共享本机状态")
	input.Status.Kernel = "stopped"
	click(t, tt, "确认授权 15 分钟")
	state := controller.State()
	if reads != 2 || len(state.Shared) != 1 || state.Shared[0].Name != assist.GetNetworkStatus || !strings.Contains(state.Shared[0].JSON, "running") ||
		copied != "" || !tt.HasText("撤销授权") || tt.HasText("共享本机状态") || tt.HasText("连接证据") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "复制临时凭据")
	if copied == "" || copied != controller.Credential() || strings.Contains(strings.Join(tt.Texts(), ""), copied) {
		t.Fatal("incorrect or visible credential")
	}
	var out bytes.Buffer
	if err := assist.Serve(strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_network_status"}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"inspect_connection"}}
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"get_network_status","arguments":{"raw-input":"private"}}}
`), &out, copied); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	click(t, tt, "调用记录")
	if !tt.HasText("已读取") || !tt.HasText("未授权") || !tt.HasText("参数无效") || strings.Contains(strings.Join(tt.Texts(), ""), "raw-") {
		t.Fatal(tt.Texts())
	}
	inside(t, tt, "MCP 工具调用记录", 900, 600)
	tt.SetDark(true)
	c.Post(func() { c.SetTheme(kit.DarkTheme()) })
	tt.Advance(time.Second)
	inspectImage(t, tt, "audit")
	click(t, tt, "撤销授权")
	if !tt.HasText("已读取") || tt.HasText("复制临时凭据") || controller.Credential() != "" || len(controller.State().Shared) > 0 {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "脱敏预览")
	if !tt.HasText("尚未共享任何内容") || tt.HasText("确认授权 15 分钟") {
		t.Fatal(tt.Texts())
	}
	assertCleanUI(t, tt)
}

func TestNarrowPreviewCancelAndMissingEvidence(t *testing.T) {
	controller := setup(t)
	selected := evidence()
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(kit.LightTheme())
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(kit.Tokens.CardBg)).Children(func() {
			Page(controller, func() assist.Selection { return selected })
		})
	}, 440, 540)
	defer tt.Close()
	click(t, tt, "预览所选证据")
	for _, size := range [][2]float32{{440, 540}, {360, 496}, {720, 470}, {1100, 720}} {
		w, h := size[0], size[1]
		tt.Resize(w, h)
		tt.Advance(time.Second)
		for _, label := range []string{"共享本机状态", "确认授权 15 分钟", "重新预览", "验证结果", "工具返回的完整脱敏内容"} {
			r := inside(t, tt, label, w, h)
			if label == "工具返回的完整脱敏内容" && r.H < 65 {
				t.Errorf("preview too small for %.0fx%.0f: %+v", w, h, r)
			}
		}
		if w == 360 || w == 720 {
			inspectImage(t, tt, fmt.Sprintf("%.0f", w))
		}
	}
	click(t, tt, "修改候选")
	click(t, tt, "共享修改候选")
	click(t, tt, "取消预览")
	if controller.Credential() != "" || !tt.HasText("预览所选证据") {
		t.Fatal(tt.Texts())
	}
	selected = assist.Selection{}
	click(t, tt, "预览所选证据")
	if tt.HasText("确认授权 15 分钟") || !tt.HasText("请先选择连接、字段、修改候选或已有验证结果。") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "调用记录")
	if !tt.HasText("暂无调用记录") {
		t.Fatal(tt.Texts())
	}
	assertCleanUI(t, tt)
}

func TestRemountAndExternalRevocation(t *testing.T) {
	controller := setup(t)
	if err := controller.Authorize(assist.Prepare(evidence()), []string{assist.VerifyChange}); err != nil {
		t.Fatal(err)
	}
	shown := ui.NewSignal(true)
	tt := ui.NewTester(func() {
		ui.Show(shown, func() { Page(controller, nil) }, func() { ui.Text("其他页面") })
	}, 620, 500)
	defer tt.Close()
	if !tt.HasText("已共享") {
		t.Fatal(tt.Texts())
	}
	shown.Set(false)
	tt.Advance(time.Second)
	if controller.Credential() == "" || !tt.HasText("其他页面") {
		t.Fatal("page lost workspace grant")
	}
	shown.Set(true)
	tt.Advance(time.Second)
	if !tt.HasText("撤销授权") || !tt.HasText("verify_change") {
		t.Fatal(tt.Texts())
	}
	controller.Revoke()
	tt.Advance(time.Second)
	if tt.HasText("已共享") || !tt.HasText("未授权") {
		t.Fatal(tt.Texts())
	}
	assertCleanUI(t, tt)
}

func TestEveryScopeNeedsOptIn(t *testing.T) {
	controller := setup(t)
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(kit.DarkTheme())
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(kit.Tokens.CardBg)).Children(func() {
			page(controller, evidence, func(string) error { return fmt.Errorf("untrusted clipboard text") })
		})
	}, 360, 496)
	defer tt.Close()
	click(t, tt, "预览所选证据")
	for i, section := range assist.Prepare(evidence()).Sections() {
		click(t, tt, section.Title)
		if !tt.HasText(section.Name) || !tt.HasText(section.Description()) || controller.Credential() != "" {
			t.Fatal("unexpected sharing state for", section.Name, tt.Texts())
		}
		inside(t, tt, "工具返回的完整脱敏内容", 360, 496)
		click(t, tt, "共享"+section.Title)
		if !tt.HasText(fmt.Sprintf("已选 %d / 7 项", i+1)) {
			t.Fatal(tt.Texts())
		}
	}
	click(t, tt, "共享验证结果")
	click(t, tt, "确认授权 15 分钟")
	if len(controller.State().Shared) != 6 || tt.HasText("验证结果") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "复制临时凭据")
	if !tt.HasText("未能复制，请检查授权状态和剪贴板权限。") || strings.Contains(strings.Join(tt.Texts(), ""), "untrusted") {
		t.Fatal(tt.Texts())
	}
	inside(t, tt, "撤销授权", 360, 496)
	inside(t, tt, "工具返回的完整脱敏内容", 360, 496)
	click(t, tt, "撤销授权")
	assertCleanUI(t, tt)
}
