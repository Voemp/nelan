package mobile

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"nelan/internal/profile"
)

func TestSelectionChecksLiveStateAndInterveningChoice(t *testing.T) {
	m, f, _ := phone(t, "android")
	ctx := t.Context()
	p := review(t, m, sampleYAML)
	if err := m.commit(ctx, p, connect, scope{Mode: "vpn"}); err != nil {
		t.Fatal(err)
	}
	requested := func() change {
		s := m.snapshot()
		rows := routes(s.Document, s, "", "")
		if len(rows) != 3 || !rows[2].action.current(s) {
			t.Fatal("no current choice")
		}
		return rows[2].action
	}
	a := requested()
	// A second observer selected and restored the original route while the
	// screen was idle. There is no visible difference in the YAML or name.
	f.state.SelectionID = "other"
	if _, err := m.selectNode(ctx, a); !errors.Is(err, profile.ErrStale) || f.count("select") != 0 {
		t.Fatalf("sent stale operation: %v", err)
	}
	a = requested()
	f.hook = func(q request) {
		if q.Op == "select" {
			f.state.SelectionID = "during"
		}
	}
	if _, err := m.selectNode(ctx, a); err == nil || f.count("select") != 1 || m.snapshot().Choices["线路"] != "DIRECT" {
		t.Fatal("ignored native rejection after another choice")
	}
	f.hook = nil
	a = requested()
	type result struct {
		undo change
		err  error
	}
	done := make(chan result, 2)
	for range 2 {
		go func() { undo, err := m.selectNode(ctx, a); done <- result{undo, err} }()
	}
	r1, r2 := <-done, <-done
	if r1.err != nil {
		r1, r2 = r2, r1
	}
	if r1.err != nil || !r1.undo.current(m.snapshot()) || !errors.Is(r2.err, profile.ErrStale) || f.count("select") != 2 {
		t.Fatalf("duplicate actions: %v, %v", r1.err, r2.err)
	}
	f.state.SelectionID = "restart"
	if err := m.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if r1.undo.current(m.snapshot()) {
		t.Fatal("old undo still offered after restart")
	}
	if _, err := m.selectNode(ctx, r1.undo); !errors.Is(err, profile.ErrStale) || f.count("select") != 2 {
		t.Fatal("old undo reached the new session")
	}
}

func TestRouteSectionsAndUnknownState(t *testing.T) {
	d := &profile.Document{Version: "v", Proxies: []profile.Proxy{{Name: "A", Type: "ss"}}}
	s := &state{}
	if rr := routes(d, s, "", ""); len(rr) != 2 || !rr[0].expanded {
		t.Fatal("definitions not initially visible")
	}
	if rr := routes(d, s, "", routeClosed); len(rr) != 1 || rr[0].expanded {
		t.Fatal("cannot collapse definitions")
	}
	for _, name := range []string{"-", routeClosed, routeDefinitions} {
		d.Groups = append(d.Groups, profile.Group{Name: name, Type: "select", Members: []profile.Member{{Name: "A"}}})
	}
	if rr := routes(d, s, "", routeClosed); len(rr) != 4 || rr[0].expanded || !strings.Contains(rr[0].detail, "待核实") {
		t.Fatal("group name collision or unconfirmed live state")
	}
	if rr := routes(d, s, "", "group:"+routeDefinitions); len(rr) != 5 || rr[3].name != "A" || rr[4].expanded {
		t.Fatal("section alias")
	}
	s.Known = true
	if rr := routes(d, s, "", ""); !strings.Contains(rr[0].detail, "未运行") {
		t.Fatal("stopped state was not identified")
	}
	s.Live = response{Running: true, Revision: "other"}
	if rr := routes(d, s, "", ""); strings.Contains(rr[0].detail, "未运行") {
		t.Fatal("different live version confused with stop")
	}
}

func TestLargeGroupKeepsFileOrderAndOnlyOffersLiveMembers(t *testing.T) {
	const count = 5000
	g := profile.Group{Name: "线路", Type: "select"}
	d := &profile.Document{Version: "v"}
	live := group{Name: g.Name, Type: g.Type, Now: "node-4999"}
	for i := range count {
		name := fmt.Sprintf("node-%04d", i)
		g.Members = append(g.Members, profile.Member{Name: name})
		d.Proxies = append(d.Proxies, profile.Proxy{Name: name, Type: "socks5"})
		if i != 10 {
			live.All = append(live.All, fmt.Sprintf("node-%04d", count-i-1))
		}
	}
	d.Groups = []profile.Group{g}
	s := &state{Known: true, Live: response{Running: true, Revision: d.Version, SelectionID: "a", Groups: []group{live}}}
	rows := routes(d, s, "", "")
	if len(rows) != count+2 || !rows[count].selected {
		t.Fatal("lost members or active selection")
	}
	for i, item := range rows[1 : count+1] {
		if item.name != g.Members[i].Name || (item.action.to != "") != (i != count-1 && i != count-11) {
			t.Fatalf("incorrect row %d", i)
		}
	}
	filtered := routes(d, s, "NODE-4989", routeClosed)
	if len(filtered) != 4 || filtered[1].action.to != "" || filtered[1].name != "node-4989" || filtered[3].name != filtered[1].name {
		t.Fatal("search lost definitions or advertised an unavailable node")
	}
}
