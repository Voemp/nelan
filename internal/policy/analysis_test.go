package policy

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDiagnosisAndImpact(t *testing.T) {
	p := mustParse(t, demo)
	for expected, want := range map[string]Expectation{"": Unspecified, "DIRECT": Satisfied, "REJECT": Different, "开发": Different} {
		d := p.Diagnose(docs, expected)
		if d.State != want || (d.Swap != nil) != (expected == "开发") || len(d.Shadowed) != 1 || d.Shadowed[0].Index != 1 {
			t.Fatal(d)
		}
	}
	d := p.Diagnose(docs, "开发")
	if d.Swap.First != 0 || d.Swap.Second != 1 {
		t.Fatal(d.Swap)
	}
	raw, err := p.Swap(d.Swap.First, d.Swap.Second)
	if err != nil {
		t.Fatal(err)
	}
	after := mustParse(t, string(raw))
	if after.Diagnose(docs, "开发").State != Satisfied {
		t.Fatal("swap did not meet expectation")
	}
	udp := docs
	udp.Network = "UDP"
	assets := docs
	assets.Host = "assets.example.org"
	unrelated := docs
	unrelated.Host = "unrelated.test"
	favorites := []Favorite{{docs, "开发"}, {assets, "DIRECT"}, {udp, "开发"}, {unrelated, "DIRECT"}}
	results := Compare(p, after, favorites)
	if len(results) != len(favorites) {
		t.Fatal(results)
	}
	first := results[0]
	if !first.Changed || !first.PathChanged || !first.RuleChanged || first.Before.Target != "DIRECT" || first.After.Target != "开发" || first.State != Satisfied || first.Uncertain {
		t.Fatal(first)
	}
	if first.Before.Trace != nil || first.After.Trace != nil {
		t.Fatal("comparison retained full traces")
	}
	if results[1].Changed || results[1].PathChanged || !results[1].RuleChanged || results[1].State != Satisfied {
		t.Fatal(results[1])
	}
	if !results[2].Uncertain || results[2].Changed || results[2].State != Pending {
		t.Fatal(results[2])
	}
	if results[3].Changed || results[3].RuleChanged || results[3].State != Different {
		t.Fatal(results[3])
	}
	if r := CompareWith(p, after, favorites, map[string]string{"开发": "节点"}); r[2].State != Satisfied || !r[2].Changed {
		t.Fatal(r[2])
	}
}

func TestConservativeExchange(t *testing.T) {
	for _, tt := range []struct {
		rules   []string
		state   Expectation
		propose bool
	}{
		{[]string{"RULE-SET,remote,REJECT", "DOMAIN-SUFFIX,example.org,DIRECT", "DOMAIN,docs.example.org,REJECT"}, Pending, false},
		{[]string{"DOMAIN-SUFFIX,example.org,DIRECT", "DOMAIN,other.test,DIRECT", "DOMAIN,docs.example.org,REJECT"}, Different, true},
		{[]string{"DOMAIN-SUFFIX,example.org,DIRECT", "DOMAIN,assets.example.org,REJECT", "DOMAIN,docs.example.org,REJECT"}, Different, false},
		{[]string{"DOMAIN,docs.example.org,DIRECT", "DOMAIN-SUFFIX,example.org,REJECT"}, Different, false},
		{[]string{"DOMAIN,docs.example.org,DIRECT", "MATCH,REJECT"}, Different, false},
		{[]string{"MATCH,DIRECT", "DOMAIN,docs.example.org,REJECT"}, Different, true},
		{[]string{"DOMAIN-SUFFIX,org,DIRECT", "DOMAIN-SUFFIX,example.org,REJECT"}, Different, true},
		{[]string{"NETWORK,TCP,DIRECT", "AND,((NETWORK,TCP),(DST-PORT,443)),REJECT"}, Different, true},
		{[]string{"IP-CIDR,10.0.0.0/8,DIRECT", "IP-CIDR,10.0.0.0/16,REJECT"}, Different, true},
		{[]string{"NETWORK,TCP,DIRECT", "NETWORK,UDP,REJECT"}, Different, false},
	} {
		t.Run(strings.Join(tt.rules, ";"), func(t *testing.T) {
			p := withRules(t, tt.rules...)
			q := docs
			q.IP = "10.0.1.2"
			d := p.Diagnose(q, "REJECT")
			if d.State != tt.state || (d.Swap != nil) != tt.propose {
				t.Fatal(d)
			}
			if d.Swap != nil {
				b, err := p.Swap(d.Swap.First, d.Swap.Second)
				if err != nil {
					t.Fatal(err)
				}
				if r := mustParse(t, string(b)).Match(q); r.Target != "REJECT" {
					t.Fatal(r)
				}
			}
		})
	}
}

func TestFavoritesAreLocalAndAtomic(t *testing.T) {
	dir := t.TempDir()
	list, err := LoadFavorites(dir)
	if err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
	a := Favorite{docs, "开发"}
	list, err = WithFavorite(list, a)
	if err != nil {
		t.Fatal(err)
	}
	changed := a
	changed.Expected = "REJECT"
	changed.Query.Host = "Docs.Example.Org."
	next, err := WithFavorite(list, changed)
	if err != nil || len(next) != 1 || list[0] != a || next[0].Expected != "REJECT" {
		t.Fatal(next, err)
	}
	udp := a
	udp.Query.Network = "udp"
	next, err = WithFavorite(next, udp)
	if err != nil || len(next) != 2 {
		t.Fatal(next, err)
	}
	if err = SaveFavorites(dir, list); err != nil {
		t.Fatal(err)
	}
	if err = SaveFavorites(dir, next); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]Favorite{{{docs, ""}}, {{Query{Host: "https://private.example/path"}, "DIRECT"}}, {a, a}} {
		if err = SaveFavorites(dir, bad); err == nil {
			t.Fatal("accepted invalid favorites")
		}
	}
	got, err := LoadFavorites(dir)
	if err != nil || !slices.Equal(got, next) {
		t.Fatal(got, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != favoritesFile {
		t.Fatal("unexpected files", entries, err)
	}
	if err = os.WriteFile(filepath.Join(dir, favoritesFile), []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = LoadFavorites(dir); err == nil {
		t.Fatal("corrupt preferences lost")
	}
	if err = SaveFavorites("", next); err == nil {
		t.Fatal("must not write into CWD")
	}
}
