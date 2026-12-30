package profile

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func dependencyNodeAt(t *testing.T, g *DependencyGraph, path string) DependencyNode {
	t.Helper()
	for _, n := range g.Nodes {
		if n.Path == path {
			return n
		}
	}
	t.Fatalf("no dependency object at %q", path)
	return DependencyNode{}
}

func TestDependencyGraphReferencesAndPrivacy(t *testing.T) {
	const raw = `secret: &private sensitive-alias
proxies:
  - {name: Client, type: http, server: sensitive-address, dialer-proxy: Hop}
  - {name: Hop, type: direct}
  - {name: *private, type: direct}
proxy-groups:
  - {name: Work, type: fallback, proxies: [Client, Client, DIRECT], use: [same.feed], empty-fallback: Hop}
  - {name: GLOBAL, type: select, proxies: [Work]}
proxy-providers:
  same.feed: {type: http, url: 'https://sensitive-feed', proxy: Hop, override: {dialer-proxy: Client}}
  'https://sensitive-provider': {type: file, path: /sensitive-file}
rule-providers:
  same.feed: {type: file, path: /sensitive-rules}
sub-rules:
  same.feed: ['DOMAIN,sensitive-condition,Work']
rules:
  - SUB-RULE,(RULE-SET,same.feed),same.feed
  - AND,((NETWORK,tcp),(RULE-SET,same.feed)),GLOBAL
  - MATCH,DIRECT
dns:
  enable: true
  respect-rules: true
  nameserver: ['https://sensitive-address/query?sensitive-param#h3=true&%57ork', '192.0.2.53#RULES']
  proxy-server-nameserver: ['192.0.2.54']
  nameserver-policy:
    'rule-set:same.feed': ['tls://sensitive-address#Hop', 'system']
    'sensitive-host': 'https://sensitive-address#h3=true'
  fake-ip-filter-mode: rule
  fake-ip-filter: ['RULE-SET,same.feed,fake-ip']
listeners: [{type: http, proxy: Work}]
tunnels: ['tcp,127.0.0.1:1,sensitive-host:2', 'udp,127.0.0.1:1,sensitive-host:2,Client']
`
	d := mustParse(t, raw)
	g := d.DependencyGraph(t.Context())
	for i, n := range g.Nodes {
		if n.Kind != "builtin" {
			if got, ok := d.Locate(n.Path); !ok || n.Location != got {
				t.Fatalf("object %d definition lost its version or position", i)
			}
		}
	}
	for i, e := range g.Links {
		if loc, ok := d.Locate(e.Path); !ok || e.Location != loc || e.To < 0 || e.Problem != "" || e.Cycle ||
			!slices.Contains(g.Nodes[e.From].Out, i) || !slices.Contains(g.Nodes[e.To].In, i) {
			t.Fatalf("bad reference %d at %s: %q", i, e.Path, e.Problem)
		}
	}
	for path, want := range map[string]string{
		"proxy-groups[0]": "Client,Client,DIRECT,same.feed,Hop",
		"proxies[0]":      "Hop", `proxy-providers["same.feed"]`: "Hop,Client",
		"rules[0]": "same.feed,same.feed", "rules[1]": "GLOBAL,same.feed",
		`sub-rules["same.feed"][0]`: "Work", "dns.nameserver[0]": "Work", "dns.nameserver[1]": "主规则",
		`dns.nameserver-policy["rule-set:same.feed"][0]`: "Hop", "dns.nameserver-policy.sensitive-host": "",
		"listeners[0]": "Work", "tunnels[1]": "Client",
	} {
		n := dependencyNodeAt(t, g, path)
		var targets []string
		for _, id := range n.Out {
			targets = append(targets, g.Nodes[g.Links[id].To].Name)
		}
		if got := strings.Join(targets, ","); got != want {
			t.Errorf("%s targets %q, want %q", path, got, want)
		}
	}
	work := g.Nodes[0]
	for i, m := range d.Groups[0].Members {
		if edge := g.Links[work.Out[i]]; edge.Location != m.Location || edge.Position != i+1 {
			t.Errorf("lost occurrence %d", i)
		}
	}
	rule := dependencyNodeAt(t, g, "rules[0]")
	if g.Nodes[g.Links[rule.Out[0]].To].Kind != "sub-rules" || g.Nodes[g.Links[rule.Out[1]].To].Kind != "rule-providers" ||
		g.Nodes[g.Links[work.Out[3]].To].Kind != "proxy-providers" || g.Nodes[g.Links[dependencyNodeAt(t, g, "rules[1]").Out[0]].To].Path != "proxy-groups[1]" {
		t.Fatal("mixed namespaces, or custom GLOBAL replaced by a builtin")
	}
	display, err := json.Marshal(g)
	if err != nil || strings.Contains(string(display), "sensitive-") || string(d.Raw) != raw {
		t.Fatal("private data in projection or changed document", err)
	}
}

func TestDependencyGraphAdditionalChecksOnAcceptedDocument(t *testing.T) {
	d := mustParse(t, `proxies: [{name: A, type: http, dialer-proxy: Route}]
proxy-groups:
  - {name: Route, type: select, include-all-proxies: true}
  - {name: Filtered, type: select, include-all: true, filter: 'other'}
  - {name: Backup, type: fallback, use: [local], empty-fallback: Route}
proxy-providers:
  local: {type: inline, payload: [{name: A, type: direct, dialer-proxy: Backup}]}
  missing: {type: http, dialer-proxy: absent}
  overridden: {type: inline, dialer-proxy: absent, override: {dialer-proxy: DIRECT}, payload: [{name: B, type: http, dialer-proxy: absent}]}
tunnels: [{proxy: absent}]
dns: {respect-rules: true, nameserver: ['https://example.invalid#sensitive-interface']}
rules: ['MATCH,Route']
`)
	g := d.DependencyGraph(t.Context())
	var loops, broken, unsure []string
	for _, r := range g.Links {
		switch {
		case r.Cycle:
			loops = append(loops, r.Path)
		case strings.Contains(r.Problem, "失效引用"):
			broken = append(broken, r.Path)
		case r.Problem != "":
			unsure = append(unsure, r.Path)
		}
	}
	slices.Sort(loops)
	slices.Sort(broken)
	slices.Sort(unsure)
	if !slices.Equal(loops, []string{
		"proxies[0]", "proxies[0].dialer-proxy", "proxy-groups[0].include-all-proxies", "proxy-groups[2].use[0]",
		"proxy-providers.local.payload[0]", "proxy-providers.local.payload[0].dialer-proxy",
	}) || !slices.Equal(broken, []string{"proxy-groups[2].empty-fallback", "proxy-providers.missing.dialer-proxy", "tunnels[0].proxy"}) ||
		!slices.Equal(unsure, []string{"dns.nameserver[0]", "dns.respect-rules"}) {
		t.Fatalf("cycles=%v broken=%v uncertain=%v", loops, broken, unsure)
	}
	if filtered := g.Nodes[1]; len(filtered.Out) != 1 || g.Links[filtered.Out[0]].To != -1 {
		t.Fatal("invented members for a filtered group")
	}
}

func TestDependencyGraphOnlyFollowsDeclaredRoutes(t *testing.T) {
	d := mustParse(t, `proxies: [{name: Mesh, type: tailscale}]
proxy-providers: {local: {type: file, path: ./local, proxy: Group}}
proxy-groups: [{name: Group, type: select, use: [local]}]
dns:
  nameserver: ['system://#Group', 'dhcp://system#Group', 'rcode://refused#Group', 'future://unknown#Group', 'ts://Mesh#Group', 'et://missing']
  nameserver-policy:
    'sensitive-host': ['https://example.invalid#h3=true&Group', 'system']
`)
	g := d.DependencyGraph(t.Context())
	for _, e := range g.Links {
		if e.Cycle {
			t.Fatal("invented a download loop through a file provider")
		}
	}
	for _, path := range []string{"proxy-providers.local", "dns.nameserver[0]", "dns.nameserver[1]", "dns.nameserver[2]", "dns.nameserver[3]"} {
		if len(dependencyNodeAt(t, g, path).Out) != 0 {
			t.Errorf("unexpected route at %s", path)
		}
	}
	for path, want := range map[string]string{"dns.nameserver[4]": "Mesh", "dns.nameserver-policy.sensitive-host[0]": "Group"} {
		n := dependencyNodeAt(t, g, path)
		if len(n.Out) != 1 || g.Nodes[g.Links[n.Out[0]].To].Name != want {
			t.Errorf("wrong route at %s", path)
		}
	}
	overlay := dependencyNodeAt(t, g, "dns.nameserver[5]")
	if len(overlay.Out) != 1 || !strings.Contains(g.Links[overlay.Out[0]].Problem, "失效引用") {
		t.Error("missing overlay node was attributed to an interface")
	}
}

func TestDependencyGraphLargeInputs(t *testing.T) {
	const size = 2500
	var raw strings.Builder
	raw.WriteString("proxies:\n")
	for i := range size {
		fmt.Fprintf(&raw, "- {name: n%d, type: http, dialer-proxy: n%d}\n", i, i+1)
	}
	fmt.Fprintf(&raw, "- {name: n%d, type: direct}\nproxy-groups:\n", size)
	for i := range size {
		fmt.Fprintf(&raw, "- {name: g%d, type: select, include-all: true}\n", i)
	}
	raw.WriteString("rules:\n")
	for range size {
		raw.WriteString("- MATCH,g0\n")
	}
	d := mustParse(t, raw.String())
	g := d.DependencyGraph(t.Context())
	if len(g.Nodes) != 3*size+2 || len(g.Links) != 4*size+1 || len(g.Nodes[0].In) != size {
		t.Fatalf("expected a shared collection and distinct repeated rules, got %d nodes, %d links", len(g.Nodes), len(g.Links))
	}
	for _, r := range g.Links {
		if r.Cycle || r.Problem != "" {
			t.Fatal("acyclic chain reported as broken")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if d.DependencyGraph(ctx) != nil || (*Document)(nil).DependencyGraph(t.Context()) != nil {
		t.Fatal("stale or absent document produced a graph")
	}
}
