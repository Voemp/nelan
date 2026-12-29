package editor

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestIndexLocations(t *testing.T) {
	line := "  - {name: 杭州, server: proxy.example, port: 443}"
	raw := "# 说明\nproxies:\n" + line + "\nproxy-groups:\n  - name: 工作\n    proxies: [杭州, DIRECT]\nrules:\n  - DOMAIN-SUFFIX,example.org,工作\n"
	d := indexYAML(raw)
	if d.problem != "" || len(d.sections) != 3 || d.sections[1].line != 4 {
		t.Fatalf("wrong outline sections %d", len(d.sections))
	}
	for _, c := range []struct {
		line, col int
		path      string
	}{
		{2, 1, "proxies"},
		{3, 1, "proxies[1]"},
		{3, 7, "proxies[1].name"},
		{3, utf8.RuneCountInString(strings.Split(line, "server:")[0]) + 1, "proxies[1].server"},
		{3, 45, "proxies[1].port"},
		{5, 7, "proxy-groups[1].name"},
		{6, 7, "proxy-groups[1].proxies"},
		{6, 18, "proxy-groups[1].proxies[1]"},
		{6, 24, "proxy-groups[1].proxies[2]"},
		{8, 5, "rules[1]"},
	} {
		p, ok := d.at(c.line, c.col)
		if !ok || p.path != c.path {
			t.Errorf("at(%d,%d) got %q, want %q", c.line, c.col, p.path, c.path)
		}
	}
	if _, ok := d.at(1, 1); ok {
		t.Error("a comment acquired an unrelated field")
	}
	p, _ := d.at(8, 5)
	if p.explain("").RuleType != "DOMAIN-SUFFIX" {
		t.Error("rule keyword was lost")
	}
}

func TestIndexNeverCopiesUntrustedLabels(t *testing.T) {
	const marker = "not-for-output"
	for _, raw := range []string{
		"proxy-providers:\n  " + marker + ":\n    url: https://example.org/" + marker,
		"proxies:\n  - name: " + marker + "\n    password: " + marker,
		"rules:\n  - " + marker + ",example.org,DIRECT",
		"unknown-" + marker + ":\n  mixed-port: 1",
		"# " + marker + "\nsecret: " + marker,
		"secret: [\n  " + marker + " : {",
	} {
		if strings.Contains(fmt.Sprintf("%+v", indexYAML(raw)), marker) {
			t.Error("raw YAML appeared in the navigation index")
		}
	}
	for _, raw := range []string{"'tun.enable': true", "other:\n  port: 93", "unknown-key: 1"} {
		d := indexYAML(raw)
		p := d.points[len(d.points)-1]
		if p.path != "?" || p.explain("").Known || p.ref.id != 0 {
			t.Error("unknown field aliased a known path")
		}
	}
}

func TestOutlineErrorsAndAliases(t *testing.T) {
	for _, raw := range []string{"mode: [", "mode: rule\nmode: direct", "mode: rule\n---\nmode: direct", "- just-a-sequence"} {
		d := indexYAML(raw)
		if d.problem == "" {
			t.Error("expected structural warning")
		}
	}
	for _, raw := range []string{"", "# comment\n", "unknown: &loop [*loop]\nmode: rule"} {
		if d := indexYAML(raw); d.problem != "" {
			t.Error("navigation should tolerate empty input and opaque aliases")
		}
	}
}

func TestReferenceTracksOnlyUnambiguousMoves(t *testing.T) {
	const one = "  - DOMAIN,one.example,DIRECT\n"
	const two = "  - MATCH,DIRECT\n"
	d := indexYAML("rules:\n" + one + two)
	p, _ := d.at(2, 3)
	moved := indexYAML("mode: rule\nrules:\n" + two + one)
	if q, ok := moved.resolve(p.ref); !ok || q.line != 4 {
		t.Error("moved rule no longer resolves")
	}
	for _, raw := range []string{"rules:\n" + two, "rules:\n" + one + one, "rules:\n" + one + "mode: [", "rules:\n" + strings.Replace(one, "DIRECT", "REJECT", 1)} {
		if _, ok := indexYAML(raw).resolve(p.ref); ok {
			t.Error("missing, ambiguous, invalid or changed rule resolved")
		}
	}
	const a = "  - name: A\n    port: 443\n"
	const b = "  - name: B\n    port: 443\n"
	p, _ = indexYAML("proxies:\n"+a+b).at(3, 7)
	if q, ok := indexYAML("proxies:\n" + b + a).resolve(p.ref); !ok || q.line != 5 {
		t.Error("identical ports on different nodes were confused")
	}
	if _, ok := d.resolve(Reference{}); ok {
		t.Error("empty reference matched")
	}
}

func TestReferenceChecksValueTypesAndCollectionContents(t *testing.T) {
	for _, tc := range []struct {
		name, original, changed string
		line                    int
	}{
		{"section", "tun:\n  enable: true", "tun:\n  enable: false", 1},
		{"sequence", "rules: [a, b]", "rules: [b, a]", 1},
		{"named node", "proxies:\n  - name: A\n    port: 443", "proxies:\n  - name: A\n    port: 80", 2},
		{"scalar type", "mixed-port: 7890", "mixed-port: \"7890\"", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ref := ReferenceAt(tc.original, tc.line, 1)
			if ref == (Reference{}) {
				t.Fatal("expected a unique reference")
			}
			if _, ok := indexYAML(tc.changed).resolve(ref); ok {
				t.Fatal("changed content still resolved")
			}
			if p, ok := indexYAML("# 说明\n" + tc.original).resolve(ref); !ok || p.line != tc.line+1 {
				t.Fatal("moving unchanged content lost the reference")
			}
		})
	}
	// Aliases can change meaning without changing their spelling. The
	// navigation index must not follow aliases, including cyclic ones.
	raw := "other: &flag true\ntun:\n  enable: *flag"
	for _, line := range []int{2, 3} {
		if ReferenceAt(raw, line, 1) != (Reference{}) {
			t.Error("alias or its containing section acquired a reference")
		}
	}
}
