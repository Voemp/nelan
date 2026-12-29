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
