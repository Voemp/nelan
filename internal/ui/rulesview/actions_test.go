package rulesview

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/policy"
)

func TestEditActionsOnlySendCandidates(t *testing.T) {
	dir := t.TempDir()
	var candidates []*policy.Policy
	var titles []string
	tt := tester(t, Options{
		Current: func() []byte { return []byte(config) }, Dir: dir, Query: preset,
		Preview: func(title string, b []byte) {
			p, err := policy.Parse(b)
			if err != nil {
				t.Error(err)
			}
			candidates = append(candidates, p)
			titles = append(titles, title)
		},
	}, 840, 626)
	shown(t, tt, "更换策略")
	confirm := func(step int) *policy.Policy {
		t.Helper()
		click(t, tt, "预览修改")
		until(t, tt, "preview", func() bool { return len(candidates) >= step })
		if len(candidates) != step {
			t.Fatalf("duplicate preview %q", titles)
		}
		return candidates[step-1]
	}
	click(t, tt, "新增规则")
	shown(t, tt, "调整后的位置")
	screenshot(t, tt, "insert")
	input(t, tt, "编辑规则内容", "DOMAIN,a.example,开发")
	if p := confirm(1); len(p.Rules) != 5 || p.Rules[3].Raw != "DOMAIN,a.example,开发" || !strings.Contains(titles[0], "第 4 条") {
		t.Fatal(p.Rules, titles)
	}
	click(t, tt, "移动")
	click(t, tt, "末尾")
	if p := confirm(2); len(p.Rules) != 4 || p.Rules[3].Type != "DOMAIN-SUFFIX" || !strings.Contains(titles[1], "第 1 条移至第 4 条") {
		t.Fatal(p.Rules, titles)
	}
	click(t, tt, "更换策略")
	click(t, tt, "新的策略")
	click(t, tt, "REJECT")
	if p := confirm(3); p.Rules[0].Target != "REJECT" || p.Rules[1].Target != "开发" {
		t.Fatal(p.Rules)
	}
	click(t, tt, "编辑")
	input(t, tt, "编辑规则内容", "NETWORK,broken,DIRECT")
	click(t, tt, "预览修改")
	shown(t, tt, "NETWORK 只接受")
	if len(candidates) != 3 {
		t.Fatal("invalid candidate was sent")
	}
	input(t, tt, "编辑规则内容", "DOMAIN-SUFFIX,example.net,DIRECT")
	if p := confirm(4); p.Rules[0].Payload != "example.net" {
		t.Fatal(p.Rules)
	}
	click(t, tt, "删除")
	until(t, tt, "delete", func() bool { return len(candidates) == 5 })
	if len(candidates[4].Rules) != 3 || candidates[4].Rules[0].Type != "DOMAIN" || !tt.HasText("DOMAIN-SUFFIX,example.org,DIRECT") {
		t.Fatal("active rules changed")
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 {
		t.Fatal("page wrote to workspace", files, err)
	}
	click(t, tt, "编辑")
	tt.Key(0, ui.KeyEscape)
	tt.Advance(300 * time.Millisecond)
	if tt.HasText("预览修改") || len(candidates) != 5 {
		t.Fatal(tt.Texts())
	}
}

func TestQueryConditionsAndUncertainTrace(t *testing.T) {
	raw := `rules:
  - AND,((NETWORK,TCP),(PROCESS-NAME,browser.exe),(DST-PORT,443)),REJECT
  - DOMAIN-SUFFIX,example.org,DIRECT
  - RULE-SET,remote,REJECT
  - MATCH,DIRECT
`
	tt := tester(t, Options{Current: func() []byte { return []byte(raw) }}, 756, 630)
	shown(t, tt, "推演目标")
	click(t, tt, "规则推演")
	shown(t, tt, "请输入有效域名")
	input(t, tt, "推演目标", "https://docs.example.org/path")
	tt.Key(0, ui.KeyEnter)
	shown(t, tt, "查看缺口")
	if !tt.HasText("缺少进程名") || !tt.HasText("候选第 2 条") || tt.HasText("预览对调") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "更多条件")
	screenshot(t, tt, "conditions")
	input(t, tt, "填写进程名", "browser.exe")
	input(t, tt, "填写源端口", "65536")
	click(t, tt, "使用条件")
	shown(t, tt, "端口应为")
	input(t, tt, "填写源端口", "4250")
	input(t, tt, "填写DSCP", "64")
	click(t, tt, "使用条件")
	shown(t, tt, "DSCP 应为")
	input(t, tt, "填写DSCP", "0")
	input(t, tt, "填写进程 UID", "2001")
	input(t, tt, "填写入站用户", "example")
	click(t, tt, "使用条件")
	shown(t, tt, "第 1 条最先符合，选择 REJECT")
	click(t, tt, "传输协议")
	click(t, tt, "UDP")
	click(t, tt, "规则推演")
	shown(t, tt, "第 2 条最先符合，选择 DIRECT")
	click(t, tt, "已加条件")
	click(t, tt, "清空条件")
	click(t, tt, "使用条件")
	shown(t, tt, "更多条件")
	input(t, tt, "推演目标", "other.test")
	click(t, tt, "规则推演")
	shown(t, tt, "缺少规则集 remote")
	if tt.HasText("第 4 条最先符合") {
		t.Fatal("unknown provider became a deterministic fallback")
	}
}

func TestChangedQueryAndChoiceDiscardOldAdvice(t *testing.T) {
	q := preset
	q.IP = "192.0.2.70"
	choice := "DIRECT"
	sent := 0
	tt := tester(t, Options{Current: func() []byte { return []byte(config) }, Query: q, Expected: "开发",
		Choices: func() map[string]string { return map[string]string{"开发": choice} },
		Preview: func(string, []byte) { sent++ },
	}, 780, 606)
	shown(t, tt, "预览对调")
	choice = "REJECT"
	click(t, tt, "预览对调")
	shown(t, tt, "组内选择已变化")
	if sent != 0 {
		t.Fatal("used stale runtime choices")
	}
	input(t, tt, "推演目标", "assets.example.org:443")
	if tt.HasText("预览对调") || tt.HasText("当前推演  ·") || tt.HasText("已加条件") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "规则推演")
	shown(t, tt, "当前推演  ·  assets.example.org:443")
	click(t, tt, "更多条件")
	if tt.HasText(q.IP) {
		t.Fatal("reused DNS answer for another domain")
	}
	click(t, tt, "取消")
}

func TestFavoriteRoundTripAndReview(t *testing.T) {
	dir := t.TempDir()
	previews := 0
	o := Options{Current: func() []byte { return []byte(config) }, Dir: dir, Query: preset, Preview: func(string, []byte) { previews++ }}
	tt := tester(t, o, 876, 618)
	shown(t, tt, "收藏目标")
	click(t, tt, "收藏目标")
	shown(t, tt, "请选择期望策略")
	click(t, tt, "期望策略")
	click(t, tt, "开发")
	click(t, tt, "收藏目标")
	shown(t, tt, "已收藏")
	items, err := policy.LoadFavorites(dir)
	if err != nil || len(items) != 1 || items[0].Expected != "开发" || items[0].Query != preset {
		t.Fatal(items, err)
	}
	shown(t, tt, "预览对调")
	click(t, tt, "预览对调")
	until(t, tt, "preview", func() bool { return previews == 1 })
	click(t, tt, "收藏")
	shown(t, tt, "候选 开发")
	if !tt.HasText("当前 DIRECT") || !tt.HasText("符合期望") {
		t.Fatal(tt.Texts())
	}
	screenshot(t, tt, "favorites")
	click(t, tt, "推演")
	shown(t, tt, "预览对调")
	click(t, tt, "重新读取规则")
	click(t, tt, "收藏")
	shown(t, tt, "与期望不同")
	click(t, tt, "移除收藏 "+preset.Address())
	shown(t, tt, "已移除")
	items, err = policy.LoadFavorites(dir)
	if err != nil || len(items) != 0 {
		t.Fatal(items, err)
	}
	if previews != 1 {
		t.Fatal(previews)
	}
}

func TestStaleSourceAndDuplicateHistory(t *testing.T) {
	active := config
	var calls int
	tt := tester(t, Options{Current: func() []byte { return []byte(active) }, Preview: func(string, []byte) { calls++ },
		Locate: func(int) { calls++ }, Expected: "开发", History: &History{Query: preset, Rule: "DOMAIN,docs.example.org,开发", Line: 55, Version: "过去版本", Target: "开发"},
	}, 768, 610)
	shown(t, tt, "预览对调")
	active += "  - DOMAIN,docs.example.org,开发\n"
	click(t, tt, "预览对调")
	click(t, tt, "查看现位置")
	shown(t, tt, "配置已变化")
	if calls != 0 {
		t.Fatal(calls)
	}
	click(t, tt, "重新读取规则")
	shown(t, tt, "当前版本无唯一对应项")
	if tt.HasText("查看现位置") || !tt.HasText("过去版本") {
		t.Fatal(tt.Texts())
	}
	active = "rules: ["
	click(t, tt, "重新读取规则")
	shown(t, tt, "当前配置无法推演")
	if tt.HasText("预览对调") {
		t.Fatal("stale candidate")
	}
	active = config
	click(t, tt, "重新读取")
	shown(t, tt, "查看现位置")
}

func TestFavoriteReadFailurePreservesFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rule-favorites.json")
	if err := os.WriteFile(path, []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	tt := tester(t, Options{Current: func() []byte { return []byte(config) }, Query: preset, Expected: "开发", Dir: dir}, 732, 560)
	shown(t, tt, "收藏目标")
	click(t, tt, "收藏")
	shown(t, tt, "收藏读取失败")
	if data, err := os.ReadFile(path); err != nil || string(data) != "bad" {
		t.Fatal("overwrote invalid file")
	}
}

func TestUnmountAndRemountWhileLoading(t *testing.T) {
	show := ui.NewSignal(true)
	raw := ui.NewSignal(config)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			ui.Show(show, func() { Page(Options{Current: func() []byte { return []byte(raw.Get()) }, Query: preset}) },
				func() { ui.Text("已离开") })
		})
	}, 810, 560)
	defer tt.Close()
	for i := 0; i < 4; i++ {
		raw.Set(fmt.Sprintf("rules: ['DOMAIN,a%d.example,DIRECT','MATCH,REJECT']", i))
		tt.Advance(16 * time.Millisecond)
		show.Set(false)
		tt.Advance(16 * time.Millisecond)
		if !tt.HasText("已离开") {
			t.Fatal(tt.Texts())
		}
		show.Set(true)
		tt.Advance(16 * time.Millisecond)
	}
	raw.Set(config)
	shown(t, tt, "第 1 条最先符合，选择 DIRECT")
	assertCleanReactiveGraph(t, tt)
}

func TestLargeStrategyChooser(t *testing.T) {
	var b strings.Builder
	b.WriteString("proxies:\n")
	for i := 1; i <= 2500; i++ {
		fmt.Fprintf(&b, "  - {name: '节点-%04d', type: http}\n", i)
	}
	b.WriteString("rules:\n  - DOMAIN-SUFFIX,example.org,DIRECT\n  - DOMAIN,docs.example.org,节点-2499\n  - MATCH,DIRECT\n")
	data := []byte(b.String())
	var preview string
	tt := tester(t, Options{Current: func() []byte { return data }, Query: preset, Preview: func(_ string, data []byte) { preview = string(data) }}, 820, 618)
	shown(t, tt, "更换策略")
	pick := func(trigger, name string) {
		t.Helper()
		click(t, tt, trigger)
		shown(t, tt, "筛选策略名称")
		if len(tt.Texts()) > 250 {
			t.Fatal("eagerly mounted all targets")
		}
		input(t, tt, "筛选策略名称", name)
		click(t, tt, name)
		click(t, tt, "使用策略")
	}
	pick("期望策略", "节点-2499")
	shown(t, tt, "预览对调")
	click(t, tt, "更换策略")
	pick("新的策略", "节点-2500")
	click(t, tt, "预览修改")
	until(t, tt, "retarget", func() bool { return preview != "" })
	if !strings.Contains(preview, "DOMAIN-SUFFIX,example.org,节点-2500") {
		t.Fatal("wrong member")
	}
}
