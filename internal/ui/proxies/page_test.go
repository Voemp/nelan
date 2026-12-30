package proxies

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/mihomo"
	"nelan/internal/profile"
	"nelan/internal/traffic"
	"nelan/internal/ui/kit"
)

func assertCleanUI(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if a, b, c := tt.Untracked(), tt.StaticEffects(), tt.OwnedWrites(); len(a)+len(b)+len(c) != 0 {
		t.Fatalf("untracked=%v static=%v owned=%v", a, b, c)
	}
}

type workspace struct {
	*ui.Tester
	t                      *testing.T
	model                  *Model
	doc                    *ui.Signal[*profile.Document]
	live                   *ui.Signal[map[string]mihomo.Proxy]
	records                *ui.Signal[[]traffic.Record]
	mounted, busy, running *ui.Signal[bool]
	location               profile.Location
	selected               []string
	connections            string
	imported               bool
}

func mount(t *testing.T, d *profile.Document, live map[string]mihomo.Proxy, configure func(*Options)) *workspace {
	t.Helper()
	w := &workspace{t: t}
	w.Tester = ui.NewTester(func() {
		ui.Current().SetTheme(kit.LightTheme())
		w.doc = ui.NewSignal(d)
		w.live = ui.NewSignalFunc(live, nil)
		w.records = ui.NewSignalFunc([]traffic.Record{}, nil)
		w.mounted, w.busy, w.running = ui.NewSignal(true), ui.NewSignal(false), ui.NewSignal(true)
		o := Options{
			Document: w.doc.Get, Live: w.live.Get, Records: w.records.Get, Running: w.running.Get, Busy: w.busy.Get,
			Locate:       func(loc profile.Location) { w.location = loc },
			Select:       func(r Choice) { w.selected = append(w.selected, r.Group+"/"+r.To) },
			UndoRevision: func(string, string, string) uint64 { return 1 },
			Connections:  func(n string) { w.connections = n },
			Import:       func() { w.imported = true },
		}
		if configure != nil {
			configure(&o)
		}
		w.model = New(o)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(kit.Tokens.CardBg)).Children(func() {
			ui.Show(w.mounted.Get, w.model.Page)
		})
	}, 1080, 830)
	t.Cleanup(func() {
		defer w.Close()
		assertCleanUI(t, w.Tester)
	})
	w.Advance(250 * time.Millisecond)
	return w
}

func (w *workspace) click(s string) {
	w.t.Helper()
	if err := w.Click(s); err != nil {
		w.t.Fatalf("click %q: %v\n%v", s, err, w.Texts())
	}
	w.Advance(250 * time.Millisecond)
}

func (w *workspace) box(label string) ui.Rect {
	w.t.Helper()
	r, ok := w.Find(label)
	if !ok || r.W <= 0 || r.H <= 0 {
		w.t.Fatalf("missing %q: %+v, %v", label, r, w.Texts())
	}
	return r
}

func TestManualSwitchOnlyFollowsCoreAndLocatesReference(t *testing.T) {
	d := document(t, fixture)
	w := mount(t, d, snapshot(), nil)
	if !w.Checked("Work · Auto") || w.Checked("Work · B") {
		t.Fatal(w.Texts())
	}
	w.click("Work · B")
	if !slices.Equal(w.selected, []string{"Work/B"}) || w.location != d.Groups[0].Members[0].Location {
		t.Fatalf("callback %+v %+v", w.selected, w.location)
	}
	if !w.Checked("Work · Auto") || w.Checked("Work · B") {
		t.Fatal("UI predicted success without a new snapshot")
	}
	next := maps.Clone(w.live.Peek())
	g := next["Work"]
	g.Now = "B"
	next["Work"] = g
	w.live.Set(next)
	w.Advance(time.Second)
	if !w.Checked("Work · B") || w.Checked("Work · Auto") {
		t.Fatal("stale selection", w.Texts())
	}
	w.click("定位Work · B定义")
	if w.location != d.Proxies[0].Location {
		t.Fatal(w.location)
	}
	w.click("定位Work组定义")
	if w.location != d.Groups[0].Location {
		t.Fatal(w.location)
	}
	w.click("Work · Cloud 2")
	if !slices.Equal(w.selected, []string{"Work/B", "Work/Cloud 2"}) || w.location != d.Groups[0].Location {
		t.Fatal("provider member was attributed a fictitious reference", w.selected, w.location)
	}
	w.click("Auto · A")
	if !w.HasText("按原组测速策略") || !w.HasText("当前选择链  Auto → B 经 A") || w.HasText("选择此线路") {
		t.Fatal(w.Texts())
	}
	w.click("成员引用")
	if w.location != d.Groups[1].Members[0].Location {
		t.Fatal(w.location)
	}
	w.click("成员定义")
	if w.location != d.Proxies[1].Location {
		t.Fatal(w.location)
	}
	w.click("关闭代理详情")
	w.busy.Set(true)
	w.Advance(20 * time.Millisecond)
	w.ClickAt(w.box("Work · A").Center())
	w.busy.Set(false)
	w.running.Set(false)
	w.Advance(50 * time.Millisecond)
	w.click("Work · A")
	if len(w.selected) != 2 || w.Checked("Work · B") || w.HasText("Cloud 2") || w.HasText("选择此线路") || string(d.Raw) != fixture {
		t.Fatal(w.selected, w.Texts())
	}
}

func TestSearchFoldsLayoutAndActiveLinks(t *testing.T) {
	w := mount(t, document(t, fixture), snapshot(), nil)
	if a, b, c := w.box("Work · B"), w.box("Work · Auto"), w.box("Work · A"); a.Y != b.Y || a.Y != c.Y || !(a.X < b.X && b.X < c.X) {
		t.Fatalf("three columns: %+v %+v %+v", a, b, c)
	}
	w.records.Set([]traffic.Record{
		{Chain: []string{"A", "Work"}, State: traffic.Active},
		{Chain: []string{"B", "Work"}, State: traffic.Active},
		{Chain: []string{"B", "Work"}, State: traffic.Ended},
	})
	w.Advance(time.Second)
	w.box("2 条活跃连接")
	w.click("查看Work活跃连接")
	if w.connections != "Work" {
		t.Fatal(w.connections)
	}
	w.click("展开或收起Work")
	if _, ok := w.Find("Work · B"); ok {
		t.Fatal("group not folded")
	}
	w.model.Focus()
	w.Type("clOUD")
	w.Advance(time.Second)
	w.box("Work · Cloud 1")
	if _, ok := w.Find("Work · B"); ok {
		t.Fatal(w.Texts())
	}
	w.click("查看Work · Cloud 1详情")
	if !w.HasText("本文件无节点定义") || w.HasText("成员引用") {
		t.Fatal(w.Texts())
	}
	w.click("提供方引用")
	if w.location.Path != "proxy-groups[0].use" {
		t.Fatal(w.location)
	}
	w.click("关闭代理详情")
	w.click("清空搜索")
	if _, ok := w.Find("Work · Cloud 1"); ok {
		t.Fatal("search overwrote folded state")
	}
	w.click("展开或收起Work")
	w.click("列表")
	w.click("文件顺序")
	if w.box("Work · A").Y >= w.box("Work · B").Y || w.box("Work · Cloud 1").Y >= w.box("Work · B").Y {
		t.Fatal("delay sort", w.Texts())
	}
	w.click("查看A活跃连接")
	if w.connections != "A" {
		t.Fatal(w.connections)
	}
	w.click("延迟 ↑")
	if w.box("Work · A").Y <= w.box("Work · B").Y {
		t.Fatal("file order not restored")
	}
	w.click("定位Work · B引用")
	if w.location.Path != "proxy-groups[0].proxies[0]" {
		t.Fatal(w.location)
	}
	w.click("分组")
	w.Resize(690, 640)
	w.Advance(100 * time.Millisecond)
	if w.box("Work · Auto").Y != w.box("Work · B").Y || w.box("Work · A").Y <= w.box("Work · B").Y {
		t.Fatal("expected two columns after resize")
	}
	w.Resize(460, 640)
	w.Advance(time.Second)
	if w.box("Work · Auto").Y <= w.box("Work · B").Y {
		t.Fatal("expected one column at narrow width")
	}
	w.click("定位Work当前节点")
	w.box("Work  /  Auto")
	w.click("进入策略组")
	w.box("查看Auto策略")
	w.click("关闭代理详情")
}

func TestRevealLargeProviderBeforeRemount(t *testing.T) {
	d := document(t, fixture)
	live := snapshot()
	g := live["Work"]
	for i := range 2000 {
		g.All = append(g.All, fmt.Sprintf("Provider-%04d", i))
	}
	live["Work"] = g
	w := mount(t, d, live, nil)
	if _, ok := w.Find("Work · Provider-1850"); ok || len(w.Texts()) > 300 {
		t.Fatal("list not virtualized")
	}
	w.click("展开或收起Work")
	w.click("搜索代理")
	w.Type("none-search")
	w.Advance(time.Second)
	w.box("没有匹配的代理")
	w.mounted.Set(false)
	w.Advance(time.Second)
	w.model.Reveal("Work", "Provider-1850")
	w.mounted.Set(true)
	w.Advance(time.Second)
	b := w.box("Work · Provider-1850")
	if b.Y < 70 || b.Y+b.H > 680 || len(w.selected) != 0 || w.location.Path != "" {
		t.Fatal("reveal changed selection or missed row", b)
	}
	w.click("查看Work · Provider-1850详情")
	w.click("关闭代理详情")
	update := maps.Clone(live)
	update["Work"] = snapshot()["Work"]
	w.live.Set(update)
	w.Advance(time.Second)
	w.model.Reveal("Work", "Provider-1850")
	w.Advance(time.Second)
	w.box("当前配置或内核中找不到此项")
	w.model.Reveal("", "Loose")
	w.Advance(time.Second)
	w.click("成员定义")
	if w.location != d.Proxies[2].Location || len(w.selected) != 0 {
		t.Fatal(w.location)
	}
}

func TestEmptyToPopulatedAndReadOnly(t *testing.T) {
	w := mount(t, nil, nil, func(o *Options) {
		o.Select, o.Connections, o.Locate = nil, nil, nil
	})
	w.click("导入配置")
	if !w.imported {
		t.Fatal("import not requested")
	}
	w.doc.Set(document(t, fixture))
	w.live.Set(snapshot())
	w.Advance(time.Second)
	w.click("Work · B")
	if !w.HasText("地区、运营商未知") || !w.HasText("测试目标和时间未知") || strings.Contains(strings.Join(w.Texts(), " "), "private") {
		t.Fatal(w.Texts())
	}
	w.doc.Set(nil)
	w.Advance(time.Second)
	w.box("暂无代理组或节点")
}

func TestNarrowLongNamesKeepActionsReachable(t *testing.T) {
	const name = "开发组 网络测试与工作站 0123456789 abcdefghijklmnopqrstuvwxyz"
	d := document(t, strings.ReplaceAll(fixture, "Work", name))
	live := snapshot()
	live[name] = live["Work"]
	w := mount(t, d, live, nil)
	w.Resize(460, 640)
	w.Advance(time.Second)
	heading, count := w.box(name), w.box("查看"+name+"活跃连接")
	if heading.X+heading.W >= count.X || w.box("列表").Y >= 65 {
		t.Fatalf("long name obscures actions: %+v %+v", heading, count)
	}
	w.click("查看" + name + "活跃连接")
	w.click("定位" + name + "组定义")
	w.click("定位" + name + "当前节点")
	if w.connections != name || w.location != d.Groups[0].Location || len(w.selected) != 0 {
		t.Fatalf("wrong target: %s %+v %v", w.connections, w.location, w.selected)
	}
}

func TestRouteConditionsDoNotRelaxOrSelect(t *testing.T) {
	w := mount(t, document(t, fixture), snapshot(), nil)
	w.click("筛选代理线路")
	if !w.HasText("地区、运营商未知") || !w.HasText("仅筛选当前视图") {
		t.Fatal(w.Texts())
	}
	w.click("中转条件")
	w.click("本机直连目标")
	w.box("Work · DIRECT")
	if _, ok := w.Find("Work · A"); ok {
		t.Fatal("proxy without a dialer was treated as DIRECT")
	}
	w.click("中转条件")
	w.click("节点未指定中转")
	w.box("Work · A")
	if _, ok := w.Find("Work · Cloud 2"); ok {
		t.Fatal("unknown provider relay accepted")
	}
	w.click("中转条件")
	w.click("经指定中转")
	w.box("没有匹配的代理")
	w.click("指定中转")
	w.Type("A")
	w.Advance(time.Second)
	w.box("Work · B")
	w.click("指定线路")
	w.Type("b")
	w.Advance(time.Second)
	w.box("没有匹配的代理")
	w.click("重置条件")
	w.click("筛选代理线路")
	w.click("中转条件")
	w.click("中转未知")
	w.box("Work · Cloud 1")
	w.model.Reveal("Work", "B")
	w.Advance(time.Second)
	w.box("Work  /  B")
	if len(w.selected) != 0 || string(w.doc.Peek().Raw) != fixture {
		t.Fatal("conditions altered runtime or file")
	}
}

func TestReportOnlyObservedSelectionWithinRevision(t *testing.T) {
	w := mount(t, document(t, fixture), snapshot(), nil)
	w.click("Work · A")
	w.click("查看Work策略")
	if w.HasText("观察到切换") {
		t.Fatal("selection action was reported as a result")
	}
	w.mounted.Set(false)
	w.Advance(time.Second)
	live := maps.Clone(w.live.Peek())
	g := live["Auto"]
	g.Now = "A"
	live["Auto"] = g
	w.live.Set(live)
	w.Advance(time.Second)
	w.mounted.Set(true)
	w.model.Reveal("Auto", "")
	w.Advance(time.Second)
	if !w.HasText("B → A · 原因未报告") || !w.HasText("当时候选  A、B") {
		t.Fatal(w.Texts())
	}
	w.doc.Set(document(t, fixture+"\n# new\n"))
	w.live.Set(snapshot())
	w.Advance(time.Second)
	if w.HasText("观察到切换") {
		t.Fatal("cross-revision switch", w.Texts())
	}
	w.running.Set(false)
	w.Advance(time.Second)
	w.live.Set(live)
	w.running.Set(true)
	w.Advance(time.Second)
	if w.HasText("观察到切换") {
		t.Fatal("cross-run switch", w.Texts())
	}
}

func TestRosterReusedUntilMembersChange(t *testing.T) {
	w := mount(t, document(t, fixture), snapshot(), nil)
	order := w.model.order.Peek()
	live := snapshot()
	b := live["B"]
	b.Delay = 62
	live["B"] = b
	g := live["Work"]
	g.Now = "B"
	live["Work"] = g
	w.live.Set(live)
	w.Advance(time.Second)
	if order != w.model.order.Peek() || !w.Checked("Work · B") || !w.HasText("62 ms") {
		t.Fatal("ordinary sample rebuilt the roster or left visible values stale", w.Texts())
	}
	next := maps.Clone(live)
	g.All = slices.Clone(g.All)
	g.All[0] = "New"
	next["Work"] = g
	w.live.Set(next)
	w.Advance(time.Second)
	if order == w.model.order.Peek() {
		t.Fatal("a same-length provider refresh reused the old member names")
	}
	w.box("Work · New")
}

func TestNoBackendsAndFocusBeforeMount(t *testing.T) {
	var mounted *ui.Signal[bool]
	var m *Model
	tt := ui.NewTester(func() {
		m = New(Options{})
		mounted = ui.NewSignal(false)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Show(mounted.Get, m.Page)
		})
	}, 600, 420)
	defer tt.Close()
	m.Focus()
	mounted.Set(true)
	tt.Advance(time.Second)
	assertCleanUI(t, tt)
	if !tt.Focused("搜索代理") || !tt.HasText("暂无代理组或节点") {
		t.Fatal(tt.Texts())
	}
}

func TestRevealNestedObservedChoiceAndRefuseUnrelatedGroup(t *testing.T) {
	d := document(t, strings.Replace(fixture, "[B, Auto, A, DIRECT]", "[Auto, DIRECT]", 1))
	live := snapshot()
	g := live["Work"]
	g.All = []string{"Auto", "DIRECT"}
	live["Work"] = g
	w := mount(t, d, live, nil)
	w.click("展开或收起Auto")
	w.model.Reveal("Work", "B")
	w.Advance(time.Second)
	w.box("Auto  /  B")
	w.click("成员引用")
	if w.location != d.Groups[1].Members[1].Location || len(w.selected) != 0 {
		t.Fatal(w.location, w.selected)
	}
	w.model.Reveal("Balance", "B")
	w.Advance(time.Second)
	w.box("当前配置或内核中找不到此项")
	if w.HasText("成员引用") {
		t.Fatal("unrelated member reference offered")
	}
}

func TestRuntimeInputsLinkToDeclarationsAndSkipUnloadedCandidates(t *testing.T) {
	const raw = `proxies: [{name: Local, type: socks5}]
proxy-groups:
  - name: Route
    type: select
    proxies: [DIRECT, REJECT]
    include-all-providers: true
    include-all-proxies: true
`
	w := mount(t, document(t, raw), map[string]mihomo.Proxy{
		"Route": {Type: "Selector", All: []string{"DIRECT", "Local", "Remote"}, Now: "Local"},
		"Local": {Type: "Socks5", Alive: true},
	}, nil)
	w.click("查看Route · Remote详情")
	w.box("内核其他候选  DIRECT、Remote    组来源  全部提供方、全部节点")
	if w.HasText("成员引用") || !w.HasText("内核状态未知") {
		t.Fatal(w.Texts())
	}
	w.click("全部提供方声明")
	if w.location.Path != "proxy-groups[0].include-all-providers" {
		t.Fatal(w.location)
	}
	w.click("全部节点声明")
	if w.location.Path != "proxy-groups[0].include-all-proxies" {
		t.Fatal(w.location)
	}
	w.click("查看Route · Local详情")
	if !w.HasText("内核报告可用") || w.HasText("成员引用") {
		t.Fatal(w.Texts())
	}
	w.click("成员定义")
	if w.location.Path != "proxies[0]" {
		t.Fatal(w.location)
	}
	w.running.Set(false)
	w.Advance(time.Second)
	w.model.Reveal("Route", "")
	w.Advance(time.Second)
	if !w.HasText("文件成员 · 内核未确认  DIRECT、REJECT") {
		t.Fatal(w.Texts())
	}
}
