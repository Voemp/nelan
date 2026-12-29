package reviewview

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"nelan/internal/policy"
)

const (
	routingBase  = "proxies:\n  - {name: 节点, type: http}\nproxy-groups:\n  - {name: 开发, type: select, proxies: [REJECT, 节点]}\nrules:\n"
	broadRule    = "  - DOMAIN-SUFFIX,example.org,DIRECT\n"
	docsRule     = "  - DOMAIN,docs.example.org,开发\n"
	fallbackRule = "  - MATCH,REJECT\n"
)

func TestForecastSameInputsAndPrivacy(t *testing.T) {
	r := review(t, routingBase+broadRule+docsRule+fallbackRule, routingBase+docsRule+broadRule+fallbackRule)
	dir := t.TempDir()
	favs := []policy.Favorite{
		{Query: policy.Query{Host: "docs.example.org", Port: 443, Network: "TCP", InUser: "privateInUser", ProcessPath: "privateProcessPath"}, Expected: "开发"},
		{Query: policy.Query{Host: "assets.example.org", Network: "TCP"}, Expected: "DIRECT"},
		{Query: policy.Query{Host: "docs.example.org", Port: 443, Network: "UDP"}, Expected: "开发"},
		{Query: policy.Query{Host: "other.test", Network: "TCP"}, Expected: "DIRECT"},
	}
	if err := policy.SaveFavorites(dir, favs); err != nil {
		t.Fatal(err)
	}
	line := 0
	tt := tester(t, 1080, 710, true, func() {
		Page(Options{Review: r, Dir: dir, Cancel: func() {}, Apply: func() {}, Locate: func(n int) { line = n }})
	})
	shown(t, tt, "预计 1 个更换策略，1 个待验证")
	shown(t, tt, "预计影响  ·  docs.example.org:443")
	click(t, tt, "收藏目标")
	for _, text := range []string{"docs.example.org:443", "DIRECT（第 1 条）  →  开发（第 1 条）", "命中变化", "策略相同", "缺少策略组的当前选择", "与期望不同", "符合期望"} {
		if !tt.HasText(text) {
			t.Errorf("missing %q in %q", text, tt.Texts())
		}
	}
	if tt.HasText("private") {
		t.Fatal("private query metadata was displayed")
	}
	screenshot(t, tt, "favorites-dark")
	focus(t, tt, "收藏目标影响预测")
	tt.Key(0, ui.KeyHome)
	tt.Key(0, ui.KeyEnter)
	if line != 6 {
		t.Fatal("expected candidate rule, got line", line)
	}
	after, err := policy.LoadFavorites(dir)
	if err != nil || !slices.Equal(after, favs) {
		t.Fatal("review modified favorites", err)
	}
}

func TestForecastFirstMissingAndInvalid(t *testing.T) {
	dir := t.TempDir()
	r := review(t, "", "rules: ['MATCH,DIRECT']\n")
	ctx := context.Background()
	if got := compareFavorites(ctx, "", r); got.note == "" || len(got.items) != 0 {
		t.Fatal(got)
	}
	if got := compareFavorites(ctx, dir, r); !strings.Contains(got.note, "尚无收藏") {
		t.Fatal(got)
	}
	if err := policy.SaveFavorites(dir, []policy.Favorite{{Query: policy.Query{Host: "a.test"}, Expected: "DIRECT"}}); err != nil {
		t.Fatal(err)
	}
	got := compareFavorites(ctx, dir, r)
	if len(got.items) != 1 || !strings.Contains(got.items[0].detail, "无原配置") || !strings.Contains(got.summary, "首次配置") || strings.Contains(got.summary, "更换") {
		t.Fatal(got)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatal(err)
	}
	path := filepath.Join(dir, files[0].Name())
	if err := os.WriteFile(path, []byte("privateBrokenData"), 0600); err != nil {
		t.Fatal(err)
	}
	got = compareFavorites(ctx, dir, r)
	if !strings.Contains(got.summary, "待核对") || strings.Contains(got.note, "private") || len(got.items) > 0 {
		t.Fatal(got)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "privateBrokenData" {
		t.Fatal("unreadable favorites overwritten", err)
	}
}

func TestPredictionHidesPrivateProviders(t *testing.T) {
	r := policy.Result{Reason: "第 2 条待验证，缺少规则集 privateProvider 的运行时内容", Candidate: &policy.Rule{Target: "privateCandidate"}}
	got := prediction(r)
	if !strings.Contains(got, "待验证") || strings.Contains(got, "private") {
		t.Fatal("candidate treated as fact or provider leaked")
	}
}
