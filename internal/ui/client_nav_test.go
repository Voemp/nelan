package workspace

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"nelan/internal/app"
	"nelan/internal/client"
	"nelan/internal/device"
	"nelan/internal/profile"
	"nelan/internal/traffic"
	"nelan/internal/ui/connections"
	"nelan/internal/ui/editor"
	"nelan/internal/ui/kit"
	"nelan/internal/ui/proxies"
)

// Publish immutable snapshots without starting the desktop polling loop.
func mountSearch(t *testing.T, raw string) (*clientTester, *clientView) {
	t.Helper()
	doc := searchDocument(t, raw)
	var v *clientView
	w := &clientTester{t: t}
	w.Tester = ui.NewTester(func() {
		ui.Current().SetTheme(kit.LightTheme())
		ws := newTestWorkspace(app.State{})
		ws.ctx, ws.sidebarCollapsed = t.Context(), ui.NewSignal(true)
		v = &clientView{w: ws, c: ui.Current(), query: ui.NewSignal(""), search: ui.NewSignal(false),
			question: ui.NewSignal[*question](nil), chosen: ui.NewSignal(""), field: ui.NewSignal(0),
			doc: ui.NewSignal(doc), mesh: ui.NewSignalFunc(device.Snapshot{}, nil),
			state: ui.NewSignal(&client.State{Document: doc, Index: client.NewIndex(doc)})}
		v.list = connections.New(connections.Options{Records: v.records, Selected: v.chosen})
		v.editor = editor.New(editor.Options{Current: func() string { return string(v.raw()) }, Expand: v.expandEditor})
		v.proxies = proxies.New(proxies.Options{Document: v.doc.Get, Records: v.records})
		v.shortcuts()
		ui.DynamicOn(ws.activePage.Get, func(page PageID) {
			switch page {
			case PageEditor:
				v.editor.Expanded()
			case PageConnections:
				v.list.Page()
			case PageProxies:
				v.proxies.Page()
			}
		})
		v.dialogs()
		kit.MountToastViewport()
	}, 1100, 840)
	t.Cleanup(func() { assertCleanUI(t, w.Tester); w.Close() })
	return w, v
}

func searchDocument(t *testing.T, raw string) *profile.Document {
	t.Helper()
	d, err := profile.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func (w *clientTester) searchFor(text string) {
	w.t.Helper()
	w.Key(ui.Cmd, ui.KeyK)
	w.Advance(240 * time.Millisecond)
	w.Type(text)
	w.Advance(240 * time.Millisecond)
	if !w.Focused("全局搜索") || !w.HasText(text) {
		w.t.Fatalf("global query did not receive %q: %q", text, w.Texts())
	}
}

func TestGlobalSearchRefreshesIdenticalConnectionLabels(t *testing.T) {
	for _, action := range []string{"click", "enter"} {
		t.Run(action, func(t *testing.T) {
			w, v := mountSearch(t, uiSample)
			publish := func(ids ...string) {
				s := *v.state.Peek()
				s.Traffic.Records = nil
				for _, id := range ids {
					s.Traffic.Records = append(s.Traffic.Records, traffic.Record{
						ID: id, App: "Mail", Device: "本机", Host: "docs.test", Port: "443", State: traffic.Ended})
				}
				v.state.Set(&s)
				w.Advance(48 * time.Millisecond)
			}
			publish("old", "older")
			w.searchFor("docs.test")
			publish("new", "old")
			if action == "click" {
				w.press("Mail  ·  docs.test:443")
			} else {
				w.Key(0, ui.KeyEnter)
				w.Advance(240 * time.Millisecond)
			}
			if v.search.Peek() || v.w.activePage.Peek() != PageConnections || v.chosen.Peek() != "new" {
				t.Fatalf("selected %q, want current first record", v.chosen.Peek())
			}
			w.searchFor("docs.test")
			publish()
			w.Key(0, ui.KeyEnter)
			w.Advance(240 * time.Millisecond)
			if !w.HasText("没有匹配项") || !v.search.Peek() {
				t.Fatal("opened an expired record")
			}
		})
	}
}

func TestGlobalSearchUsesCurrentRepeatedRuleLocation(t *testing.T) {
	const raw = "rules:\n  - DOMAIN,docs.test,DIRECT\n  - DOMAIN,docs.test,DIRECT\n"
	w, v := mountSearch(t, "# before\n"+raw)
	w.searchFor("docs.test")
	d := searchDocument(t, "# after\n"+raw)
	v.doc.Set(d)
	v.state.Set(&client.State{Document: d, Index: client.NewIndex(d)})
	w.Advance(48 * time.Millisecond)
	w.press("规则 · 第 4 行")
	if line, _ := v.editor.Position(); line != 4 || v.question.Peek() != nil || v.editor.Text() != string(d.Raw) {
		t.Fatalf("selected line %d, expected the second occurrence in the current revision: %q", line, w.Texts())
	}
}

func TestGlobalSearchRevealsRuleAfterHiddenEditorUpdate(t *testing.T) {
	w, v := mountSearch(t, "rules: []\n")
	d := searchDocument(t, uiSample)
	v.doc.Set(d)
	v.state.Set(&client.State{Document: d, Index: client.NewIndex(d)})
	w.searchFor("example.org")
	w.Key(0, ui.KeyEnter)
	w.Advance(240 * time.Millisecond)
	if line, _ := v.editor.Position(); line != d.Rules[0].Line || v.editor.Text() != uiSample {
		t.Fatalf("hidden editor selected line %d, want %d in current text", line, d.Rules[0].Line)
	}
}
