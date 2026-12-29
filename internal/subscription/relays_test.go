package subscription

import (
	"strings"
	"testing"
)

func TestSourceScopedRelayAndStableApproval(t *testing.T) {
	current := `proxies:
  - {name: hub, type: direct} # 手写
rules: ["MATCH,DIRECT"]
`
	remote := local(`proxies:
  - {name: hub, type: ss, server: a, port: 80}
  - {name: client, type: ss, server: b, port: 80, dialer-proxy: hub, ws-opts: {headers: {proxy: unchanged}}}
`)
	b := prepare(t, remote)
	conflict := plan(t, b, current, nil, PlanOptions{})
	if len(conflict.Conflicts) != 1 {
		t.Fatal("missing collision")
	}
	resolved := plan(t, b, current, nil, PlanOptions{Decisions: map[string]Decision{conflict.Conflicts[0].ID: {Rename, "other"}}})
	if !strings.Contains(string(resolved.Raw), "dialer-proxy: other") || !strings.Contains(string(resolved.Raw), "proxy: unchanged") {
		t.Fatalf("relay crossed sources: %s", resolved.Raw)
	}
	again := plan(t, b, string(resolved.Raw), resolved.Links, PlanOptions{})
	if len(again.Conflicts) > 0 || len(again.Changes) > 0 || string(again.Raw) != string(resolved.Raw) {
		t.Fatalf("unstable provenance: %+v", again)
	}
}

func TestPreserveFallbackPriorityWhenRetargeting(t *testing.T) {
	current := strings.Replace(complete, "[A, B]", "[A, DIRECT, 'B']", 1)
	first := plan(t, prepare(t, local(current)), "", nil, PlanOptions{})
	incoming := prepare(t, local("proxies: [{name: B, type: ss, server: b, port: 443, password: \"b\"}]"))
	conflict := plan(t, incoming, current, first.Links, PlanOptions{})
	p := plan(t, incoming, current, first.Links, PlanOptions{Decisions: map[string]Decision{conflict.Conflicts[0].ID: {Retarget, "B"}}})
	if !strings.Contains(string(p.Raw), "['B', DIRECT] # 默认") {
		t.Fatalf("DIRECT became first or quotes changed: %s", p.Raw)
	}
}

func TestNoSilentReuseOfMissingForeignNode(t *testing.T) {
	first := plan(t, prepare(t, local(complete)), "", nil, PlanOptions{})
	other := local("proxies: [{name: A, type: direct}]")
	other.ID = "other"
	p := plan(t, prepare(t, other), "proxies: []\n", first.Links, PlanOptions{})
	if len(p.Conflicts) != 1 || p.Conflicts[0].Other != "a" {
		t.Fatal("claimed a missing node from another source")
	}
}

func TestReferencesOnlyInDefinedFields(t *testing.T) {
	current := `proxies:
  - {name: hub, type: ss, server: a, port: 443}
  - {name: relay, type: ss, server: b, port: 443, dialer-proxy: hub, ws-opts: {headers: {proxy: hub}}}
dns:
  nameserver: ['https://dns.invalid/query#hub&h3=true']
  unknown: 'leave#hub'
proxy-providers:
  my: {type: http, proxy: hub, url: 'https://sub.invalid/'}
listeners:
  - {name: port, type: http, port: 12345, proxy: hub}
rules:
  - IP-CIDR,10.0.0.0/8,hub,no-resolve
`
	source := local(current)
	source.Pipeline = "rename ^hub$ => replacement"
	p := plan(t, prepare(t, source), "", nil, PlanOptions{})
	for _, s := range []string{"proxy: hub}}", "leave#hub", "#replacement&h3=true", `proxy: "replacement"`, "10.0.0.0/8,replacement,no-resolve"} {
		if !strings.Contains(string(p.Raw), s) {
			t.Fatalf("missing %q in %s", s, p.Raw)
		}
	}
}
