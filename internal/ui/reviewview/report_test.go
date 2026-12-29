package reviewview

import (
	"bytes"
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"nelan/internal/client"
	"nelan/internal/profile"
)

func TestMovementPreservesOneChoice(t *testing.T) {
	const prefix = "rules:\n"
	const a = "- DOMAIN,a.example,DIRECT\n"
	const b = "- DOMAIN,b.example,DIRECT\n"
	const broad = "- DOMAIN-SUFFIX,example.org,DIRECT\n"
	const exact = "- DOMAIN,docs.example.org,REJECT\n"
	const tail = "- MATCH,DIRECT\n"
	r := review(t, prefix+a+b+broad+exact+tail, prefix+strings.ReplaceAll(a+b, "DIRECT", "REJECT")+exact+broad+tail)
	var ids []int
	tt := tester(t, 1000, 720, false, func() {
		Page(Options{Review: r, Apply: func() { t.Fatal("move must be previewed") }, Partial: func(selected []int) { ids = selected }})
	})
	shown(t, tt, "选择第 3 项")
	click(t, tt, "选择第 3 项")
	click(t, tt, "预览所选")
	if !slices.Equal(ids, []int{3}) {
		t.Fatal(ids)
	}
	p, err := r.Diff.Select(ids...)
	if err != nil || !bytes.Equal(p.Raw(), []byte(prefix+a+b+exact+broad+tail)) {
		t.Fatal("partial selection split the movement or changed another rule", err)
	}
}

func TestExternalSnapshots(t *testing.T) {
	t.Run("loading the external file", func(t *testing.T) {
		r := review(t, "mode: rule\n", "mode: direct\n")
		r.External = true
		file, err := profile.Compare(r.Next.Raw, r.Next.Raw)
		if err != nil {
			t.Fatal(err)
		}
		r.File = file
		tt := tester(t, 960, 600, false, func() { Page(Options{Review: r}) })
		shown(t, tt, "磁盘文件已是候选版本")
		if !tt.HasText(shortVersion(r.Before.Version)) || !tt.HasText("mode: rule") || !tt.HasText("mode: direct") {
			t.Fatal("external preview used file against itself", tt.Texts())
		}
	})
	t.Run("replacing a damaged file", func(t *testing.T) {
		w, err := profile.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(w.Path(), []byte("[privateFixtureBroken"), 0600); err != nil {
			t.Fatal(err)
		}
		r := review(t, "mode: global\n", "mode: direct\n")
		p, err := w.Preview(r.Next.Raw)
		if err != nil || !p.InvalidBase {
			t.Fatal(err)
		}
		r.Source = "回退配置"
		r.Diff, r.File, r.External = p, p, true
		r.Warnings = []string{"磁盘原文已损坏，差异中的原值已全部遮蔽。"}
		tt := tester(t, 960, 630, false, func() { Page(Options{Review: r}) })
		shown(t, tt, "差异以磁盘文件为准")
		if tt.HasText("privateFixture") || !tt.HasText("确认回退") || !tt.HasText(shortVersion(p.BaseVersion)) {
			t.Fatal("unsafe replacement review")
		}
	})
}

func TestDependencyMetadataAndLimits(t *testing.T) {
	const raw = "proxy-providers:\n  privateFixtureProvider:\n    type: http\n    url: https://privateFixtureHost.invalid/path\n    interval: 315\n    path: privateFixtureCache\nexternal-ui: privateFixtureFile\n"
	r := review(t, "", raw)
	r.Source = "https://privateFixtureHost.invalid/key"
	r.Warnings = []string{"https://privateFixtureHost.invalid/key", "第 4 行 · proxy-providers · 确认后内核可能联网获取或自行更新，后续内容不会逐次审阅。配置间隔 315 秒。"}
	n := 0
	for _, item := range prepare(context.Background(), r, "").checks {
		if strings.Contains(item.detail, "间隔 315 秒") {
			n++
		}
	}
	if n != 1 {
		t.Fatal("a dependency should have a single row", n)
	}
	var line int
	tt := tester(t, 1060, 710, true, func() {
		Page(Options{Review: r, Locate: func(n int) { line = n }})
	})
	shown(t, tt, "间隔 315 秒")
	for _, text := range []string{"来源未知", "远程资源", "本机文件", "缓存", "不会逐次审阅"} {
		if !tt.HasText(text) {
			t.Errorf("missing %q in %q", text, tt.Texts())
		}
	}
	if tt.HasText("privateFixture") {
		t.Fatal("dependency or source exposed")
	}
	click(t, tt, "定位候选第 4 行")
	if line != 4 {
		t.Fatal(line)
	}
	long := clipped(strings.Repeat("长", 512*1024), 767)
	if !utf8.ValidString(long) || !strings.HasSuffix(long, "…") || len(long) > 770 {
		t.Fatal("unbounded or broken preview")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if prepare(ctx, r, "") != nil {
		t.Fatal("kept processing an obsolete preview")
	}
}

func TestNoChangesAndIndependentReferences(t *testing.T) {
	r := review(t, "mode: rule\n", "mode: rule\n")
	tt := tester(t, 920, 520, false, func() { Page(Options{Review: r, Apply: func() {}}) })
	shown(t, tt, "没有文本差异")
	if !tt.HasText("确认重新加载") {
		t.Fatal(tt.Texts())
	}
	if consistent(&client.Review{Next: r.Next}) {
		t.Fatal("an unbound candidate is not actionable")
	}
}
