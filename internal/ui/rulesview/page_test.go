package rulesview

import (
	"bytes"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/policy"
	"nelan/internal/ui/kit"
)

const config = `mode: rule
proxy-groups:
  - {name: 开发, type: select, proxies: [DIRECT, REJECT]}
rules:
  - DOMAIN-SUFFIX,example.org,DIRECT # 全站
  - DOMAIN,docs.example.org,开发 # 文档
  - NETWORK,UDP,REJECT
  - MATCH,DIRECT
`

var preset = policy.Query{Host: "docs.example.org", Port: 443, Network: "TCP"}

func assertCleanReactiveGraph(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if got := tt.Untracked(); len(got) != 0 {
		t.Errorf("untracked reads %v", got)
	}
	if got := tt.StaticEffects(); len(got) != 0 {
		t.Errorf("static effects %v", got)
	}
	if got := tt.OwnedWrites(); len(got) != 0 {
		t.Errorf("writes %v", got)
	}
}

func tester(t *testing.T, o Options, w, h float32) *ui.Tester {
	t.Helper()
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(16), style.Background(kit.Tokens.CardBg)).Children(func() { Page(o) })
	}, w, h)
	t.Cleanup(func() { assertCleanReactiveGraph(t, tt); tt.Close() })
	return tt
}

func until(t *testing.T, tt *ui.Tester, desc string, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ready() {
		runtime.Gosched()
		tt.Advance(16 * time.Millisecond)
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s, UI %q", desc, tt.Texts())
		}
	}
	tt.Advance(300 * time.Millisecond)
}

func shown(t *testing.T, tt *ui.Tester, text string) {
	t.Helper()
	until(t, tt, text, func() bool { return tt.HasText(text) })
}

func click(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	tt.Advance(300 * time.Millisecond)
}

func input(t *testing.T, tt *ui.Tester, label, value string) {
	t.Helper()
	if err := tt.Focus(label); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	if value == "" {
		tt.Key(0, ui.KeyBackspace)
	} else {
		tt.Type(value)
	}
	tt.Advance(100 * time.Millisecond)
}

func screenshot(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	img := tt.Image()
	if img == nil || img.Bounds().Empty() {
		t.Fatal("empty render")
	}
	if dir := os.Getenv("NELAN_SCREENSHOT_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "rules-"+name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
	}
}

func TestHistoryAndCandidate(t *testing.T) {
	current := ui.NewSignal(config)
	var candidate []byte
	var source, connections, group string
	located, upstream := 0, false
	h := &History{Query: preset, Version: "旧版 v7", Rule: "DOMAIN-SUFFIX,example.org,DIRECT", Line: 120, Target: "DIRECT"}
	tt := tester(t, Options{
		Dir: t.TempDir(), Current: func() []byte { return []byte(current.Get()) },
		Preview: func(s string, raw []byte) { source, candidate = s, raw },
		Locate:  func(n int) { located = n }, Connections: func(rule string) { connections = rule },
		Group: func(name string) { group = name }, Upstream: func() { upstream = true },
		History: h, Expected: "开发",
	}, 1040, 674)
	shown(t, tt, "预览对调")
	if !tt.HasText("旧版 v7") || !tt.HasText("当前推演") || !tt.HasText("第 1 条最先符合，选择 DIRECT") {
		t.Fatal(tt.Texts())
	}
	screenshot(t, tt, "wide")
	click(t, tt, "上游差异")
	click(t, tt, "查看现位置")
	if !upstream || located != 5 {
		t.Fatal("incorrect history relocation", located)
	}
	click(t, tt, "定位第 2 条规则")
	if located != 6 {
		t.Fatal(located)
	}
	click(t, tt, "定位策略 开发")
	if located != 3 {
		t.Fatal(located)
	}
	click(t, tt, "查看策略")
	click(t, tt, "关联连接")
	if group != "开发" || connections != "DOMAIN,docs.example.org,开发" {
		t.Fatal(group, connections)
	}
	click(t, tt, "预览对调")
	until(t, tt, "candidate callback", func() bool { return candidate != nil })
	if !strings.Contains(source, "对调") || current.Peek() != config || !bytes.Contains(candidate, []byte("开发 # 文档\n  - DOMAIN-SUFFIX")) {
		t.Fatalf("%s %s", source, candidate)
	}
	current.Set(string(candidate))
	shown(t, tt, "第 1 条最先符合，选择 开发")
	if !tt.HasText("旧版 v7") || !tt.HasText("L120") || !tt.HasText(h.Rule) || tt.HasText("预览对调") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "查看现位置")
	if located != 6 {
		t.Fatal("historical rule must follow current position", located)
	}
	tt.Resize(768, 576)
	tt.Advance(300 * time.Millisecond)
	screenshot(t, tt, "compact")
	for _, name := range []string{"定位原文", "删除", "规则推演", "按文件顺序排列的规则"} {
		r, ok := tt.Find(name)
		if !ok || r.H <= 0 || r.W <= 0 || r.X < 0 || r.Y < 0 || r.X+r.W > 769 || r.Y+r.H > 577 {
			t.Errorf("%s outside bounds %+v", name, r)
		}
	}
}

func TestLargeListFilterAndLocate(t *testing.T) {
	var b strings.Builder
	b.WriteString("rules:\n")
	for i := 1; i <= 12000; i++ {
		fmt.Fprintf(&b, "- DOMAIN,test-%05d.example,DIRECT\n", i)
	}
	b.WriteString("- MATCH,REJECT\n")
	data := []byte(b.String())
	line := 0
	tt := tester(t, Options{Current: func() []byte { return data }, Locate: func(i int) { line = i }}, 814, 580)
	shown(t, tt, "test-00001.example")
	if n := len(tt.Texts()); n > 350 {
		t.Fatal("unbounded row count", n)
	}
	input(t, tt, "推演目标", "test-12000.example")
	click(t, tt, "规则推演")
	shown(t, tt, "第 12000 条最先符合")
	shown(t, tt, "定位第 12000 条规则")
	click(t, tt, "定位第 12000 条规则")
	if line != 12001 {
		t.Fatal(line)
	}
	input(t, tt, "搜索规则或策略", "test-04003.")
	shown(t, tt, "test-04003.example")
	click(t, tt, "定位第 4003 条规则")
	if line != 4004 {
		t.Fatal(line)
	}
	click(t, tt, "查看命中")
	shown(t, tt, "定位第 12000 条规则")
	if err := tt.Focus("按文件顺序排列的规则"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyHome)
	tt.Key(0, ui.KeyEnter)
	if line != 2 {
		t.Fatal("keyboard activation", line)
	}
}

func TestDarkNarrowPageAndDrag(t *testing.T) {
	var previews []string
	tt := ui.NewTesterWith(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(12), style.Background(kit.Tokens.CardBg)).Children(func() {
			Page(Options{Current: func() []byte { return []byte(config) }, Expected: "开发", Query: preset,
				History: &History{Query: preset, Target: "DIRECT", Rule: "DOMAIN-SUFFIX,example.org,DIRECT", Version: "旧版 v1"},
				Preview: func(_ string, data []byte) { previews = append(previews, string(data)) },
				Locate:  func(int) {}, Upstream: func() {}, Connections: func(string) {}, Group: func(string) {},
			})
		})
	}, 615, 548, ui.TesterOptions{Dark: true})
	defer tt.Close()
	defer assertCleanReactiveGraph(t, tt)
	shown(t, tt, "预览对调")
	screenshot(t, tt, "narrow-dark")
	for _, name := range []string{"按文件顺序排列的规则", "推演目标", "期望策略", "查看命中", "预览对调", "删除"} {
		r, ok := tt.Find(name)
		if !ok || r.W <= 0 || r.H <= 0 || r.X < 0 || r.Y < 0 || r.X+r.W > 616 || r.Y+r.H > 549 {
			t.Errorf("invalid bounds for %s: %+v", name, r)
		}
	}
	drag := func() {
		t.Helper()
		from, ok := tt.Find("docs.example.org")
		to, ok2 := tt.Find("example.org")
		if !ok || !ok2 {
			t.Fatal(tt.Texts())
		}
		tt.Drag(from.Center(), ui.Point{X: to.Center().X, Y: to.Y + 1})
		tt.Advance(200 * time.Millisecond)
	}
	drag()
	until(t, tt, "drag preview", func() bool { return len(previews) > 0 })
	if len(previews) != 1 || !strings.Contains(previews[0], "开发 # 文档\n  - DOMAIN-SUFFIX") {
		t.Fatal(previews)
	}
	input(t, tt, "搜索规则或策略", "example.org")
	drag()
	shown(t, tt, "筛选中不能拖动排序")
	if len(previews) != 1 {
		t.Fatal("filtered index was interpreted as a file index")
	}
}
