package configsync

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestPreflightReportsInventoriesAndExternalReferences(t *testing.T) {
	raw := []byte(`mixed-port: 7890
interface-name: host-wifi
tun: {device: custom-tun}
proxy-providers:
  corp:
    type: http
    url: https://provider.example/private-subscription
    path: C:/private-location/nodes.yaml
proxies:
  - {name: vpn, type: atrust, password: upstream-password, port: 443}
proxy-groups:
  - {name: Work, type: select, proxies: [vpn], use: [unavailable]}
rules:
  - RULE-SET,unavailable,Work
  - MATCH,missing
`)
	findings, err := Preflight(raw, Environment{Paths: map[string]bool{}, BusyPorts: map[int]bool{7890: true, 443: true},
		Interfaces: map[string]bool{}, Plugins: map[string]bool{}, KernelVersion: "v1", SourceKernel: "v2"})
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, f := range findings {
		counts[f.Category]++
	}
	for _, name := range []string{"网卡", "本机路径", "插件", "内核版本", "监听端口", "外部资源", "依赖"} {
		if counts[name] == 0 {
			t.Errorf("missing %s: %+v", name, findings)
		}
	}
	if counts["依赖"] != 3 || counts["监听端口"] != 1 {
		t.Errorf("incorrect references or remote server port treated as local %+v", findings)
	}
	for _, secret := range []string{"private-location", "private-subscription", "upstream-password"} {
		if strings.Contains(fmt.Sprint(findings), secret) {
			t.Errorf("sensitive information disclosed in preflight")
		}
	}
}

func TestPreviewRechecksSelectedDependencies(t *testing.T) {
	base := "proxy-groups: []\n" + ruleDoc(last)
	up := "proxy-groups: [{name: Work, type: select, proxies: [DIRECT]}]\n" + ruleDoc("DOMAIN,docs.example.org,Work", last)
	p := planFor(t, base, base, up, "")
	var ruleID int
	for _, c := range p.Changes {
		if strings.HasPrefix(c.Path, "rules /") {
			ruleID = c.ID
		}
	}
	v, err := p.Preview([]byte(base), []int{ruleID}, Environment{})
	if err != nil || !v.Blocked() {
		t.Fatalf("partial acceptance left a dangling reference %+v, %v", v, err)
	}
	v, err = p.Preview([]byte(base), changeIDs(p), Environment{})
	if err != nil || v.Blocked() {
		t.Fatalf("resolved dependency rejected %+v %v", v, err)
	}
	if !bytes.Contains(v.Raw, []byte("name: Work")) {
		t.Fatal("group missing")
	}
}

func TestDomainFirstMatchPredictions(t *testing.T) {
	groups := "proxy-groups: [{name: 开发, type: select, proxies: [DIRECT]}]\n"
	base := groups + ruleDoc(suffix, docs, last)
	up := groups + ruleDoc(docs, suffix, last)
	p := planFor(t, base, base, up, "rules")
	v, err := p.Preview([]byte(base), changeIDs(p), Environment{Samples: []string{"assets.example.org", "docs.example.org"}})
	if err != nil || v.Blocked() || len(v.Impacts) != 1 {
		t.Fatalf("impact %+v, %v", v, err)
	}
	want := Impact{Target: "docs.example.org", Before: "DIRECT", After: "开发", From: 1, To: 1}
	if v.Impacts[0] != want {
		t.Fatalf("got %+v want %+v", v.Impacts[0], want)
	}
	prefix := "PROCESS-NAME,browser.exe,DIRECT"
	base = groups + ruleDoc(prefix, suffix, docs, last)
	up = groups + ruleDoc(prefix, docs, suffix, last)
	p = planFor(t, base, base, up, "rules")
	v, err = p.Preview([]byte(base), changeIDs(p), Environment{})
	if err != nil || len(v.Impacts) == 0 || !v.Impacts[0].Uncertain {
		t.Fatal("missing process data should be marked uncertain")
	}
}

func TestCyclesPortRangesAndMalformedYAML(t *testing.T) {
	raw := []byte("mixed-port: 65536\nproxy-groups: [{name: A, proxies: [B]}, {name: B, proxies: [A]}]\n")
	f, err := Preflight(raw, Environment{})
	if err != nil || len(f) != 3 || !f[1].Blocking || !f[2].Blocking {
		t.Errorf("preflight %+v, %v", f, err)
	}
	for _, bad := range []string{"rules: not-a-list", "proxy-groups: {}", "proxy-providers: []", "rule-providers: abc"} {
		if _, err := Preflight([]byte(bad), Environment{}); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestConflictingOrderAndMovedBlocks(t *testing.T) {
	base := ruleDoc(npm, figma, docs)
	local := ruleDoc(figma, npm, docs)
	up := ruleDoc(npm, docs, figma)
	p := planFor(t, base, local, up, "rules")
	if len(changeIDs(p, Conflict)) == 0 || len(changeIDs(p, Move)) != 0 {
		t.Fatalf("merged reversed anchors %+v", p.Changes)
	}
	first := []string{npm, figma, suffix, "DOMAIN,other.test,A", docs, last}
	reordered := append(slices.Clone(first[3:]), first[:3]...)
	base = ruleDoc(first...)
	p = planFor(t, base, base, ruleDoc(reordered...), "rules")
	if len(changeIDs(p, Move)) != 3 || !slices.Equal(rulesOf(t, merge(t, p)), reordered) {
		t.Fatalf("moved block %+v", p.Changes)
	}
	partial, err := p.Candidate([]byte(base), []int{changeIDs(p, Move)[1]})
	if err != nil {
		t.Fatal(err)
	}
	p = planFor(t, base, string(partial), ruleDoc(reordered...), "rules")
	if len(changeIDs(p, Aligned)) != 1 || !slices.Equal(rulesOf(t, merge(t, p)), reordered) {
		t.Fatalf("partial move lost position %+v", p.Changes)
	}
	reversed := slices.Clone(reordered)
	slices.Reverse(reversed[:3])
	p = planFor(t, base, ruleDoc(reversed...), ruleDoc(reordered...), "rules")
	if len(changeIDs(p, Conflict)) == 0 || len(changeIDs(p, Move)) > 0 {
		t.Fatalf("reversed block marked aligned %+v", p.Changes)
	}
}
