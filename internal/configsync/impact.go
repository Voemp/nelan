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

// Parse a rule once for all unresolved examples, even for a large ruleset.
func predict(rules []*yaml.Node, hosts []string) []result {
	results := make([]result, len(hosts))
	pending := len(hosts)
	for i, n := range rules {
		if pending == 0 {
			break
		}
		r, ok := readRule(n)
		pattern := strings.TrimSuffix(strings.ToLower(r.match), ".")
		suffix := "." + pattern
		for j, host := range hosts {
			if results[j].index != 0 {
				continue
			}
			match := false
			switch r.kind {
			case "DOMAIN":
				match = host == pattern
			case "DOMAIN-SUFFIX":
				match = host == pattern || strings.HasSuffix(host, suffix)
			case "DOMAIN-KEYWORD":
				match = strings.Contains(host, pattern)
			case "MATCH", "FINAL":
				match = true
			default:
				// A higher-priority rule might require process, DNS or provider data.
				ok = false
			}
			if !ok {
				results[j] = result{"需内核推演", i + 1, true}
			} else if match {
				results[j] = result{displayName(r.target), i + 1, false}
			} else {
				continue
			}
			pending--
		}
	}
	for i := range results {
		if results[i].index == 0 {
			results[i].policy = "无匹配"
		}
	}
	return results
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
	previous, future := predict(old, hosts), predict(next, hosts)
	for i, host := range hosts {
		before, after := previous[i], future[i]
		if before.policy == after.policy && !before.unknown && !after.unknown {
			continue
		}
		out = append(out, Impact{Target: host, Before: before.policy, After: after.policy,
			From: before.index, To: after.index, Uncertain: before.unknown || after.unknown})
	}
	return out
}
