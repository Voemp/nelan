package proxies

import (
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"nelan/internal/mihomo"
	"nelan/internal/profile"
	"nelan/internal/traffic"
)

const fixture = `# keep user order
proxies:
  - {name: B, type: socks5, server: b.example.test, port: 8080, dialer-proxy: A}
  - {name: A, type: trojan, server: a.example.test, port: 443, password: private}
  - {name: Loose, type: socks5}
proxy-providers:
  office: {type: file, path: ./unused.yaml}
proxy-groups:
  - name: Work
    type: select
    proxies: [B, Auto, A, DIRECT]
    use: [office]
  - name: Auto
    type: url-test
    proxies: [A, B]
  - {name: Backups, type: fallback, proxies: [A, A, B]}
  - {name: Balance, type: load-balance, use: [office]}
rules: ["MATCH,Work"]
`

func document(t *testing.T, raw string) *profile.Document {
	t.Helper()
	d, err := profile.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func snapshot() map[string]mihomo.Proxy {
	return map[string]mihomo.Proxy{
		"Work":    {Type: "Selector", Now: "Auto", All: []string{"Cloud 2", "A", "DIRECT", "B", "Auto", "Cloud 1"}},
		"Auto":    {Type: "URLTest", Now: "B", All: []string{"A", "B"}},
		"Backups": {Type: "Fallback", Now: "A", All: []string{"A", "B"}},
		"Balance": {Type: "LoadBalance", All: []string{"Cloud 1", "Cloud 2"}},
		"B":       {Type: "Socks5", Delay: 43, Alive: true},
		"A":       {Type: "Trojan", Delay: 22, Alive: true},
		"Cloud 1": {Type: "VMess", Delay: 22, Alive: true},
		"Cloud 2": {Type: "Trojan"},
		"DIRECT":  {Type: "Direct"},
	}
}

func names(rows []row) string {
	var names []string
	for _, r := range rows {
		if r.header() {
			names = append(names, "["+r.key().group+"]")
		}
		for _, id := range r.cells[:r.cols] {
			if id.name != "" {
				names = append(names, id.name)
			}
		}
	}
	return strings.Join(names, " ")
}

func TestProjectionKeepsFileAndLiveInputs(t *testing.T) {
	d, live := document(t, fixture), snapshot()
	c := indexDocument(d, live)
	const want = "[Work] B Auto A DIRECT Cloud 2 Cloud 1 [Auto] A B [Backups] A A B [Balance] Cloud 1 Cloud 2 [] Loose"
	for _, columns := range []int{1, 2, 3} {
		rows := c.rows(filter{columns: columns})
		if got := names(rows); got != want {
			t.Fatalf("%d columns: %s", columns, got)
		}
		keys := make(map[item]bool)
		for _, r := range rows {
			if keys[r.key()] {
				t.Fatalf("duplicate row key %+v", r.key())
			}
			keys[r.key()] = true
		}
	}
	for query, want := range map[string]string{
		"  wOrK ":       "[Work] B Auto A DIRECT Cloud 2 Cloud 1",
		"b.example":     "[Work] B [Auto] B [Backups] B",
		"OFFICE":        "[Work] B Auto A DIRECT Cloud 2 Cloud 1 [Balance] Cloud 1 Cloud 2",
		"vmess":         "[Work] Cloud 1 [Balance] Cloud 1",
		"private":       "",
		"not-in-config": "",
	} {
		got := names(c.rows(filter{query: query, folded: func(string) bool { return true }}))
		if got != want {
			t.Errorf("search %q: %q", query, got)
		}
	}
	delay := func(n string) time.Duration { return time.Duration(live[n].Delay) * time.Millisecond }
	if got := names(c.rows(filter{query: "Work", delay: delay})); got != "[Work] A Cloud 1 B Auto DIRECT Cloud 2" {
		t.Fatalf("stable delay order: %s", got)
	}
	if names(c.rows(filter{})) != want || string(d.Raw) != fixture ||
		!reflect.DeepEqual(d.Groups, document(t, fixture).Groups) || !reflect.DeepEqual(live, snapshot()) {
		t.Fatal("filter changed the catalog, file or snapshot")
	}
	if got := names(indexDocument(d, nil).rows(filter{query: "balance"})); got != "[Balance]" {
		t.Fatalf("empty provider group missing: %q", got)
	}
	if len(indexDocument(nil, live).rows(filter{})) != 0 {
		t.Fatal("stale snapshot used without a document")
	}
}

func TestOnlyActualManualMembersCanSwitch(t *testing.T) {
	d, live := document(t, fixture), snapshot()
	c := indexDocument(d, live)
	for _, tc := range []struct {
		group, node string
		canSwitch   bool
		ref, def    string
	}{
		{"Work", "B", true, "proxy-groups[0].proxies[0]", "proxies[0]"},
		{"Work", "Auto", false, "proxy-groups[0].proxies[1]", "proxy-groups[1]"},
		{"Work", "DIRECT", true, "proxy-groups[0].proxies[3]", ""},
		{"Work", "Cloud 1", true, "", ""},
		{"Auto", "A", false, "proxy-groups[1].proxies[0]", "proxies[1]"},
		{"Backups", "B", false, "proxy-groups[2].proxies[2]", "proxies[0]"},
		{"Balance", "Cloud 2", false, "", ""},
		{"", "Loose", false, "", "proxies[2]"},
	} {
		id, ok := c.resolve(tc.group, tc.node)
		if !ok || c.selectable(id) != tc.canSwitch || c.reference(id).Path != tc.ref || c.definition(id.name).Path != tc.def {
			t.Errorf("%#v => %#v %v %v %v", tc, id, c.selectable(id), c.reference(id), c.definition(id.name))
		}
	}
	if c.reference(c.groups["Backups"].items[1]).Path != "proxy-groups[2].proxies[1]" {
		t.Fatal("second occurrence lost its location")
	}
	if _, ok := c.resolve("Removed", "A"); ok {
		t.Fatal("stale member matched a different group")
	}
	id, _ := c.find("Work", "A")
	for _, g := range []mihomo.Proxy{
		{}, {Type: "URLTest", All: []string{"A"}}, {Type: "Selector", Now: "B", All: []string{"B"}},
	} {
		m := maps.Clone(live)
		m["Work"] = g
		if indexDocument(d, m).selectable(id) {
			t.Fatalf("select allowed against %v", g)
		}
	}
	if got := c.path("Work"); got != "Work → Auto → B 经 A" {
		t.Fatal(got)
	}
	if got := c.path("Balance"); got != "Balance → 未报告选择" {
		t.Fatal(got)
	}
	loop := maps.Clone(live)
	loop["Auto"] = mihomo.Proxy{Now: "Work"}
	if got := indexDocument(d, loop).path("Work"); !strings.HasSuffix(got, "循环引用") {
		t.Fatal(got)
	}
	if !slices.Equal(c.order, []string{"Work", "Auto", "Backups", "Balance", ""}) {
		t.Fatal(c.order)
	}
}

func TestActiveCountsUseActualChainOnce(t *testing.T) {
	counts := activeCounts([]traffic.Record{
		{State: traffic.Active, Chain: []string{"B", "Auto", "Work", "Work"}},
		{State: traffic.Active, Chain: []string{"A", "Work"}},
		{State: traffic.Failed, DialPolicy: "Work"},
		{State: traffic.Ended, Chain: []string{"B", "Work"}},
	})
	if !maps.Equal(counts, map[string]int{"B": 1, "Auto": 1, "Work": 2, "A": 1}) {
		t.Fatal(counts)
	}
}
