package configsync

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

func planFor(t *testing.T, baseline, local, upstream, module string) *Plan {
	t.Helper()
	var base []byte
	if baseline != "" {
		base = []byte(baseline)
	}
	p, err := Compare(base, []byte(local), []byte(upstream), module)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func changeIDs(p *Plan, kinds ...Kind) []int {
	var ids []int
	for _, c := range p.Changes {
		if len(kinds) == 0 && c.Selectable() || slices.Contains(kinds, c.Kind) {
			ids = append(ids, c.ID)
		}
	}
	return ids
}

func merge(t *testing.T, p *Plan, kinds ...Kind) []byte {
	t.Helper()
	out, err := p.Candidate(p.localRaw, changeIDs(p, kinds...))
	if err != nil {
		t.Fatalf("candidate: %v, changes: %+v", err, p.Changes)
	}
	return out
}

func rulesOf(t *testing.T, raw []byte) []string {
	t.Helper()
	n, err := parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, item := range field(n, "rules").Content {
		out = append(out, item.Value)
	}
	return out
}

func ruleDoc(rules ...string) string {
	if len(rules) == 0 {
		return "rules: []\n"
	}
	return "rules:\n  - " + strings.Join(rules, "\n  - ") + "\n"
}

const (
	npm    = "DOMAIN-SUFFIX,npmjs.org,开发"
	figma  = "DOMAIN-SUFFIX,figma.com,国际"
	suffix = "DOMAIN-SUFFIX,example.org,DIRECT"
	docs   = "DOMAIN,docs.example.org,开发"
	last   = "MATCH,DIRECT"
)

func TestRulesOnlyPartialSelectionAndAligned(t *testing.T) {
	base := ruleDoc(npm, figma, suffix, docs, last)
	const prefix = "# local comment\r\nproxies:   [ {name: local, password: 'do-not-show'} ]\r\n"
	const tail = "# keep this exact formatting\r\nother:  'one'  # note\r\n"
	local := prefix + strings.ReplaceAll(strings.ReplaceAll(base, docs, docs+" # keep me"), "\n", "\r\n") + tail
	remote := "proxies: []\n" + ruleDoc("DOMAIN-SUFFIX,npmjs.org,国际", "DOMAIN-SUFFIX,figma.com,DIRECT", docs, suffix, last)
	p := planFor(t, base, local, remote, "rules")
	if len(p.Changes) != 3 || len(changeIDs(p, Modify)) != 2 || len(changeIDs(p, Move)) != 1 {
		t.Fatalf("changes %+v", p.Changes)
	}
	m := p.Changes[changeIDs(p, Move)[0]-1]
	if m.Line != 7 || m.From != 4 || m.BeforeIndex != 3 || m.To != 3 {
		t.Fatalf("bad move %+v", m)
	}
	if _, err := p.Candidate(p.localRaw, nil); err == nil {
		t.Fatal("empty selection accepted")
	}
	if _, err := p.Candidate([]byte(local+"# edit"), []int{m.ID}); err == nil {
		t.Fatal("stale local accepted")
	}
	out := merge(t, p, Move)
	if !bytes.HasPrefix(out, []byte(prefix)) || !bytes.HasSuffix(out, []byte(tail)) || !bytes.Contains(out, []byte(docs+" # keep me")) {
		t.Fatalf("unrelated text changed:\n%s", out)
	}
	if got := rulesOf(t, out); !slices.Equal(got, []string{npm, figma, docs, suffix, last}) {
		t.Fatalf("selected more than the move: %v", got)
	}
	again := planFor(t, base, string(out), remote, "rules")
	if len(changeIDs(again, Aligned)) != 1 || len(changeIDs(again)) != 2 {
		t.Fatalf("recompare %+v", again.Changes)
	}
}

func TestManualBaselineRetainsUnmatchedLocal(t *testing.T) {
	const own = "DOMAIN,local.test,LOCAL"
	local := "mixed-port: 9000\n" + ruleDoc(own, docs, last)
	remote := "mixed-port: 9001\n" + ruleDoc("DOMAIN,docs.example.org,DIRECT", suffix, last)
	p := planFor(t, "", local, remote, "rules")
	if !p.NeedsBaseline {
		t.Fatal("implicit baseline")
	}
	if _, err := p.Candidate([]byte(local), changeIDs(p)); err == nil {
		t.Fatal("provisional mapping accepted")
	}
	base, err := p.Correspondence()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(base, []byte(own)) || bytes.Contains(base, []byte("mixed-port")) {
		t.Fatalf("baseline leaked unrelated items %s", base)
	}
	p = planFor(t, string(base), local, remote, "rules")
	if len(changeIDs(p, Local)) != 1 || len(changeIDs(p, Modify)) != 1 || len(changeIDs(p, Add)) != 1 {
		t.Fatalf("alignment %+v", p.Changes)
	}
	out := merge(t, p)
	if !bytes.Contains(out, []byte(own)) || !bytes.Contains(out, []byte("mixed-port: 9000")) || !slices.Equal(rulesOf(t, out), []string{own, "DOMAIN,docs.example.org,DIRECT", suffix, last}) {
		t.Fatalf("candidate %s", out)
	}
}

func TestConcurrentEditDeleteAndLocalChanges(t *testing.T) {
	base := ruleDoc(npm, figma, suffix, docs, last)
	local := ruleDoc("DOMAIN-SUFFIX,npmjs.org,LOCAL", figma, "DOMAIN-SUFFIX,example.org,LOCAL", last)
	remote := ruleDoc("DOMAIN-SUFFIX,npmjs.org,UPSTREAM", "DOMAIN,docs.example.org,UPSTREAM", last)
	p := planFor(t, base, local, remote, "rules")
	if len(changeIDs(p, Conflict)) != 3 || len(changeIDs(p, Delete)) != 1 {
		t.Fatalf("conflicts %+v", p.Changes)
	}
	if _, err := p.Candidate([]byte(local), changeIDs(p, Conflict)); err == nil {
		t.Fatal("conflict allowed")
	}
	got := rulesOf(t, merge(t, p))
	if !slices.Equal(got, []string{"DOMAIN-SUFFIX,npmjs.org,LOCAL", "DOMAIN-SUFFIX,example.org,LOCAL", last}) {
		t.Fatalf("lost local data: %v", got)
	}
}

func TestWholeDocumentAndNamedGroup(t *testing.T) {
	base := "mixed-port: 7000\nproxy-groups:\n  - {name: A, type: select, proxies: [X, Y]}\n  - {name: B, type: select, proxies: [X]}\nrule-providers:\n  news: {type: http, url: 'https://example.test/secret-url'}\n"
	local := strings.Replace(base, "[X, Y]", "[X, mine, Y]", 1) + "custom: 'local'\n"
	remote := "mixed-port: 7001\nproxy-groups:\n  - {name: A, type: select, proxies: [Y, X, Z]}\n  - {name: B, type: select, proxies: [Y]}\nrule-providers:\n  news: {type: http, url: 'https://example.test/different-url'}\n"
	p := planFor(t, base, local, remote, GroupModule("A"))
	out := merge(t, p)
	if !bytes.Contains(out, []byte("[Y, X, mine, Z]")) || !bytes.Contains(out, []byte("proxies: [X]")) || !bytes.Contains(out, []byte("mixed-port: 7000")) || !bytes.Contains(out, []byte("secret-url")) {
		t.Fatalf("group change %s", out)
	}
	p = planFor(t, base, local, remote, "")
	if strings.Contains(fmt.Sprint(p.Changes), "secret-url") || strings.Contains(fmt.Sprint(p.Changes), "different-url") {
		t.Fatal("secret in preview")
	}
	out = merge(t, p)
	for _, want := range []string{"mixed-port: 7001", "custom: 'local'", "different-url", "[Y, X, mine, Z]", "proxies: [Y]"} {
		if !bytes.Contains(out, []byte(want)) {
			t.Errorf("missing %s:\n%s", want, out)
		}
	}
}

func TestDuplicateNamesAndUnsupportedRulesDoNotMerge(t *testing.T) {
	base := "proxies: [{name: a, password: x}]\n"
	remote := "proxies: [{name: a, password: y}, {name: a, password: z}]\n"
	p := planFor(t, base, base, remote, "proxies")
	if len(changeIDs(p, Conflict)) == 0 || len(changeIDs(p)) != 0 {
		t.Fatalf("ambiguous names %+v", p.Changes)
	}
	p = planFor(t, ruleDoc(last), ruleDoc(last), ruleDoc("AND,((NETWORK,TCP),(DST-PORT,443)),A", last), "rules")
	if len(changeIDs(p, Conflict)) == 0 || len(changeIDs(p)) != 0 {
		t.Fatalf("unsupported rule implemented %+v", p.Changes)
	}
}

func TestDuplicateRuleAndBlockReorders(t *testing.T) {
	samePredicate := "DOMAIN,docs.example.org,DIRECT"
	for _, pair := range [][2][]string{
		{{docs, docs, npm, figma, last}, {npm, figma, docs, docs, last}},
		{{npm, docs, docs, figma, last}, {docs, npm, figma, docs, docs, last}},
		{{docs, samePredicate, npm, docs, last}, {samePredicate, npm, docs, docs, last}},
		{{npm, figma, suffix, docs, last}, {docs, npm, last, figma, suffix}},
	} {
		base := ruleDoc(pair[0]...)
		p := planFor(t, base, base, ruleDoc(pair[1]...), "rules")
		if got := rulesOf(t, merge(t, p)); !slices.Equal(got, pair[1]) {
			t.Errorf("got %v want %v, changes %+v", got, pair[1], p.Changes)
		}
	}
}

func TestOrderRoundTripWithRepeatedRules(t *testing.T) {
	// An unchanged local side and full selection must reproduce the upstream
	// sequence, even for repeated entries, additions and deletes.
	rng := rand.New(rand.NewPCG(23, 42))
	items := []string{npm, figma, suffix, docs, last}
	generate := func() []string {
		out := make([]string, rng.IntN(18))
		for i := range out {
			out[i] = items[rng.IntN(len(items))]
		}
		return out
	}
	for range 300 {
		before, after := generate(), generate()
		if slices.Equal(before, after) {
			continue
		}
		base := ruleDoc(before...)
		p := planFor(t, base, base, ruleDoc(after...), "rules")
		if got := rulesOf(t, merge(t, p)); !slices.Equal(got, after) {
			t.Fatalf("before %v\nwant %v\ngot %v\nchanges %+v", before, after, got, p.Changes)
		}
	}
}

func TestOfflineExampleRequiresUniqueUnmodifiedRules(t *testing.T) {
	const groups = "proxy-groups: [{name: 开发, type: select, proxies: [DIRECT]}, {name: 国际, type: select, proxies: [DIRECT]}]\n"
	original := groups + ruleDoc("DOMAIN,local.test,DIRECT", npm, figma, "DOMAIN,other.test,国际", suffix, docs, last)
	p, err := ExampleRules([]byte(original))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Changes) != 3 || len(changeIDs(p, Move)) != 1 || len(changeIDs(p, Modify)) != 2 {
		t.Fatalf("example %+v", p.Changes)
	}
	out := merge(t, p, Move)
	again, err := ExampleRules(out)
	if err != nil || len(changeIDs(again, Aligned)) != 1 || len(changeIDs(again)) != 2 {
		t.Fatalf("aligned example: %+v %v", again, err)
	}
	// An edited policy, duplicate predicate and nonadjacent pair require
	// independent manual review. None may be silently "fixed".
	edited := groups + ruleDoc("DOMAIN-SUFFIX,npmjs.org,DIRECT", figma, figma, suffix, "DOMAIN,custom.test,DIRECT", docs, last)
	p, err = ExampleRules([]byte(edited))
	if err != nil || len(changeIDs(p)) != 0 || len(changeIDs(p, Conflict)) != 3 {
		t.Fatalf("untrusted example: %+v %v", p, err)
	}
}
