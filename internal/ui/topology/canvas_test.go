package topology

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/ui/kit"
)

func TestCanvasLivePickerAndScopeChanges(t *testing.T) {
	h := newCanvas(t, 860, 360)
	tt := h.tt
	paths := fixturePaths()
	for i := range 300 {
		p := paths[0]
		p.ID = fmt.Sprintf("record-%d", i)
		p.Host = fmt.Sprintf("host-%d.example.org", i)
		paths = append(paths, p)
	}
	h.paths.Set(paths)
	tt.Frame()
	info, ok := tt.AccessNamed("git.example.org")
	if !ok || !strings.Contains(info.Description, "含其他目标") {
		t.Fatalf("multi-host group labelled as one target: %+v", info)
	}
	click(t, tt, "选择实时连接")
	tt.Advance(250 * time.Millisecond)
	screenshot(t, tt, "picker")
	if _, found := tt.Find("追踪 old.example.org"); found {
		t.Fatal("history leaked into live picker")
	}
	if _, found := tt.Find("追踪 host-280.example.org"); found {
		t.Fatal("picker eagerly mounted hundreds of rows")
	}
	click(t, tt, "搜索实时连接")
	tt.Type("host-280")
	tt.Advance(100 * time.Millisecond)
	screenshot(t, tt, "picker-filtered")
	click(t, tt, "追踪 host-280.example.org")
	tt.Advance(250 * time.Millisecond)
	if !slices.Equal(h.events, []string{"select record-280"}) || h.options.Selected.Peek() != "record-280" {
		t.Fatalf("not selected: %+v", h.events)
	}
	inputBounds(t, tt, "host-280.example.org")
	click(t, tt, "选择实时连接")
	tt.Advance(250 * time.Millisecond)
	click(t, tt, "搜索实时连接")
	tt.Type("not-a-match")
	if !tt.HasText("没有匹配的连接") {
		t.Fatal(tt.Texts())
	}
	h.options.Selected.Set("past")
	tt.Advance(250 * time.Millisecond)
	if _, ok := tt.Find("选择实时连接"); ok || tt.HasText("没有匹配的连接") {
		t.Fatal("live selector remained mounted while viewing history")
	}
	h.options.Selected.Set("one")
	tt.Advance(250 * time.Millisecond)
	click(t, tt, "选择实时连接")
	tt.Advance(250 * time.Millisecond)
	click(t, tt, "搜索实时连接")
	tt.Type("EDITOR")
	tt.Key(0, ui.KeyEnter)
	tt.Advance(250 * time.Millisecond)
	if h.options.Selected.Peek() != "two" {
		t.Fatalf("keyboard submission failed: %+v / %v", h.events, tt.Texts())
	}
}

func TestCanvasEmptyMountExpandedEscapeAndBindings(t *testing.T) {
	visible := ui.NewSignal(true)
	view := ui.NewSignal("")
	expanded := 0
	paths := ui.NewSignalFunc([]Path{}, slices.Equal[[]Path])
	tt := ui.NewTester(func() {
		ui.Show(visible, func() {
			Canvas(Options{Paths: paths.Get, View: view, Expanded: true, OnExpand: func() { expanded++ }})
		})
	}, 600, 220)
	defer assertCleanReactiveGraph(t, tt)
	if !tt.HasText("暂无连接记录") || view.Peek() != ViewSimple {
		t.Fatalf("no empty state: %v view %q", tt.Texts(), view.Peek())
	}
	paths.Set(fixturePaths())
	tt.Advance(160 * time.Millisecond)
	click(t, tt, "浏览器")
	tt.Key(0, ui.KeyEscape)
	if expanded != 1 {
		t.Fatalf("escape did not leave expanded view: %d", expanded)
	}
	click(t, tt, "收起画布")
	if expanded != 2 {
		t.Fatalf("collapse callback: %d", expanded)
	}
	visible.Set(false)
	tt.Advance(200 * time.Millisecond)
	if _, ok := tt.Find(stageLabel); ok {
		t.Fatal("canvas did not unmount")
	}
	view.Set(ViewReturn)
	visible.Set(true)
	tt.Advance(200 * time.Millisecond)
	inputBounds(t, tt, "远端区间")
}

func fixturePaths() []Path {
	return []Path{
		{ID: "one", App: "浏览器", SourceIcon: kit.IconGlobe, Device: "本机", Engine: "Mihomo", Entry: "TUN", Host: "git.example.org", Port: "443", Network: "TCP",
			Rule: "规则 7", Condition: "example.org", Group: "开发", Node: "东京 01", Protocol: "Trojan", Server: "edge.example.org", ServerPort: "8443",
			DNS: "fake-ip", Resolver: "系统解析器", Alternative: "东京 02", Time: "14:29:35", Version: "v42", FirstByte: "86 ms", Received: "632 KB"},
		{ID: "two", App: "编辑器", SourceIcon: kit.IconCode, Device: "本机", Engine: "Mihomo", Entry: "SOCKS5", Host: "editor.example.org", Port: "443", Network: "TCP",
			Rule: "规则 9", Group: "研发", Node: "网关 1", Protocol: "SOCKS5", Server: "proxy.example.org", ServerPort: "1080", Version: "v42"},
		{ID: "three", App: "浏览器", Device: "本机", Engine: "Mihomo", Entry: "TUN", Host: "news.example.org", Port: "80", Network: "TCP",
			Rule: "规则 12", Node: "DIRECT", Version: "v42"},
		{ID: "four", App: "随身电脑", SourceIcon: kit.IconTerminal, Device: "组网", Entry: "远程入口", Engine: "Mihomo", Host: "mail.example.org", Port: "443", Network: "TCP",
			Rule: "规则 4", Group: "工作", Node: "新加坡 01", Protocol: "Trojan", Version: "v42"},
		{ID: "past", App: "旧客户端", Device: "终端", Engine: "Mihomo", Entry: "HTTP", Host: "old.example.org", Port: "443", Network: "TCP",
			Rule: "规则 2", Condition: "old.example.org", Node: "DIRECT", Version: "v21", Historical: true, Time: "11:13:21", Failure: "建连超时", FailedAt: "node"},
	}
}

type harness struct {
	tt      *ui.Tester
	options Options
	paths   *ui.Signal[[]Path]
	context *ui.Context
	events  []string
}

func newCanvas(t *testing.T, width, height float32) *harness {
	t.Helper()
	h := &harness{paths: ui.NewSignalFunc(fixturePaths(), slices.Equal[[]Path])}
	h.options = Options{
		Paths: h.paths.Get, Selected: ui.NewSignal("one"), View: ui.NewSignal(ViewSimple),
		OnSelect:   func(id string) { h.events = append(h.events, "select "+id) },
		OnLocate:   func(id, field string) { h.events = append(h.events, "locate "+id+" "+field) },
		OnDetails:  func(id string) { h.events = append(h.events, "details "+id) },
		OnDiagnose: func(id string) { h.events = append(h.events, "diagnose "+id) },
		OnExpand:   func() { h.events = append(h.events, "expand") },
	}
	h.tt = ui.NewTester(func() {
		h.context = ui.Current()
		h.context.SetTheme(kit.LightTheme())
		ui.Column().Style(style.Grow(1), style.Background(kit.Tokens.CardBg)).Children(func() { Canvas(h.options) })
	}, width, height)
	h.tt.Advance(200 * time.Millisecond)
	t.Cleanup(func() { assertCleanReactiveGraph(t, h.tt) })
	return h
}

func TestCanvasViewsAndEvidence(t *testing.T) {
	h := newCanvas(t, 1032, 414)
	tt := h.tt
	screenshot(t, tt, "simple")
	for _, label := range []string{"浏览器", "Mihomo", "东京 01", "git.example.org", "网关 1", "编辑器"} {
		inputBounds(t, tt, label)
	}
	click(t, tt, "编辑器")
	if h.options.Selected.Peek() != "two" || !slices.Equal(h.events, []string{"select two"}) {
		t.Fatalf("failed to select live branch: %v, %v", h.options.Selected.Peek(), h.events)
	}
	click(t, tt, "协议")
	tt.Advance(250 * time.Millisecond)
	screenshot(t, tt, "socks")
	click(t, tt, "节点地址")
	click(t, tt, "服务端口")
	click(t, tt, "请求目标")
	click(t, tt, "定位规则 9")
	click(t, tt, "连接详情")
	click(t, tt, "展开画布")
	want := []string{"select two", "locate two server", "locate two port", "locate two target", "locate two rule", "details two", "expand"}
	if !slices.Equal(h.events, want) || h.options.View.Peek() != ViewProtocol {
		t.Fatalf("wrong navigation: %v view %s", h.events, h.options.View.Peek())
	}
	h.options.Selected.Set("one")
	tt.Advance(250 * time.Millisecond)
	screenshot(t, tt, "trojan")
	inputBounds(t, tt, "TLS 通道")
	inputBounds(t, tt, "节点认证")
	click(t, tt, "详图")
	tt.Advance(250 * time.Millisecond)
	screenshot(t, tt, "detail")
	click(t, tt, "匹配条件")
	click(t, tt, "DNS")
	click(t, tt, "东京 02")
	click(t, tt, "TLS 通道")
	if !slices.Equal(h.events[len(want):], []string{"locate one rule", "locate one dns", "locate one alternative", "locate one type"}) || h.options.View.Peek() != ViewProtocol {
		t.Fatalf("wrong field links: %v", h.events)
	}
	click(t, tt, "回程")
	tt.Advance(250 * time.Millisecond)
	screenshot(t, tt, "return")
	for label, want := range map[string]string{"远端区间": "不可见", "Mihomo": "632 KB", "首字节": "86 ms", "转交记录": "无记录", "浏览器": "无记录"} {
		info, ok := tt.AccessNamed(label)
		if !ok || !strings.Contains(info.Description, want) {
			t.Errorf("missing %q in %+v", want, info)
		}
	}
	if !tt.HasText("最后确认 · 分流端接收") || h.options.Selected.Peek() != "one" {
		t.Fatalf("selection lost or return not isolated: %v", tt.Texts())
	}
}

func TestCanvasHistoryAndDarkSmallView(t *testing.T) {
	h := newCanvas(t, 600, 220)
	tt := h.tt
	screenshot(t, tt, "compact")
	h.context.Post(func() { h.context.SetTheme(kit.DarkTheme()) })
	tt.SetDark(true)
	for _, label := range []string{"详图", "协议", "回程"} {
		click(t, tt, label)
		tt.Advance(250 * time.Millisecond)
		screenshot(t, tt, "compact-"+h.options.View.Peek())
	}
	click(t, tt, "放大")
	if !tt.HasText("120%") {
		t.Fatal("test needs a zoomed live viewport")
	}
	h.options.Selected.Set("past")
	tt.Frame()
	if !tt.HasText("100%") {
		t.Fatal("historical view inherited live zoom")
	}
	for _, label := range []string{"简图", "协议", "详图", "回程"} {
		click(t, tt, label)
		tt.Advance(250 * time.Millisecond)
		screenshot(t, tt, "history-"+h.options.View.Peek())
		for _, other := range []string{"浏览器", "东京 01", "编辑器", "新加坡 01", "git.example.org"} {
			if _, ok := tt.Find(other); ok {
				t.Errorf("%s leaked live path %q", label, other)
			}
		}
		if !tt.HasText("v21") || tt.HasText("v42") {
			t.Errorf("wrong version %v", tt.Texts())
		}
		if label == "简图" {
			click(t, tt, "直连")
			click(t, tt, "分析故障")
			click(t, tt, "定位规则 2")
		}
	}
	if !slices.Equal(h.events, []string{"diagnose past", "diagnose past", "locate past rule"}) {
		t.Fatalf("wrong historical navigation: %v", h.events)
	}
	h.paths.Set(slices.Clone(fixturePaths()[:4]))
	tt.Advance(250 * time.Millisecond)
	if !tt.HasText("所选连接已不在记录中") {
		t.Fatalf("stale record selected live data: %v", tt.Texts())
	}
	click(t, tt, "选择实时连接")
	tt.Advance(250 * time.Millisecond)
	tt.Type("git.example")
	tt.Key(0, ui.KeyEnter)
	if h.options.Selected.Peek() != "one" {
		t.Fatal("missing record could not be replaced explicitly")
	}
}

func TestCanvasDragZoomAndReset(t *testing.T) {
	h := newCanvas(t, 1032, 414)
	tt := h.tt
	stage := inputBounds(t, tt, stageLabel)
	blank := ui.Point{X: stage.X + 18, Y: stage.Y + 17}
	origin := inputBounds(t, tt, "编辑器")
	hub := inputBounds(t, tt, "Mihomo")
	near := func(got, want ui.Point) {
		t.Helper()
		if abs(got.X-want.X) > 1.1 || abs(got.Y-want.Y) > 1.1 {
			t.Fatalf("position %+v, expected %+v", got, want)
		}
	}
	pos := func(label string) ui.Point { return inputBounds(t, tt, label).Center() }
	moved := origin.Center()
	moved.X += 45
	moved.Y += 14
	tt.Drag(origin.Center(), moved)
	tt.Advance(200 * time.Millisecond)
	near(pos("编辑器"), moved)
	near(pos("Mihomo"), hub.Center())
	if len(h.events) > 0 || h.options.Selected.Peek() != "one" {
		t.Fatalf("drag activated a branch: %+v", h.events)
	}
	screenshot(t, tt, "drag")
	tt.Drag(blank, ui.Point{X: blank.X + 25, Y: blank.Y + 30})
	near(pos("Mihomo"), ui.Point{X: hub.Center().X + 25, Y: hub.Center().Y + 30})
	moved.X += 25
	moved.Y += 30
	near(pos("编辑器"), moved)
	tt.Scroll(moved, 0, -58)
	near(pos("编辑器"), moved)
	if inputBounds(t, tt, "编辑器").W < origin.W*1.12 {
		t.Fatal("wheel over a node did not zoom")
	}
	screenshot(t, tt, "zoom")
	click(t, tt, "适应画布")
	if !tt.HasText("100%") {
		t.Fatalf("fit failed: %v", tt.Texts())
	}
	near(pos("编辑器"), ui.Point{X: origin.Center().X + 45, Y: origin.Center().Y + 14})
	click(t, tt, "放大")
	info, ok := tt.AccessNamed("重置视图")
	if !ok || info.Value != "120%" || !tt.HasText("120%") {
		t.Fatalf("zoom in failed: %v", tt.Texts())
	}
	click(t, tt, "缩小")
	if !tt.HasText("100%") {
		t.Fatalf("zoom out failed: %v", tt.Texts())
	}
	tt.ClickAt(blank)
	tt.ClickCount(blank, 2)
	tt.Advance(250 * time.Millisecond)
	near(pos("编辑器"), origin.Center())
	near(pos("Mihomo"), hub.Center())
	tt.Key(0, ui.KeyRight)
	near(pos("Mihomo"), ui.Point{X: hub.Center().X + 24, Y: hub.Center().Y})
	tt.Key(0, ui.KeyHome)
	near(pos("Mihomo"), hub.Center())
	tt.Press(origin.Center(), 0)
	tt.MoveTo(moved)
	tt.CancelPress()
	tt.Advance(250 * time.Millisecond)
	near(pos("编辑器"), origin.Center())
	click(t, tt, "编辑器")
	if !slices.Equal(h.events, []string{"select two"}) {
		t.Fatalf("click after cancel: %+v", h.events)
	}
}

func TestCanvasFitDraggedOffscreenAndReflow(t *testing.T) {
	h := newCanvas(t, 720, 315)
	tt := h.tt
	node := inputBounds(t, tt, "浏览器")
	tt.Drag(node.Center(), ui.Point{X: -110, Y: node.Center().Y})
	tt.Advance(250 * time.Millisecond)
	click(t, tt, "适应画布")
	after := inputBounds(t, tt, "浏览器")
	if after.W >= node.W || after.X < 0 || after.Y < 0 {
		t.Fatalf("fit left node outside: %+v", after)
	}
	screenshot(t, tt, "fit")
	click(t, tt, "重置视图")
	tt.Advance(250 * time.Millisecond)
	if abs(inputBounds(t, tt, "浏览器").X-node.X) > 1 {
		t.Fatal("reset did not restore original layout")
	}
	tt.Resize(1200, 650)
	tt.Advance(250 * time.Millisecond)
	for _, label := range []string{"详图", "协议", "简图", "回程"} {
		click(t, tt, label)
		tt.Advance(250 * time.Millisecond)
		screenshot(t, tt, "wide-"+h.options.View.Peek())
	}
}
