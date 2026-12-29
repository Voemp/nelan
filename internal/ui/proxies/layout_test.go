package proxies

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"nelan/internal/mihomo"
	"nelan/internal/ui/kit"
)

func (w *workspace) render(name string) {
	w.t.Helper()
	img := w.Image()
	if img.Bounds().Empty() {
		w.t.Fatal("empty proxy page render")
	}
	if dir := os.Getenv("NELAN_SCREENSHOT_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0700); err != nil {
			w.t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "proxies-"+name+".png"))
		if err != nil {
			w.t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			w.t.Fatal(err)
		}
	}
}

func TestAutomaticLayoutNarrowAndWide(t *testing.T) {
	var window *ui.Context
	probes := &measured{ms: map[string]int{"A": 40, "B": 130, "Cloud 1": 120}}
	w := mount(t, document(t, fixture), snapshot(), func(o *Options) {
		window = ui.Current()
		o.Delay = probes.delay
	})
	w.confirmFacts("A", "JP", "ISP")
	w.click("自动选择Work线路")
	w.fill("自动选择测试目标", testTarget)
	w.render("conditions")
	w.Resize(460, 600)
	w.Advance(time.Second)
	reachable := func(labels ...string) {
		t.Helper()
		for _, label := range labels {
			r := w.box(label)
			if r.X < 0 || r.X+r.W > 460 || r.Y < 0 || r.Y+r.H > 600 {
				t.Fatalf("unreachable %q: %+v", label, r)
			}
		}
	}
	reachable("自动选择测试目标", "固定地区", "固定运营商", "固定节点", "核对候选")
	w.click("核对候选")
	w.render("review-narrow")
	reachable("候选与排除依据", "修改条件", "确认并自动选择")
	if w.box("候选与排除依据").H < 100 {
		t.Fatal("no room to inspect candidate scope")
	}
	w.click("确认并自动选择")
	w.awaitText("已请求 Auto → A")
	reachable("停止自动选择")
	w.report("Work", "A")
	w.awaitText("内核已确认 Auto → A")
	w.SetDark(true)
	window.Post(func() { window.SetTheme(kit.DarkTheme()) })
	w.Advance(time.Second)
	reachable("撤销切换", "关闭")
	w.render("result-narrow-dark")
	w.click("关闭")
	w.click("查看Work · A详情")
	reachable("核实节点属性", "自动选择", "选路记录", "撤销Work切换")
	w.render("details-narrow-dark")
}

func TestLargeSelectionReviewStaysVirtualAndIdle(t *testing.T) {
	live := snapshot()
	g := live["Work"]
	for i := range 2000 {
		name := fmt.Sprintf("Long runtime provider member %05d", i)
		g.All = append(g.All, name)
		live[name] = mihomo.Proxy{Type: "Trojan"}
	}
	live["Work"] = g
	probes := &measured{}
	w := mount(t, document(t, fixture), live, func(o *Options) { o.Delay = probes.delay })
	w.reviewSelection(false)
	if !w.HasText("2004 个节点符合条件") || w.HasText("Long runtime provider member 01999") || len(w.Texts()) > 300 {
		t.Fatal("review is not virtualized", len(w.Texts()))
	}
	w.click("取消")
	probes.check(t, nil)
}
