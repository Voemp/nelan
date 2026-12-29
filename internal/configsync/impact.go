package configsync

import (
	"net"
	"strings"

	"gopkg.in/yaml.v3"
)

// Impact is a first-match prediction for a fresh connection, never an observed
// request or a connectivity result. Unknown matches are reported explicitly.
type Impact struct {
	Target, Before, After string
	From, To              int
	Uncertain             bool
}

type result struct {
	policy  string
	index   int
	unknown bool
}

func predict(rules []*yaml.Node, host string) result {
	for i, n := range rules {
		r, ok := readRule(n)
		pattern := strings.TrimSuffix(strings.ToLower(r.match), ".")
		match := false
		switch r.kind {
		case "DOMAIN":
			match = host == pattern
		case "DOMAIN-SUFFIX":
			match = host == pattern || strings.HasSuffix(host, "."+pattern)
		case "DOMAIN-KEYWORD":
			match = strings.Contains(host, pattern)
		case "MATCH", "FINAL":
			match = true
		default:
			// Process, ports, DNS, remote providers and IP data are not
			// available. Never skip a potentially higher priority rule.
			ok = false
		}
		if !ok {
			return result{"需内核推演", i + 1, true}
		}
		if match {
			return result{displayName(r.target), i + 1, false}
		}
	}
	return result{policy: "无匹配"}
}

func (p *Plan) impacts(candidate *yaml.Node, ids []int, samples []string) []Impact {
	oldRules, newRules := field(p.root.local.node, "rules"), field(candidate, "rules")
	if same(oldRules, newRules) {
		return nil
	}
	// Bound the number of inferred targets on very large rule lists. Prioritise
	// caller-provided targets and the actual changed lines before other examples.
	const limit = 64
	var hosts []string
	seen := map[string]bool{}
	add := func(host string) {
		host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
		if len(hosts) >= limit || len(host) > 253 || host == "" || seen[host] || net.ParseIP(host) != nil || strings.ContainsAny(host, "/\\@:?# *\t\r\n") {
			return
		}
		hosts = append(hosts, host)
		seen[host] = true
	}
	for _, s := range samples {
		add(s)
	}
	changed := map[int]bool{}
	incoming := map[int]bool{}
	for _, id := range ids {
		change := p.Changes[id-1]
		changed[change.Line], incoming[change.RemoteLine] = true, true
	}
	collect := func(nodes []*yaml.Node, lines map[int]bool) {
		for _, n := range nodes {
			if len(hosts) == limit {
				break
			}
			if lines != nil && !lines[n.Line] {
				continue
			}
			r, ok := readRule(n)
			if ok && (r.kind == "DOMAIN" || r.kind == "DOMAIN-SUFFIX") {
				add(r.match)
				if r.kind == "DOMAIN-SUFFIX" {
					add("sample." + r.match)
				}
			}
		}
	}
	old, next := items(oldRules), items(newRules)
	collect(old, changed)
	collect(items(field(p.root.remote.node, "rules")), incoming)
	collect(old, nil)
	collect(next, nil)
	var out []Impact
	for _, host := range hosts {
		before, after := predict(old, host), predict(next, host)
		if before.policy == after.policy && !before.unknown && !after.unknown {
			continue
		}
		out = append(out, Impact{Target: host, Before: before.policy, After: after.policy,
			From: before.index, To: after.index, Uncertain: before.unknown || after.unknown})
	}
	return out
}
