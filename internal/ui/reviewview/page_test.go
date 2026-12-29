package reviewview

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"nelan/internal/client"
	"nelan/internal/mihomo"
	"nelan/internal/profile"
)

func review(t *testing.T, old, next string) *client.Review {
	t.Helper()
	parse := func(raw string) *profile.Document {
		d, err := profile.Parse([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	r := &client.Review{Source: "手动编辑", Next: parse(next)}
	if old != "" {
		r.Before = parse(old)
	}
	p, err := profile.Compare(client.Raw(r.Before), r.Next.Raw)
	if err != nil {
		t.Fatal(err)
	}
	r.Diff, r.File = p, p
	return r
}

func TestPagePartialAndKeyboard(t *testing.T) {
	const old = "# privateFixtureNote\nmixed-port: 7000\nmode: rule\ntun: {enable: false}\nsecret: privateFixtureOld\n"
	const next = "# privateFixtureNote\nmixed-port: 7001\nmode: global\ntun: {enable: false}\nsecret: privateFixtureNew\n"
	r := review(t, old, next)
	var partial []int
	var apply, edit, cancel, line int
	busy := ui.NewSignal(false)
	dir := t.TempDir()
	tt := tester(t, 1040, 690, false, func() {
		Page(Options{Review: r, Dir: dir, Busy: busy.Get, Apply: func() { apply++ }, Cancel: func() { cancel++ }, Edit: func() { edit++ },
			Locate: func(n int) { line = n }, Partial: func(ids []int) { partial = ids }})
	})
	shown(t, tt, "选择第 3 项")
	for _, s := range []string{"手动编辑", "旧行", "新行", "mixed-port: 7000", "mixed-port: 7001", "secret: •••", "确认应用全部", "混合端口 7000 → 7001"} {
		if !tt.HasText(s) {
			t.Errorf("missing %s in %q", s, tt.Texts())
		}
	}
	if tt.HasText("privateFixture") {
		t.Fatal("private source in UI")
	}
	screenshot(t, tt, "wide")
	click(t, tt, "定位候选第 2 行")
	if line != 2 {
		t.Fatal("wrong new line", line)
	}
	line = 0
	focus(t, tt, "配置差异与上下文")
	tt.Key(0, ui.KeyHome)
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnter)
	if line != 0 {
		t.Fatal("deleted text opened candidate", line)
	}
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnter)
	if line != 2 {
		t.Fatal("wrong activation", line)
	}
	click(t, tt, "选择第 3 项")
	focus(t, tt, "选择第 1 项")
	tt.Key(0, ui.KeySpace)
	shown(t, tt, "已选 2 / 3")
	if tt.HasText("确认应用全部") {
		t.Fatal("selection must require a new preview")
	}
	click(t, tt, "预览所选")
	if !slices.Equal(partial, []int{1, 3}) || apply > 0 {
		t.Fatalf("incorrect partial %v or applied %d", partial, apply)
	}
	p, err := r.Diff.Select(partial...)
	if err != nil || !bytes.Equal(p.Raw(), []byte(strings.Replace(next, "global", "rule", 1))) {
		t.Fatal("wrong selected bytes", err)
	}
	tt.Resize(406, 478)
	tt.Advance(350 * time.Millisecond)
	shown(t, tt, "已选 2 / 3")
	inside(t, tt, 406, 478, "配置差异与上下文", "编辑", "预览所选", "取消")
	screenshot(t, tt, "narrow-selected")
	click(t, tt, "影响与预检")
	shown(t, tt, "校验、应用与回退")
	click(t, tt, "差异")
	click(t, tt, "清空")
	click(t, tt, "全选")
	shown(t, tt, "已选 3 / 3")
	click(t, tt, "选择第 1 项")
	click(t, tt, "预览所选")
	if !slices.Equal(partial, []int{2, 3}) {
		t.Fatal("exception to full selection lost", partial)
	}
	click(t, tt, "选择第 1 项")
	busy.Set(true)
	tt.Advance(200 * time.Millisecond)
	for _, item := range []string{"确认应用全部", "编辑", "取消", "清空"} {
		_ = tt.Click(item)
	}
	if edit+apply+cancel != 0 || !tt.HasText("已选 3 / 3") {
		t.Fatal("action ran while busy")
	}
	busy.Set(false)
	tt.Advance(200 * time.Millisecond)
	click(t, tt, "确认应用全部")
	click(t, tt, "编辑")
	click(t, tt, "取消")
	if edit != 1 || apply != 1 || cancel != 1 {
		t.Fatal(edit, apply, cancel)
	}
}

func TestBlockedReview(t *testing.T) {
	r := review(t, "mode: rule\n", "mode: direct\nexternal-controller: 127.0.0.1:8711\ntun: {enable: true}\n")
	r.Blockers = []string{mihomo.ErrControllerConflict.Error(), client.ErrNoGuard.Error()}
	r.Warnings = []string{"仅在受信任的设备上使用本机入口。"}
	remove, apply := 0, 0
	tt := tester(t, 545, 560, true, func() {
		Page(Options{Review: r, Apply: func() { apply++ }, RemoveControllers: func() { remove++ }, Cancel: func() {}, Edit: func() {}})
	})
	shown(t, tt, "预览移除冲突控制接口")
	inside(t, tt, 545, 560, "预览移除冲突控制接口", "审阅预检与系统影响", "取消", "确认应用全部", "编辑")
	screenshot(t, tt, "blocked-dark")
	_ = tt.Click("确认应用全部")
	if !tt.HasText(client.ErrNoGuard.Error()) || !tt.HasText("2 项阻断") || apply != 0 {
		t.Fatal("incomplete blocker handling", apply, tt.Texts())
	}
	click(t, tt, "预览移除冲突控制接口")
	if remove != 1 || apply != 0 {
		t.Fatal(remove, apply)
	}
	click(t, tt, "差异")
	if tt.HasText("127.0.0.1") {
		t.Fatal("controller address was visible")
	}
}

func TestLargeImportBounded(t *testing.T) {
	var b strings.Builder
	b.WriteString("rules:\n")
	for i := 0; i < 16000; i++ {
		fmt.Fprintf(&b, "- DOMAIN,test-%05d.example,DIRECT\n", i)
	}
	b.WriteString("- MATCH,REJECT\n")
	r := review(t, "", b.String())
	line := 0
	tt := tester(t, 960, 585, false, func() {
		Page(Options{Review: r, Locate: func(n int) { line = n }, Cancel: func() {}, Apply: func() {}})
	})
	shown(t, tt, "test-00000.example")
	if len(r.Diff.Hunks) != 1 || len(tt.Texts()) > 300 {
		t.Fatal("first import must virtualize within a single change", len(tt.Texts()))
	}
	focus(t, tt, "配置差异与上下文")
	tt.Key(0, ui.KeyEnd)
	tt.Key(0, ui.KeyEnter)
	if line != 16002 {
		t.Fatal("keyboard did not reach end", line)
	}
	tt.Resize(500, 630)
	tt.Advance(300 * time.Millisecond)
	shown(t, tt, "test-15999.example")
	click(t, tt, "影响与预检")
	click(t, tt, "差异")
	shown(t, tt, "test-15999.example")
	if tt.HasText("test-00000.example") {
		t.Fatal("scroll position lost on tab switch")
	}
}

func TestReviewMissingOrStale(t *testing.T) {
	r := review(t, "mode: rule\n", "mode: global\n")
	r.Next = r.Before
	for i, bad := range []*client.Review{nil, {}, r} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			tt := tester(t, 390, 320, false, func() { Page(Options{Review: bad, Apply: func() { t.Fatal("stale apply") }}) })
			shown(t, tt, "无法确认预览版本")
			if tt.HasText("确认应用全部") {
				t.Fatal("invalid review actionable")
			}
		})
	}
}

func TestRemountRequiresFreshConfirmation(t *testing.T) {
	const old = "mode: rule\nipv6: false\nlog-level: info\n"
	const next = "mode: direct\nipv6: true\nlog-level: warning\n"
	full := review(t, old, next)
	p, err := full.Diff.Select(1, 3)
	if err != nil {
		t.Fatal(err)
	}
	selected := review(t, old, string(p.Raw()))
	selected.Source = "所选变更"
	current := ui.NewSignal(full)
	var applied *client.Review
	tt := tester(t, 980, 625, false, func() {
		ui.DynamicOn(current.Get, func(r *client.Review) {
			Page(Options{Review: r, Apply: func() { applied = r }, Partial: func(ids []int) {
				if !slices.Equal(ids, []int{1, 3}) {
					t.Fatal("wrong selection", ids)
				}
				current.Set(selected)
			}})
		})
	})
	shown(t, tt, "选择第 3 项")
	click(t, tt, "选择第 1 项")
	click(t, tt, "选择第 3 项")
	click(t, tt, "预览所选")
	shown(t, tt, "已选 0 / 2")
	if applied != nil || tt.HasText("ipv6: true") || !tt.HasText("所选变更") || tt.HasText("预览所选") {
		t.Fatal("partial confirmation did not reset the review", tt.Texts())
	}
	click(t, tt, "确认应用全部")
	if applied != selected {
		t.Fatal("the original candidate escaped re-review")
	}
}

func TestNarrowApprovalAndUnboundedScalar(t *testing.T) {
	r := review(t, "", "mode: "+strings.Repeat("大", 300000)+"\ntun: {enable: true}\n")
	r.Warnings = []string{"开启 TUN 可能改变系统路由。"}
	tt := tester(t, 356, 450, true, func() { Page(Options{Review: r, Cancel: func() {}, Apply: func() {}, Edit: func() {}}) })
	shown(t, tt, "可能改变系统路由")
	inside(t, tt, 356, 450, "审阅预检与系统影响", "取消", "确认应用全部", "编辑")
	click(t, tt, "差异")
	shown(t, tt, "大大大")
	for _, text := range tt.Texts() {
		if len(text) > 850 || !utf8.ValidString(text) {
			t.Fatalf("unbounded or invalid rendered text, bytes=%d", len(text))
		}
	}
}
