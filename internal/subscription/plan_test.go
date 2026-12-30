package subscription

import (
	"slices"
	"strings"
	"testing"
)

const complete = `# 成员顺序有意义
mixed-port: 9090
proxies:
  - {name: A, type: ss, server: a, port: 443, password: "a"} # 第一项
  - {name: B, type: ss, server: b, port: 443, password: "b"}
proxy-groups:
  - name: G
    type: fallback
    proxies: [A, B] # 默认
rules:
  - DOMAIN,foo,A,no-resolve
  - MATCH,G
dns: {enable: true}
unknown: {z: 1, a: 2}
`

func prepare(t *testing.T, sources ...Source) *Batch {
	t.Helper()
	b, err := Prepare(t.Context(), sources, nil)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func plan(t *testing.T, b *Batch, current string, links []Link, opt PlanOptions) *Proposal {
	t.Helper()
	p, err := b.Plan([]byte(current), links, opt)
	if err != nil {
		t.Fatal(err)
	}
	if (len(p.Raw) > 0) == (len(p.Conflicts) > 0) {
		t.Fatalf("invalid proposal %+v", p)
	}
	return p
}

func nodeNames(t *testing.T, p *Proposal) []string {
	t.Helper()
	root := mustDoc(t, string(p.Raw))
	var names []string
	for _, n := range value(root, "proxies").Content {
		names = append(names, field(n, "name"))
	}
	return names
}

func TestInitializeAndRefreshOneYAML(t *testing.T) {
	full := prepare(t, local(complete))
	first := plan(t, full, "", nil, PlanOptions{})
	if first.Mode != Initialize || string(first.Raw) != complete || len(first.Links) != 2 {
		t.Fatalf("initial import changed data: %s %+v", first.Raw, first.Conflicts)
	}
	upstream := strings.NewReplacer(`password: "a"`, `password: "new"`, "9090", "1080", "fallback", "select", "enable: true", "enable: false", "DOMAIN,foo", "DOMAIN,changed").Replace(complete)
	updated := plan(t, prepare(t, local(upstream)), complete, first.Links, PlanOptions{})
	want := strings.Replace(complete, `password: "a"`, `password: "new"`, 1)
	if string(updated.Raw) != want || len(updated.Changes) != 1 || updated.Changes[0].From != 1 || updated.Changes[0].To != 1 || len(updated.Changes[0].References) != 2 {
		t.Fatalf("wrong update: %s %+v", updated.Raw, updated)
	}
	roundtrip := plan(t, prepare(t, local(upstream)), want, updated.Links, PlanOptions{})
	if len(roundtrip.Changes) != 0 || string(roundtrip.Raw) != want {
		t.Error("refresh was not idempotent")
	}
}

func TestTemplatePortOnlySeedsNewDocuments(t *testing.T) {
	b := prepare(t, local(complete))
	opts := PlanOptions{NodesOnly: true, TemplatePort: 12347}
	created := plan(t, b, "", nil, opts)
	if !strings.Contains(string(created.Raw), "mixed-port: 12347") || !strings.Contains(strings.Join(created.Notes, " "), "混合端口 12347") {
		t.Fatal("preview and template disagree")
	}
	opts.TemplatePort = 23458
	updated := plan(t, b, string(created.Raw), created.Links, opts)
	if string(updated.Raw) != string(created.Raw) {
		t.Fatalf("refresh overwrote confirmed port %s", updated.Raw)
	}
	opts.NodesOnly = false
	full := plan(t, b, "", nil, opts)
	if string(full.Raw) != complete {
		t.Fatal("port preference overwrote original full configuration")
	}
}

func TestTemplateAndVerifiedConstraints(t *testing.T) {
	b := prepare(t, local(complete))
	p := plan(t, b, "", nil, PlanOptions{NodesOnly: true})
	if p.Mode != Template || !strings.Contains(string(p.Raw), "MATCH,代理") || !strings.Contains(string(p.Raw), TestURL) || strings.Contains(string(p.Raw), "unknown:") {
		t.Fatalf("unexpected template %s", p.Raw)
	}
	policy := Policy{Region: "JP", Carrier: "ISP"}
	if _, err := b.Plan(nil, nil, PlanOptions{NodesOnly: true, Template: policy}); err == nil {
		t.Fatal("unknown facts were used")
	}
	opt := PlanOptions{NodesOnly: true, Template: policy, Verified: map[string]Facts{b.Routes()[1].ID: {"JP", "ISP", true}}}
	p = plan(t, b, "", nil, opt)
	root := mustDoc(t, string(p.Raw))
	group := value(root, "proxy-groups").Content[0]
	if members := value(group, "proxies").Content; len(members) != 1 || members[0].Value != "B" {
		t.Fatalf("policy ignored %s", p.Raw)
	}
	opt.Template.Fixed = "B"
	if p = plan(t, b, "", nil, opt); strings.Contains(string(p.Raw), TestURL) {
		t.Fatal("fixed route still probes")
	}
}

func TestMergeCollisionAndExplicitPosition(t *testing.T) {
	a := local("proxies: [{name: A, type: ss, server: a, port: 80}, {name: Z, type: ss, server: z, port: 80}]")
	b := local("proxies: [{name: A, type: ss, server: b, port: 80}]")
	b.ID = "b"
	b.Name = "家庭"
	b.Groups = []string{"G", "新组"}
	b.Before = "M"
	current := "proxies:\n- {name: M, type: direct} # 手写\nproxy-groups: [{name: G, type: fallback, proxies: [M, DIRECT]}]\nrules: [\"MATCH,G\"]\n"
	batch := prepare(t, a, b)
	p := plan(t, batch, current, nil, PlanOptions{})
	if len(p.Conflicts) != 1 || p.Conflicts[0].Other != "a" || slices.Contains(p.Conflicts[0].Actions, Adopt) {
		t.Fatalf("collision not raised %+v", p.Conflicts)
	}
	p = plan(t, batch, current, nil, PlanOptions{Decisions: map[string]Decision{p.Conflicts[0].ID: {Rename, "家 A"}}})
	if !slices.Equal(nodeNames(t, p), []string{"家 A", "M", "A", "Z"}) || !strings.Contains(string(p.Raw), "{name: M, type: direct} # 手写") || !strings.Contains(string(p.Raw), "proxies: [家 A, M, DIRECT]") {
		t.Fatalf("lost order: %s", p.Raw)
	}
	again := plan(t, prepare(t, b), string(p.Raw), p.Links, PlanOptions{})
	if len(again.Conflicts) > 0 || len(again.Links) != 3 || string(again.Raw) != string(p.Raw) {
		t.Errorf("alias or unrelated source lost: %s %+v", again.Raw, again.Conflicts)
	}
}

func TestManualEditsAndIdentity(t *testing.T) {
	b := prepare(t, local(complete))
	init := plan(t, b, "", nil, PlanOptions{})
	for _, change := range []struct{ local, upstream string }{
		{strings.Replace(complete, "server: a", "server: hand", 1), complete},
		{complete, strings.Replace(complete, "server: a", "server: other", 1)},
	} {
		batch := prepare(t, local(change.upstream))
		p := plan(t, batch, change.local, init.Links, PlanOptions{})
		if len(p.Conflicts) != 1 || !slices.Contains(p.Conflicts[0].Actions, Adopt) {
			t.Fatalf("expected edit conflict: %+v", p.Conflicts)
		}
		key := p.Conflicts[0].ID
		kept := plan(t, batch, change.local, init.Links, PlanOptions{Decisions: map[string]Decision{key: {Action: Keep}}})
		if string(kept.Raw) != change.local || len(kept.Links) != 1 {
			t.Fatal("keep should detach")
		}
		adopted := plan(t, batch, change.local, init.Links, PlanOptions{Decisions: map[string]Decision{key: {Action: Adopt}}})
		if !strings.Contains(string(adopted.Raw), "server: a") && !strings.Contains(string(adopted.Raw), `server: "a"`) && !strings.Contains(string(adopted.Raw), `server: "other"`) {
			t.Fatalf("not adopted %s", adopted.Raw)
		}
	}
}

func TestDeleteReferencesAndRename(t *testing.T) {
	first := plan(t, prepare(t, local(complete)), "", nil, PlanOptions{})
	removed := prepare(t, local("proxies: [{name: B, type: ss, server: b, port: 443, password: \"b\"}]"))
	p := plan(t, removed, complete, first.Links, PlanOptions{})
	if len(p.Conflicts) != 1 || len(p.Conflicts[0].References) != 2 || slices.Contains(p.Conflicts[0].Actions, Drop) {
		t.Fatalf("incorrect drop option: %+v", p.Conflicts)
	}
	key := p.Conflicts[0].ID
	p = plan(t, removed, complete, first.Links, PlanOptions{Decisions: map[string]Decision{key: {Retarget, "B"}}})
	if !strings.Contains(string(p.Raw), "proxies: [B] # 默认") || !strings.Contains(string(p.Raw), "DOMAIN,foo,B,no-resolve") {
		t.Fatalf("references not retargeted %s", p.Raw)
	}
	rename := local(complete)
	rename.Pipeline = "rename ^A$ => 主线路"
	p = plan(t, prepare(t, rename), complete, first.Links, PlanOptions{})
	for _, fragment := range []string{"DOMAIN,foo,主线路,no-resolve", `proxies: ["主线路", B]`, "# 第一项", "unknown: {z: 1, a: 2}"} {
		if !strings.Contains(string(p.Raw), fragment) {
			t.Fatalf("missing %s in %s", fragment, p.Raw)
		}
	}
}

func TestExplicitSortAndDeduplication(t *testing.T) {
	a := local(complete)
	a.Pipeline = "sort desc"
	a.Groups = []string{"G"}
	b := local("proxies: [{name: Other, type: ss, server: a, port: 443, password: \"a\"}]")
	b.ID = "b"
	p := plan(t, prepare(t, a, b), "", nil, PlanOptions{Deduplicate: true})
	if !slices.Equal(nodeNames(t, p), []string{"B", "A"}) || !strings.Contains(string(p.Raw), "proxies: [B, A]") {
		t.Fatalf("sort or dedup failed: %s", p.Raw)
	}
}

func TestReferenceValidation(t *testing.T) {
	for _, bad := range []string{
		"proxies: [{name: A, type: ss, dialer-proxy: missing}]",
		"proxies: [{name: A, type: ss, dialer-proxy: G}]\nproxy-groups: [{name: G, type: select, proxies: [A]}]",
		"proxies: []\nrules: [\"MATCH,missing\"]",
		"proxies: []\nproxy-groups: [{name: G, type: select, proxies: [G]}]",
	} {
		if _, err := prepare(t, local(bad)).Plan(nil, nil, PlanOptions{}); err == nil {
			t.Errorf("did not block %s", bad)
		}
	}
}

func TestPreserveUnknownModulesAndMappingOrder(t *testing.T) {
	raw := "custom-module: {field: keep}\nproxies:\n  - {name: X, type: ss, server: example, port: 443} # keep\n"
	first := plan(t, prepare(t, local(raw)), "", nil, PlanOptions{})
	if string(first.Raw) != raw || first.Mode != Initialize {
		t.Fatalf("unknown module lost: %s", first.Raw)
	}
	reordered := "proxies: [{port: 443, server: example, type: ss, name: X}]\n"
	fresh := plan(t, prepare(t, local(reordered)), raw, first.Links, PlanOptions{})
	if len(fresh.Changes) != 0 || string(fresh.Raw) != raw {
		t.Fatalf("cosmetic reordering made a change: %s", fresh.Raw)
	}
	if _, err := prepare(t, local("rules: [\"MATCH,DIRECT\"]")).Plan(first.Raw, first.Links, PlanOptions{}); err == nil {
		t.Error("omitted list silently erased nodes")
	}
}

func TestTemplateRejectsDirectAsProxyAndHandlesReservedNames(t *testing.T) {
	b := prepare(t, local("proxies: [{name: 本机, type: direct}]"))
	if _, err := b.Plan(nil, nil, PlanOptions{}); err == nil {
		t.Fatal("direct treated as a proxy")
	}
	b = prepare(t, local("proxies: [{name: 自动选择, type: ss, server: a, port: 443}]"))
	p := plan(t, b, "", nil, PlanOptions{})
	if len(p.Conflicts) != 1 || p.Conflicts[0].Name != AutoGroup {
		t.Fatalf("missing group collision: %+v", p.Conflicts)
	}
}
