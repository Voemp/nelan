package connections

import (
	"fmt"
	"slices"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"nelan/internal/traffic"
	"nelan/internal/ui/kit"
)

func assertCleanUI(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if a, b, c := tt.Untracked(), tt.StaticEffects(), tt.OwnedWrites(); len(a)+len(b)+len(c) > 0 {
		t.Fatalf("reactive graph %v %v %v", a, b, c)
	}
}
func TestSelectionSurvivesRefreshAndNavigation(t *testing.T) {
	var model *Model
	var records *ui.Signal[[]traffic.Record]
	var mounted *ui.Signal[bool]
	var activated, located string
	var exported int
	var input []traffic.Record
	for i := range 220 {
		id := fmt.Sprint(i)
		input = append(input, traffic.Record{ID: id, Host: "name" + id + ".test", Port: "80", State: traffic.Active, Network: "TCP", App: "client" + id, Rule: "Match", Chain: []string{"exit", "Dev"}, Entry: "Mixed", Device: "A"})
	}
	input[0].State = traffic.Failed
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(kit.LightTheme())
		records = ui.NewSignalFunc(input, nil)
		mounted = ui.NewSignal(true)
		model = New(Options{Records: records.Get, Selected: ui.NewSignal(""), Topology: func(r traffic.Record) { activated = r.ID; mounted.Set(false) }, Export: func(rows []traffic.Record) { exported = len(rows) }, Locate: func(r traffic.Record, path string) { located = r.ID + path }})
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { ui.Show(mounted.Get, model.Page) })
	}, 1080, 700)
	click := func(name string) {
		t.Helper()
		if err := tt.Click(name); err != nil {
			t.Fatalf("%s %v %v", name, err, tt.Texts())
		}
		tt.Advance(210 * time.Millisecond)
	}
	assertCleanUI(t, tt)
	click("name1.test")
	if model.Selected.Peek() != "1" {
		t.Fatal(model.Selected.Peek())
	}
	click("定位命中规则")
	if located != "1rule" {
		t.Fatal(located)
	}
	click("元数据")
	updated := slices.Clone(input)
	updated[1].Down = 2340
	records.Set(updated)
	tt.Advance(32 * time.Millisecond)
	if _, ok := tt.Find("2.29 KB / 0 B"); !ok {
		t.Fatalf("stale details: %v", tt.Texts())
	}
	click("查看拓扑")
	if activated != "1" {
		t.Fatal("topology")
	}
	mounted.Set(true)
	tt.Advance(time.Second)
	if _, ok := tt.Find("接收 / 发送"); !ok {
		t.Fatal("detail was reset")
	}
	click("失败")
	click("导出筛选结果")
	if exported != 1 {
		t.Fatal(exported)
	}
	click("name0.test")
	tt.Key(0, ui.KeyEnter)
	if activated != "0" {
		t.Fatal("keyboard", activated)
	}
	mounted.Set(true)
	model.Show(traffic.Filter{Route: "Dev", Network: "TCP"}, "0")
	tt.Advance(time.Second)
	click("时序")
	click("重置")
	click("搜索连接")
	tt.Type("client72")
	tt.Advance(32 * time.Millisecond)
	click("导出筛选结果")
	if exported != 1 {
		t.Fatal("search", exported)
	}
	model.Related("规则第 9 行", "", func(r traffic.Record) bool { return r.ID == "1" || r.ID == "3" })
	tt.Advance(time.Second)
	click("导出筛选结果")
	if exported != 2 {
		t.Fatal("cross-reference export", exported)
	}
	click("重置")
	click("导出筛选结果")
	if exported != len(input) {
		t.Fatal("stale reference", exported)
	}
	assertCleanUI(t, tt)
}

func TestEmptyToLiveAndHistory(t *testing.T) {
	var records *ui.Signal[[]traffic.Record]
	tt := ui.NewTester(func() {
		records = ui.NewSignalFunc([]traffic.Record{}, nil)
		m := New(Options{Records: records.Get, Selected: ui.NewSignal("a")})
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(m.Page)
	}, 1360, 860)
	if _, ok := tt.Find("没有匹配的连接"); !ok {
		t.Fatal(tt.Texts())
	}
	live := traffic.Record{ID: "a", CoreID: "01", Entry: "Mixed", Host: "example.test", State: traffic.Active, App: "sample"}
	records.Set([]traffic.Record{live})
	tt.Advance(100 * time.Millisecond)
	if _, ok := tt.Find("断开连接"); !ok {
		t.Fatal(tt.Texts())
	}
	live.State = traffic.Ended
	records.Set([]traffic.Record{live})
	tt.Advance(100 * time.Millisecond)
	if _, ok := tt.Find("断开连接"); ok {
		t.Fatal("historical connection may be closed")
	}
	records.Set(nil)
	tt.Advance(time.Second)
	assertCleanUI(t, tt)
}
