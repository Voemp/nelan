package workspace

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"nelan/internal/app"
	"nelan/internal/client"
	"nelan/internal/policy"
	"nelan/internal/traffic"
	"nelan/internal/ui/diagnostics"
	"nelan/internal/ui/kit"
)

func TestConnectionFavoriteSurvivesNewSourcePort(t *testing.T) {
	dir := t.TempDir()
	svc, err := app.Open(filepath.Join(dir, "config.json"), testSecrets{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	manager, err := client.Open(client.Options{Dir: filepath.Join(dir, "core"), Core: &viewEngine{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := manager.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	first := traffic.Record{ID: "first", Device: "本机", App: "Mail", Entry: "Mixed", Network: "tcp",
		SourceIP: "127.0.0.1", SourcePort: "50000", Host: "Docs.Test", Port: "443", Chain: []string{"DIRECT"}}
	next := first
	next.ID, next.SourcePort, next.Host = "next", "51000", "docs.test"
	var v *clientView
	w := &clientTester{t: t}
	w.Tester = ui.NewTester(func() {
		ui.Current().SetTheme(kit.LightTheme())
		ws := newTestWorkspace(app.State{})
		ws.service, ws.ctx = svc, t.Context()
		v = &clientView{ClientOptions: &ClientOptions{Manager: manager, Dir: dir}, w: ws, c: ui.Current(),
			state: ui.NewSignal(manager.State()), working: ui.NewSignal(""), enabled: ui.NewSignal(false),
			favorites: ui.NewSignalFunc[[]policy.Favorite](nil, nil), chosen: ui.NewSignal(first.ID)}
		diagnostics.Page(diagnostics.Options{
			Records: func() []traffic.Record { return []traffic.Record{first, next} }, Selected: v.chosen,
			Expected: v.expected, OnFavorite: v.favorite,
		})
		kit.MountToastViewport()
	}, 1080, 860)
	t.Cleanup(func() { assertCleanUI(t, w.Tester); w.Close() })
	w.press("临时预期")
	w.Type("Work")
	w.press("收藏预期")
	w.await("收藏回读", func() bool { return len(v.favorites.Peek()) == 1 })
	got, err := policy.LoadFavorites(dir)
	if err != nil || len(got) != 1 {
		t.Fatal(got, err)
	}
	want := policy.Query{Host: "docs.test", Port: 443, Network: "TCP", Process: "Mail", InType: "Mixed", SourceIP: first.SourceIP}
	if got[0].Query != want || got[0].Expected != "Work" {
		t.Errorf("saved favorite = %+v", got[0])
	}
	v.chosen.Set(next.ID)
	w.Advance(240 * time.Millisecond)
	if !w.HasText("Work") {
		t.Errorf("new connection lost the saved expectation: %q", w.Texts())
	}
	for _, change := range []func(*traffic.Record){
		func(r *traffic.Record) { r.Device = "other" },
		func(r *traffic.Record) { r.Device = "" },
		func(r *traffic.Record) { r.App = "Browser" },
		func(r *traffic.Record) { r.App = "" },
		func(r *traffic.Record) { r.SourceIP = "127.0.0.2" },
		func(r *traffic.Record) { r.Entry = "TUN" },
		func(r *traffic.Record) { r.Port = "8443" },
		func(r *traffic.Record) { r.Network = "udp" },
		func(r *traffic.Record) { r.Host = "other.test" },
	} {
		other := next
		change(&other)
		if got := ui.Untrack(func() string { return v.expected(other) }); got != "" {
			t.Errorf("unrelated connection %+v matched %q", other, got)
		}
	}
	// Explicit conditions from the rules page, including old port-specific
	// favorites, must win over the reusable target in either storage order.
	exact := recordQuery(next)
	if exact.SourcePort != 51000 || exact.SourceIP != next.SourceIP {
		t.Fatalf("rule prediction lost observed source: %+v", exact)
	}
	specific := policy.Favorite{Query: exact, Expected: "Special"}
	for _, list := range [][]policy.Favorite{{specific, got[0]}, {got[0], specific}} {
		v.favorites.Set(list)
		if got := ui.Untrack(func() string { return v.expected(next) }); got != "Special" {
			t.Errorf("exact conditions lost precedence: %q", got)
		}
	}
	v.favorites.Set([]policy.Favorite{specific})
	if got := ui.Untrack(func() string { return v.expected(first) }); got != "" {
		t.Errorf("explicit source port was ignored: %q", got)
	}
	unknown := next
	unknown.App = ""
	if q := recordQuery(unknown); favoriteQuery(q) != q {
		t.Error("broadened an unidentified application's favorite")
	}
	for _, device := range []string{"other", ""} {
		other := next
		other.Device = device
		if got := ui.Untrack(func() string { return v.expected(other) }); got != "" {
			t.Errorf("applied an exact local favorite to device %q", device)
		}
		v.favorite(other, "other")
		if v.working.Peek() != "" {
			t.Errorf("started saving a local favorite from device %q", device)
		}
	}
}

func TestHistoricalRuleNavigationFollowsOnlyUniqueMatches(t *testing.T) {
	const rule = "  - DOMAIN,docs.test,DIRECT\n"
	original := searchDocument(t, "rules:\n"+rule+"  - MATCH,REJECT\n")
	r := traffic.Record{ID: "old", Version: original.Version, Rule: "Domain", Payload: "docs.test", Chain: []string{"DIRECT"}}
	loc, ok := client.NewIndex(original).Location(original, r, "rule")
	if !ok {
		t.Fatal("missing original rule")
	}
	for _, tc := range []struct {
		name, current string
		wantLine      int
	}{
		{"moved", "rules:\n  - DOMAIN,other.test,REJECT\n" + rule, 3},
		{"deleted", "rules:\n  - DOMAIN,other.test,DIRECT\n", 0},
		{"duplicate", "rules:\n" + rule + rule, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, v := mountSearch(t, tc.current)
			v.locate(loc, true)
			w.Advance(240 * time.Millisecond)
			line, _ := v.editor.Position()
			if tc.wantLine > 0 {
				if v.question.Peek() != nil || line != tc.wantLine || v.field.Peek() != tc.wantLine {
					t.Fatalf("did not follow moved rule, caret at %d", line)
				}
			} else if !w.has("查看历史差异") || v.field.Peek() != 0 || line != 1 {
				t.Fatalf("unresolved rule changed selection, caret at %d", line)
			}
		})
	}
}

func TestGlobalSearchLocatesInlineRuleAndPreservesAmbiguousDraft(t *testing.T) {
	w, v := mountSearch(t, "rules: ['DOMAIN,other.test,REJECT', 'DOMAIN,docs.test,DIRECT']\n")
	w.searchFor("docs.test")
	w.Key(0, ui.KeyEnter)
	want := v.doc.Peek().Rules[1].Location
	w.await("同行规则定位", func() bool {
		line, col := v.editor.Position()
		return line == want.Line && col == want.Column
	})
	if loc, ok := v.fieldLocation(v.doc.Peek(), want.Line); !ok || loc.Path != want.Path {
		t.Fatalf("wrong inline rule %+v", loc)
	}
	draft := "rules:\n  - DOMAIN,docs.test,DIRECT\n  - DOMAIN,docs.test,DIRECT\n"
	v.editor.SetText(draft)
	v.editor.Locate(3)
	v.field.Set(0)
	w.Advance(240 * time.Millisecond)
	w.searchFor("docs.test")
	w.Key(0, ui.KeyEnter)
	w.await("歧义草稿提示", func() bool { return w.HasText("已保留当前选择") })
	if line, _ := v.editor.Position(); line != 3 || v.field.Peek() != 0 || v.editor.Text() != draft {
		t.Fatalf("ambiguous draft changed caret or evidence field: %d / %d", line, v.field.Peek())
	}
}
