package reviewview

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"nelan/internal/profile"
)

func TestOrderAndReferences(t *testing.T) {
	const group1 = "  - {name: 开发, type: select, proxies: [REJECT, 节点]}\n"
	const group2 = "  - {name: 兜底, type: select, proxies: [DIRECT]}\n"
	const first = "  - {name: 节点, type: http, dialer-proxy: 中转}\n"
	const second = "  - {name: 中转, type: http}\n"
	const old = "proxies:\n" + first + second + "proxy-groups:\n" + group1 + group2 + "rules:\n" + broadRule + docsRule + fallbackRule
	next := "proxies:\n" + second + first + "proxy-groups:\n" + group2 + strings.Replace(group1, "REJECT, 节点", "节点, REJECT", 1) + "rules:\n" + docsRule + broadRule + fallbackRule
	r := review(t, old, next)
	o := compareOrder(context.Background(), r)
	var text strings.Builder
	for _, i := range o.items {
		fmt.Fprintln(&text, i.title, i.detail)
	}
	for _, s := range []string{"规则  ·  第 2 条 → 第 1 条", "策略组  ·  第 2 个 → 第 1 个", "节点  ·  第 1 个 → 第 2 个", "原第 1 组 → 第 2 组成员  ·  第 2 项 → 第 1 项", "引用第 2 个节点（第 3 行）", "经第 1 个节点（第 2 行）", "命中时交给第 2 个策略组（第 6 行）"} {
		if !strings.Contains(text.String(), s) {
			t.Errorf("missing %q in %s", s, text.String())
		}
	}
	line := 0
	tt := tester(t, 1120, 730, false, func() {
		Page(Options{Review: r, Apply: func() {}, Cancel: func() {}, Partial: func([]int) {}, Locate: func(n int) { line = n }})
	})
	shown(t, tt, "顺序与引用")
	click(t, tt, "顺序与引用")
	shown(t, tt, "第 2 条 → 第 1 条")
	inside(t, tt, 1120, 730, "配置顺序与引用关系", "配置差异与上下文", "确认应用全部")
	screenshot(t, tt, "order")
	focus(t, tt, "配置顺序与引用关系")
	tt.Key(0, ui.KeyHome)
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnter)
	if line != 8 {
		t.Fatal("wrong rule", line)
	}
	tt.Resize(390, 480)
	tt.Advance(300 * time.Millisecond)
	inside(t, tt, 390, 480, "差异", "影响与预检", "顺序与引用", "收藏目标")
	click(t, tt, "顺序与引用")
	inside(t, tt, 390, 480, "配置顺序与引用关系", "确认应用全部")
	screenshot(t, tt, "order-compact")
}

func TestDuplicateRulesAndExternalBase(t *testing.T) {
	const repeated = "  - DOMAIN,docs.example.org,DIRECT\n"
	r := review(t, "rules:\n"+repeated+broadRule+repeated+fallbackRule, "rules:\n"+broadRule+repeated+repeated+fallbackRule)
	o := compareOrder(context.Background(), r)
	ambiguous := false
	for _, item := range o.items {
		if item.badge == "需核对" {
			ambiguous = true
		}
		if item.badge == "位置变化" && item.line != 2 {
			t.Fatal("ambiguous movement", item)
		}
	}
	if !ambiguous {
		t.Fatal("silent duplicate match")
	}
	if got := prepare(context.Background(), r, "").titles[0]; strings.Contains(got, "第 1 条 → 第 2 条") {
		t.Fatal("inferred a movement between duplicates", got)
	}
	other, err := profile.Compare([]byte("rules:\n"+fallbackRule), r.Next.Raw)
	if err != nil {
		t.Fatal(err)
	}
	r.External, r.Diff, r.File = true, other, other
	for _, title := range prepare(context.Background(), r, "").titles {
		if strings.Contains(title, "→") {
			t.Fatal("approved snapshot annotated unrelated disk lines", title)
		}
	}
}

func TestChangesAndLargeOrderedList(t *testing.T) {
	var b strings.Builder
	b.WriteString("rules:\n")
	for i := 0; i < 12000; i++ {
		fmt.Fprintf(&b, "  - DOMAIN,test-%05d.example,DIRECT\n", i)
	}
	r := review(t, b.String(), strings.ReplaceAll(b.String(), ",DIRECT", ",REJECT"))
	line := 0
	tt := tester(t, 920, 540, false, func() {
		Page(Options{Review: r, Locate: func(n int) { line = n }, Apply: func() {}, Partial: func([]int) {}})
	})
	shown(t, tt, "选择第 1 项")
	click(t, tt, "顺序与引用")
	if n := len(tt.Texts()); n > 350 {
		t.Fatal("non-virtual review", n)
	}
	focus(t, tt, "配置顺序与引用关系")
	tt.Key(0, ui.KeyEnd)
	tt.Key(0, ui.KeyEnter)
	if line != 12001 {
		t.Fatal("missing last semantic change", line)
	}
	focus(t, tt, "配置差异与上下文")
	tt.Key(0, ui.KeyEnd)
	tt.Key(0, ui.KeyUp)
	tt.Key(0, ui.KeyUp)
	tt.Key(0, ui.KeyEnter)
	shown(t, tt, "已选 1 / 12000")
	tt.Key(0, ui.KeyHome)
	tt.Key(0, ui.KeyEnter)
	shown(t, tt, "已选 2 / 12000")
	click(t, tt, "清空")
	click(t, tt, "全选")
	shown(t, tt, "已选 12000 / 12000")
	click(t, tt, "选择第 1 项")
	shown(t, tt, "已选 11999 / 12000")
	click(t, tt, "收藏目标")
	click(t, tt, "顺序与引用")
	shown(t, tt, "新第 12000 条")
}
