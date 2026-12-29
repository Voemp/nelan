package inspector

import (
	"bytes"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"nelan/internal/policy"
	"nelan/internal/profile"
	"nelan/internal/traffic"
)

func TestRulesForecastAndReviewedSwap(t *testing.T) {
	d := document(t, sample)
	current := ui.NewSignal(d)
	choices := ui.NewSignalFunc(map[string]string{"开发": "文档节点"}, maps.Equal[map[string]string, map[string]string])
	hits := ui.NewSignalFunc(map[int]uint64{7: 8}, nil)
	line := 0
	var source string
	var candidate []byte
	m := New(Options{Dir: t.TempDir(), Current: current.Get, Choices: choices.Get, Hits: hits.Get, Locate: func(n int) { line = n },
		Preview: func(s string, b []byte) { source = s; candidate = b }})
	tt := window(t, 320, 420, m.Rules)
	waitFor(t, tt, "规则列表")
	requireTexts(t, tt, "example.org → DIRECT", "8 次")
	visible(t, tt, 320, 420, "规则列表", "规则表", "推演", "收藏", "搜索条件或策略")
	render(t, tt, "rules")
	hits.Set(map[int]uint64{7: 15})
	tt.Advance(32 * time.Millisecond)
	requireTexts(t, tt, "15 次")
	tap(t, tt, "查看第 1 条规则")
	tap(t, tt, "定位第 7 行")
	if line != 7 {
		t.Fatal(line)
	}
	tap(t, tt, "返回规则表")
	input(t, tt, "搜索条件或策略", "开发")
	requireTexts(t, tt, "1 / 4 条")
	tap(t, tt, "推演")
	input(t, tt, "推演目标", "https://docs.example.org/unused?q=1")
	tap(t, tt, "选择预期出口")
	visible(t, tt, 320, 420, "搜索预期出口", "预期出口列表")
	input(t, tt, "搜索预期出口", "开发")
	tap(t, tt, "开发")
	tap(t, tt, "规则推演")
	waitFor(t, tt, "生成最小修正")
	requireTexts(t, tt, "被遮挡", "当前推演", "最先符合")
	if m.query.Peek().Address() != "docs.example.org:443" {
		t.Fatal(m.query.Peek())
	}
	visible(t, tt, 320, 420, "收藏预期", "规则推演", "选择预期出口", "推演目标")
	render(t, tt, "forecast")
	tap(t, tt, "收藏预期")
	waitFor(t, tt, "已收藏目标")
	list, err := policy.LoadFavorites(m.opts.Dir)
	if err != nil || len(list) != 1 || list[0].Query != m.query.Peek() || list[0].Expected != "开发" {
		t.Fatal(list, err)
	}
	tap(t, tt, "规则表")
	waitFor(t, tt, "被遮挡")
	requireTexts(t, tt, "推演命中", "15 次")
	tap(t, tt, "推演")
	tt.Resize(430, 790)
	tt.Advance(250 * time.Millisecond)
	render(t, tt, "forecast-wide")
	tap(t, tt, "生成最小修正")
	waitFor(t, tt, "预览修正")
	requireTexts(t, tt, "对调第 1、2 条规则", "开发 → 文档节点", "1 个预计改变路径")
	render(t, tt, "review")
	tap(t, tt, "查看收藏对照")
	requireTexts(t, tt, "当前  DIRECT", "候选  开发")
	tap(t, tt, "返回")
	choices.Set(map[string]string{"开发": "DIRECT"})
	tt.Advance(250 * time.Millisecond)
	requireTexts(t, tt, "请返回重新生成候选")
	if tt.HasText("预览修正") || candidate != nil {
		t.Fatal("stale choice was accepted")
	}
	tap(t, tt, "返回")
	waitFor(t, tt, "生成最小修正")
	tap(t, tt, "生成最小修正")
	waitFor(t, tt, "预览修正")
	current.Set(document(t, "# next\n"+sample))
	tt.Advance(200 * time.Millisecond)
	waitFor(t, tt, "生成最小修正")
	if tt.HasText("预览修正") || candidate != nil {
		t.Fatal("stale file was accepted")
	}
	tap(t, tt, "生成最小修正")
	waitFor(t, tt, "预览修正")
	requireTexts(t, tt, "第 8、9 行")
	tap(t, tt, "预览修正")
	if !strings.Contains(source, "对调第 1、2 条规则") {
		t.Fatal(source)
	}
	want := strings.Replace("# next\n"+sample, "  - DOMAIN-SUFFIX,example.org,DIRECT # 全站\n  - DOMAIN,docs.example.org,开发 # 文档", "  - DOMAIN,docs.example.org,开发 # 文档\n  - DOMAIN-SUFFIX,example.org,DIRECT # 全站", 1)
	if !bytes.Equal(candidate, []byte(want)) || string(d.Raw) != sample {
		t.Fatal(string(candidate))
	}
	input(t, tt, "推演目标", "changed.example.net")
	if tt.HasText("生成最小修正") || tt.HasText("最先符合") {
		t.Fatal("stale prediction still visible", tt.Texts())
	}
	tap(t, tt, "收藏")
	requireTexts(t, tt, "docs.example.org:443")
	tap(t, tt, "载入收藏 docs.example.org:443")
	waitFor(t, tt, "生成最小修正")
	tap(t, tt, "收藏")
	tap(t, tt, "移除收藏 docs.example.org:443")
	waitFor(t, tt, "已移除收藏")
	list, err = policy.LoadFavorites(m.opts.Dir)
	if err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
}

func TestHistoricalQueryStaysSeparate(t *testing.T) {
	d := document(t, sample)
	all := ui.NewSignalFunc(records("v7"), nil)
	m := New(Options{Current: func() *profile.Document { return d }, Records: all.Get})
	m.explain(all.Peek()[2], "开发")
	tt := window(t, 360, 660, m.Rules)
	waitFor(t, tt, "当前推演")
	requireTexts(t, tt, "历史命中", "v7", "Domain,docs.example.org", "开发  →  文档节点", "选择 DIRECT")
	all.Set(nil)
	tt.Advance(1 * time.Second)
	requireTexts(t, tt, "原记录已不在列表中", "当前推演")
	input(t, tt, "推演目标", "new.example.org:443")
	if tt.HasText("历史命中") {
		t.Fatal(tt.Texts())
	}
	tap(t, tt, "规则推演")
	waitFor(t, tt, "当前推演")
	if q := m.query.Peek(); q.IP != "" || q.Process != "" || q.InType != "" || m.historyID.Peek() != "" {
		t.Fatal(q)
	}
}

func TestRuleConditionsAndMissingEvidence(t *testing.T) {
	d := document(t, "rules:\n  - IP-CIDR,192.0.2.0/24,REJECT\n  - MATCH,DIRECT\n")
	m := New(Options{Current: func() *profile.Document { return d }})
	tt := window(t, 360, 690, m.Rules)
	waitFor(t, tt, "规则列表")
	tap(t, tt, "推演")
	input(t, tt, "推演目标", "bad host")
	tap(t, tt, "规则推演")
	requireTexts(t, tt, "请输入有效域名")
	input(t, tt, "推演目标", "unresolved.example.org:443")
	tap(t, tt, "规则推演")
	waitFor(t, tt, "候选第 3 行")
	requireTexts(t, tt, "待验证")
	if tt.HasText("生成最小修正") {
		t.Fatal(tt.Texts())
	}
	tap(t, tt, "查看匹配依据")
	requireTexts(t, tt, "IP-CIDR", "待验证")
}

func TestFavoritesCorruptionAndExternalUpdate(t *testing.T) {
	d := document(t, sample)
	dir := t.TempDir()
	path := filepath.Join(dir, "rule-favorites.json")
	if err := os.WriteFile(path, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	q := policy.Query{Host: "docs.example.org", Network: "TCP"}
	m := New(Options{Dir: dir, Current: func() *profile.Document { return d }})
	m.useQuery(q, "", "开发")
	show := ui.NewSignal(true)
	tt := window(t, 360, 690, func() { ui.Show(show, m.Rules) })
	waitFor(t, tt, "收藏读取失败")
	tap(t, tt, "收藏预期")
	if raw, _ := os.ReadFile(path); string(raw) != "invalid" {
		t.Fatal("overwrote unreadable file")
	}
	show.Set(false)
	tt.Advance(32 * time.Millisecond)
	if err := policy.SaveFavorites(dir, nil); err != nil {
		t.Fatal(err)
	}
	show.Set(true)
	tt.Advance(32 * time.Millisecond)
	waitFor(t, tt, "当前推演")
	other := []policy.Favorite{{Query: q, Expected: "REJECT"}}
	if err := policy.SaveFavorites(dir, other); err != nil {
		t.Fatal(err)
	}
	tap(t, tt, "收藏预期")
	waitFor(t, tt, "请核对后再保存")
	if got, _ := policy.LoadFavorites(dir); !slices.Equal(got, other) {
		t.Fatal(got)
	}
}

func TestRulesVirtualizeAndManualOrder(t *testing.T) {
	var raw strings.Builder
	raw.WriteString("rules:\n")
	for i := range 6000 {
		fmt.Fprintf(&raw, "  - DOMAIN,r%d.example.org,DIRECT\n", i)
	}
	d := document(t, raw.String())
	var candidate []byte
	m := New(Options{Current: func() *profile.Document { return d }, Preview: func(_ string, b []byte) { candidate = b }})
	tt := window(t, 360, 690, m.Rules)
	waitFor(t, tt, "规则列表")
	if n := len(tt.Texts()); n > 170 {
		t.Fatalf("nonvirtual rules %d", n)
	}
	input(t, tt, "搜索条件或策略", "r4000.example.org")
	tap(t, tt, "查看第 4001 条规则")
	tap(t, tt, "上移一条")
	waitFor(t, tt, "预览修正")
	tt.Resize(320, 420)
	tt.Advance(100 * time.Millisecond)
	visible(t, tt, 320, 420, "返回", "预览修正")
	tap(t, tt, "预览修正")
	after := document(t, string(candidate))
	if after.Rules[3999].Raw != d.Rules[4000].Raw || after.Rules[4000].Raw != d.Rules[3999].Raw {
		t.Fatal("unexpected order")
	}
}

func TestRulesUnavailable(t *testing.T) {
	current := ui.NewSignal[*profile.Document](nil)
	m := New(Options{Current: current.Get, Records: func() []traffic.Record { return nil }})
	tt := window(t, 320, 420, m.Rules)
	requireTexts(t, tt, "尚无生效配置")
	current.Set(document(t, sample))
	tt.Advance(time.Second)
	waitFor(t, tt, "规则列表")
}
