package client

import (
	"testing"
	"time"

	"nelan/internal/mihomo"
	"nelan/internal/profile"
	"nelan/internal/traffic"
)

func parse(t *testing.T, raw string) *profile.Document {
	t.Helper()
	d, err := profile.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

const local = "mixed-port: 7890\nproxy-groups:\n  - name: Test\n    type: select\n    proxies: [DIRECT, REJECT]\nrules:\n  - DOMAIN-SUFFIX,example.test,Test\n  - MATCH,DIRECT\n"

func TestEvidenceNeverInfersNodeFromDialWarning(t *testing.T) {
	now := time.Now()
	d := parse(t, local)
	var h traffic.History
	h.Change(now, d.Version)
	s := mihomo.Snapshot{At: now, Failures: []mihomo.Failure{{ID: "f", Host: "site.example.test", Rule: "DomainSuffix", RulePayload: "example.test", Proxy: "Test", Reason: "连接超时", At: now}}}
	h.Observe(Frame(s))
	r := h.Snapshot().Records[0]
	x := NewIndex(d)
	if r.Node() != "" || r.Group() != "" || r.State != traffic.Failed || !r.Touches("Test") {
		t.Fatal(r)
	}
	if loc, ok := x.Location(d, r, "rule"); !ok || loc.Line != 7 || !x.Related(r, loc) {
		t.Fatal(loc, ok)
	}
	if _, ok := x.Location(d, r, "node"); ok {
		t.Fatal("inferred an actual node from a group")
	}
	r.Version = "elsewhere"
	if _, ok := x.Match(r); ok {
		t.Fatal("attributed to another revision")
	}
}

func TestReverseLookupRejectsAmbiguousOrStaleRule(t *testing.T) {
	d := parse(t, local+"  - DOMAIN-SUFFIX,example.test,Test\n")
	x := NewIndex(d)
	r := traffic.Record{Version: d.Version, Rule: "DomainSuffix", Payload: "example.test", Chain: []string{"DIRECT", "Test"}}
	if _, ok := x.Match(r); ok {
		t.Fatal("ambiguous duplicate")
	}
	if !x.Related(r, d.Groups[0].Members[0].Location) || x.Related(r, d.Groups[0].Members[1].Location) {
		t.Fatal("member lookup")
	}
	if !x.Related(r, d.Groups[0].Location) {
		t.Fatal("group lookup")
	}
	r.Rule = "Match"
	r.Payload = ""
	if a, ok := x.Match(r); !ok || a.Line != 8 {
		t.Fatal("catch-all", a)
	}
}
