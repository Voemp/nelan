package editor

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	code "github.com/egoist/mygo/ui/editor"

	"nelan/internal/ui/kit"
)

const sample = `# 本机配置
mixed-port: 7890
mode: rule
tun:
  enable: false
  stack: mixed
proxies:
  - name: 工作
    type: socks5
    server: proxy.example
    port: 1080
proxy-groups:
  - name: 开发
    type: select
    proxies: [工作, DIRECT]
rules:
  - DOMAIN-SUFFIX,example.org,DIRECT
  - MATCH,开发
`

func assertCleanUI(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if got := tt.Untracked(); len(got) > 0 {
		t.Errorf("unexpected untracked reads: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Errorf("unexpected static effects: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Errorf("unexpected owned writes: %v", got)
	}
}

func TestCursorRemainsVisibleWhenRestoringSidebar(t *testing.T) {
	h := mountEditor(t)
	m := h.model
	h.large.Set(true)
	h.Frame()
	m.Locate(16)
	h.Frame()
	before := m.state.Selection()
	h.large.Set(false)
	h.Frame()
	h.Frame()
	r, ok := m.state.Rect(m.state.Cursor())
	if !ok || r.Y < 0 || r.Y+r.H > m.view.Bounds().H || before != m.state.Selection() {
		t.Fatalf("restored cursor outside document: rect=%+v viewport=%+v", r, m.view.Bounds())
	}
}

func TestCompactEditorKeepsTwoLinesAtMinimumHeight(t *testing.T) {
	h := mountEditor(t)
	h.height.Set(84)
	h.width.Set(188)
	h.Advance(250 * time.Millisecond)
	if height := h.model.view.Bounds().H; height < 38 {
		t.Fatalf("too little room for source lines: %v", height)
	}
	h.model.Locate(14)
	h.Advance(250 * time.Millisecond)
	selection := h.model.state.Selection()
	h.height.Set(192)
	h.Advance(250 * time.Millisecond)
	if h.model.state.Selection() != selection {
		t.Fatal("lost selection on resize")
	}
}

func TestEditorChangeMarkers(t *testing.T) {
	h := mountEditor(t)
	m := h.model
	edited := strings.Replace(sample, "mixed-port: 7890", "mixed-port: 7891", 1)
	edited = strings.Replace(edited, "  stack: mixed\n", "", 1)
	edited = strings.Replace(edited, "proxy-groups:", "allow-lan: false\nproxy-groups:", 1)
	h.large.Set(true)
	m.SetText(edited)
	h.Frame()
	h.Frame()
	h.capture(t, "changes")
	if len(m.state.Blocks()) != 1 || len(m.state.LineBackgrounds) != 2 {
		t.Fatal("expected one deletion marker and two highlighted spans")
	}
	m.Export()
	if h.exported != edited {
		t.Fatal("decorations changed exported YAML")
	}
	m.Undo()
	h.Frame()
	if len(m.state.Blocks()) != 0 || len(m.state.LineBackgrounds) != 0 {
		t.Fatal("decorations remained after undo")
	}
}

type harness struct {
	*ui.Tester
	model              *Model
	current, version   *ui.Signal[string]
	large, visible     *ui.Signal[bool]
	width, height      *ui.Signal[float32]
	c                  *ui.Context
	reverse, discarded int
	preview, exported  string
}

func mountEditor(t *testing.T) *harness {
	t.Helper()
	h := &harness{
		current: ui.NewSignal(sample), version: ui.NewSignal("v1.19.36"),
		large: ui.NewSignal(false), visible: ui.NewSignal(true),
		width: ui.NewSignal(float32(235)), height: ui.NewSignal(float32(232)),
	}
	h.Tester = ui.NewTester(func() {
		h.c = ui.Current()
		h.c.SetTheme(kit.LightTheme())
		h.model = New(Options{
			Current: h.current.Get, CoreVersion: h.version.Get,
			Expand: h.large.Set,
			Related: func(line int) int {
				if line == 17 || line == 5 {
					return 3
				}
				return 0
			},
			Reverse:   func(line int) { h.reverse = line },
			OnDiscard: func() { h.discarded++ },
			Preview:   func(raw string) { h.preview = raw },
			Export:    func(raw string) { h.exported = raw },
		})
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12), s.Background(kit.Tokens.WindowBg)).Children(func() {
			ui.Show(h.visible, func() {
				ui.Show(h.large, h.model.Expanded, func() {
					ui.Column().Style(s.Width(h.width), s.Height(h.height)).Children(h.model.Compact)
				})
			})
		})
	}, 780, 520)
	h.Frame()
	t.Cleanup(func() { defer h.Close(); assertCleanUI(t, h.Tester) })
	return h
}

func (h *harness) click(t *testing.T, title string) {
	t.Helper()
	if err := h.Click(title); err != nil {
		t.Fatal(err)
	}
	h.Frame()
}

func (h *harness) capture(t *testing.T, name string) {
	t.Helper()
	dir := os.Getenv("NELAN_SCREENSHOT_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, "editor-"+name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, h.Image()); err != nil {
		t.Fatal(err)
	}
}

func TestSharedNativeEditor(t *testing.T) {
	h := mountEditor(t)
	m := h.model
	st := m.state
	if st.Buffer.Language().Name != "YAML" || st.NoInputMethod || st.NoFolding || st.ReadOnly || st.LineNumbers != code.LineNumbersOn || st.DiffBase == nil {
		t.Fatal("native YAML editing features missing")
	}
	if r := m.view.Bounds(); r.W < 215 || r.H < 130 {
		t.Fatalf("compact document has no room: %+v", r)
	}
	m.Locate(17)
	h.Frame()
	h.Frame()
	h.capture(t, "compact")
	if !h.HasText("域名后缀") || !h.HasText("查看 3 条关联连接") {
		t.Fatalf("wrong compact explanation: %v", h.Texts())
	}
	h.click(t, "查看 3 条关联连接")
	if h.reverse != 17 {
		t.Fatalf("reversed line %d", h.reverse)
	}
	if err := h.Focus(st.Label); err != nil {
		t.Fatal(err)
	}
	start := strings.Index(sample, "工作")
	st.Select(start, start+len("工作"))
	h.Frame()
	h.Compose("zhong", 5)
	if !st.Composing() {
		t.Fatal("IME did not begin composing")
	}
	m.Preview()
	m.Export()
	if h.preview != "" || h.exported != "" {
		t.Fatal("unfinished IME text was forwarded")
	}
	h.Type("中文")
	if st.Composing() || !strings.Contains(m.Text(), "name: 中文") || !m.Dirty() || h.current.Peek() != sample {
		t.Fatal("draft and applied configuration are not isolated")
	}
	st.Select(start+len("中文"), start)
	h.Frame()
	want := st.Selection()
	h.click(t, "放大编辑器")
	if !h.large.Peek() || st.Selection() != want || st.SelectedText() != "中文" {
		t.Fatalf("lost selection on expansion: %+v", st.Selection())
	}
	if r := m.view.Bounds(); r.W < 720 || r.H < 300 {
		t.Fatalf("expanded document did not grow: %+v", r)
	}
	h.capture(t, "expanded")
	h.click(t, "撤销")
	if m.Dirty() || m.Text() != sample {
		t.Fatal("undo did not return to the shared baseline")
	}
	h.click(t, "重做")
	if !strings.Contains(m.Text(), "name: 中文") {
		t.Fatal("redo lost the IME commit")
	}
	h.click(t, "返回工作区")
	h.click(t, "预览")
	if h.preview != m.Text() || !m.Dirty() {
		t.Fatal("preview applied or lost edits")
	}
	h.visible.Set(false)
	h.Frame()
	h.visible.Set(true)
	h.Frame()
	m.Undo()
	h.Frame()
	if m.Dirty() || m.Text() != sample {
		t.Fatal("unmounting lost undo history")
	}
}

func TestFoldsSearchAndNavigation(t *testing.T) {
	h := mountEditor(t)
	m := h.model
	h.click(t, "跳转到配置区段")
	h.click(t, "rules")
	if m.state.CursorPos().Line != 15 {
		t.Fatal("section jump failed")
	}
	h.click(t, "放大编辑器")
	h.click(t, "折叠或展开全部区段")
	if len(m.state.Folded()) == 0 {
		t.Fatal("fold-all did not fold YAML")
	}
	m.Locate(5)
	h.Frame()
	if _, ok := m.state.Rect(m.state.Cursor()); !ok || m.state.CursorPos().Line != 4 || !h.HasText("启用 TUN") {
		t.Fatal("jump to folded line not revealed")
	}
	h.click(t, "返回工作区")
	if err := h.Focus(m.state.Label); err != nil {
		t.Fatal(err)
	}
	h.Key(ui.Cmd, ui.KeyF)
	h.Frame()
	h.Frame()
	h.Type("开发")
	h.Frame()
	if count, _ := m.state.FindMatches(); !h.large.Peek() || count != 2 || m.state.SelectedText() != "开发" {
		t.Fatalf("find did not focus or select matches: expanded=%v count=%d", h.large.Peek(), count)
	}
	h.capture(t, "search")
	if !h.HasText("策略组名称") {
		t.Fatalf("the find selection didn't update its annotation: %v", h.Texts())
	}
	h.Key(0, ui.KeyEscape)
	h.Frame()
	if n, _ := m.state.FindMatches(); n != 0 {
		t.Fatal("Escape did not close find")
	}
}

func TestAnnotationAndHover(t *testing.T) {
	h := mountEditor(t)
	m := h.model
	m.Locate(5)
	h.Frame()
	r, ok := m.state.Rect(m.state.Cursor())
	if !ok {
		t.Fatal("caret not visible")
	}
	b := m.view.Bounds()
	h.MoveTo(ui.Point{X: b.X + r.X + 3, Y: b.Y + r.Y + r.H/2})
	h.Advance(time.Second)
	h.Frame()
	h.capture(t, "hover")
	if !h.HasText("tun.enable") || !h.HasText("路由到它") {
		t.Fatalf("missing field hover: %v", h.Texts())
	}
	h.click(t, "放大编辑器")
	h.click(t, "查看说明 · 启用 TUN")
	h.capture(t, "help")
	if !h.HasText("默认值") || !h.HasText("版本源码") || !h.HasText("官方文档") {
		t.Fatalf("missing documentation: %v", h.Texts())
	}
	h.version.Set("")
	h.Frame()
	if h.HasText("版本源码") || !h.HasText("默认值未知") {
		t.Fatal("explanation ignored version change")
	}
	h.Key(0, ui.KeyEscape)
	h.Frame()
	h.c.Post(func() { h.c.SetTheme(kit.DarkTheme()) })
	h.Frame()
	h.capture(t, "dark")
}

func TestFindReplaceAndGoTo(t *testing.T) {
	h := mountEditor(t)
	m := h.model
	h.click(t, "跳转到配置区段")
	h.click(t, "转到行…")
	h.Type("5:3")
	h.Key(0, ui.KeyEnter)
	h.Frame()
	if pos := m.state.CursorPos(); pos.Line != 4 || pos.Col != 2 {
		t.Fatalf("go to line returned %+v", pos)
	}
	h.click(t, "放大编辑器")
	if !m.Focused() {
		t.Fatal("expanded editor must accept typing immediately")
	}
	h.click(t, "查找配置")
	h.Type("开发")
	h.Frame()
	h.click(t, "下一个匹配")
	if !h.HasText("2 / 2") || !h.HasText("兜底规则") {
		t.Fatalf("next match failed: %v", h.Texts())
	}
	h.click(t, "上一个匹配")
	h.click(t, "显示或隐藏替换")
	h.click(t, "替换文本")
	h.Type("研发")
	h.capture(t, "replace")
	h.click(t, "全部替换")
	if m.Text() != strings.ReplaceAll(sample, "开发", "研发") || h.current.Peek() != sample {
		t.Fatal("replace all did not edit just the draft")
	}
	h.click(t, "关闭查找")
	h.click(t, "撤销")
	if m.Text() != sample || m.Dirty() {
		t.Fatal("bulk replace was not a single undo step")
	}
}
