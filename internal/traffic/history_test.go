package traffic

import (
	"fmt"
	"testing"
	"time"
)

var epoch = time.Unix(1_000_000, 0)

func offset(sec int) time.Time { return epoch.Add(time.Duration(sec) * time.Second) }

func TestEngineRevisionPredatesFirstSample(t *testing.T) {
	var h History
	h.Change(epoch, "current")
	live := []Record{{CoreID: "retained", Started: offset(1), Version: "earlier"}}
	h.Observe(Frame{Run: "service", At: offset(5), Live: live})
	live[0].Version = "current"
	h.Observe(Frame{Run: "service", At: offset(6), Live: live})
	if h.Snapshot().Records[0].Version != "earlier" {
		t.Fatal("embedded revision was rewritten")
	}
}

func TestHistoryKeepsRouteAndVersionAfterReload(t *testing.T) {
	var h History
	h.Change(epoch, "a")
	one := Record{CoreID: "1", Started: offset(1), Host: "one.test", Chain: []string{"A", "Group"}, Up: 40}
	h.Observe(Frame{Run: "x", At: offset(2), Up: 40, Live: []Record{one}})
	first := h.Snapshot()
	h.Change(offset(3), "")
	h.Change(offset(5), "b")
	one.Chain[0] = "B"
	one.Down = 10
	h.Observe(Frame{Run: "x", At: offset(6), Up: 120, Down: 10, Live: []Record{one, {CoreID: "2", Started: offset(5)}, {CoreID: "3", Started: offset(4)}}, Errors: []Record{{CoreID: "1", Started: offset(2), Reason: "timeout"}}})
	snap := h.Snapshot()
	if len(snap.Rates) != 1 || snap.Rates[0].Up != 20 || snap.Rates[0].Down != 2.5 || snap.Active != 3 || len(snap.Records) != 4 {
		t.Fatalf("snapshot: %+v", snap)
	}
	r, ok := snap.Find(first.Records[0].ID)
	if !ok || r.Node() != "A" || r.Group() != "Group" || r.Version != "a" || r.Down != 10 || r.FirstReturn != offset(6) || first.Records[0].Down != 0 || first.Records[0].Node() != "A" {
		t.Fatalf("old stream mutated: %+v", r)
	}
	if snap.Records[0].Version != "b" || snap.Records[1].Version != "" || snap.Records[2].State != Failed || snap.Records[2].Version != "a" {
		t.Fatal(snap)
	}
	h.Observe(Frame{Run: "x", At: offset(5)})
	if h.Snapshot().Active != 3 {
		t.Fatal("out of order poll")
	}
	h.Observe(Frame{Run: "x", At: offset(7), Errors: []Record{{CoreID: "1"}}})
	if s := h.Snapshot(); s.Active != 0 || len(s.Records) != 4 || len(s.Rates) != 1 {
		t.Fatal(s)
	}
	h.ClearClosed()
	h.Observe(Frame{Run: "x", At: offset(8), Errors: []Record{{CoreID: "1"}}})
	if len(h.Snapshot().Records) != 0 {
		t.Fatal("deleted failure resurrected")
	}
	h.Observe(Frame{Run: "y", At: offset(9), Errors: []Record{{CoreID: "1"}}})
	if s := h.Snapshot(); len(s.Records) != 1 || len(s.Rates) != 0 || s.Records[0].Version != "" {
		t.Fatal("restarted", s)
	}
}

func TestHistoryBoundedAndFilters(t *testing.T) {
	var h History
	for i := 1; i <= MaxClosed+100; i++ {
		h.Observe(Frame{Run: "core", At: offset(i), Up: int64(i), Live: []Record{{CoreID: fmt.Sprint(i), Host: "Host.test", Port: "443", Started: offset(i), Network: "tcp", App: "mail", Device: "A", Chain: []string{"exit", "Dev"}, Rule: "Domain", Payload: "host.test", Down: int64(i)}}})
	}
	s := h.Snapshot()
	if len(s.Records) != MaxClosed+1 || len(s.Rates) != 60 || s.Active != 1 {
		t.Fatal(len(s.Records), len(s.Rates), s.Active)
	}
	f := Filter{Search: "host.TEST:443", Network: "TCP", Rule: "Domain,host.test", Device: "A", Route: "Dev", State: Ended, Order: "down", Ascending: true}
	items := f.Records(s.Records)
	if len(items) != MaxClosed || items[0].Down != 100 || s.Records[0].State != Active {
		t.Fatal("filter or order")
	}
	f.Route = "De"
	if len(f.Records(s.Records)) != 0 {
		t.Fatal("partial match on reverse lookup")
	}
	h.Close(offset(MaxClosed + 101))
	if s := h.Snapshot(); len(s.Records) != MaxClosed || s.Active != 0 || len(s.Rates) != 0 {
		t.Fatal("after close")
	}
}

func TestLateAppearanceAndReuse(t *testing.T) {
	var h History
	h.Change(epoch, "old")
	h.Change(offset(3), "new")
	h.Observe(Frame{Run: "one", At: offset(5), Live: []Record{{CoreID: "x", Started: offset(1)}}})
	h.Observe(Frame{Run: "one", At: offset(6), Live: []Record{{CoreID: "x", Started: offset(6)}, {CoreID: "x", Started: offset(6)}}})
	s := h.Snapshot()
	if len(s.Records) != 2 || s.Records[0].Version != "new" || s.Records[1].Version != "old" || s.Records[0].ID == s.Records[1].ID {
		t.Fatal(s)
	}
}
