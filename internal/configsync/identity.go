package configsync

import (
	"errors"
	"fmt"
	"maps"
	"strings"
	"unicode"

	"gopkg.in/yaml.v3"
)

type rule struct{ kind, match, target, option string }

// The match and flags identify a rule across a policy change. Compound rules
// require a full core parser and are never interpreted as simple comma lists.
func readRule(n *yaml.Node) (rule, bool) {
	if n == nil || n.Kind != yaml.ScalarNode || n.ShortTag() != "!!str" || strings.ContainsAny(n.Value, "\r\n") {
		return rule{}, false
	}
	p := strings.SplitN(n.Value, ",", 6)
	for i := range p {
		p[i] = strings.TrimSpace(p[i])
		if p[i] == "" {
			return rule{}, false
		}
	}
	kind := strings.ToUpper(p[0])
	if kind == "MATCH" || kind == "FINAL" {
		if len(p) != 2 {
			return rule{}, false
		}
		return rule{kind: kind, target: p[1]}, true
	}
	switch kind {
	case "DOMAIN", "DOMAIN-SUFFIX", "DOMAIN-KEYWORD", "DOMAIN-REGEX", "DOMAIN-WILDCARD", "GEOSITE",
		"IP-CIDR", "IP-CIDR6", "IP-ASN", "IP-SUFFIX", "GEOIP", "SRC-GEOIP", "SRC-IP-CIDR",
		"SRC-IP-ASN", "SRC-IP-SUFFIX", "DST-PORT", "SRC-PORT", "IN-PORT", "IN-TYPE", "IN-USER", "IN-NAME",
		"PROCESS-PATH", "PROCESS-PATH-REGEX", "PROCESS-NAME", "PROCESS-NAME-REGEX", "UID", "NETWORK", "DSCP", "RULE-SET":
	default:
		return rule{}, false
	}
	if len(p) < 3 || len(p) > 5 {
		return rule{}, false
	}
	for _, flag := range p[3:] {
		if flag != "no-resolve" && flag != "src" {
			return rule{}, false
		}
	}
	return rule{kind, p[1], p[2], strings.Join(p[3:], ",")}, true
}

func itemName(path string, item *yaml.Node) (string, bool) {
	switch path {
	case "rules":
		r, ok := readRule(item)
		if !ok {
			return item.Value, false
		}
		return r.kind + "," + r.match + "," + r.option, true
	case "proxies", "proxy-groups", "listeners":
		name := value(item, "name")
		return name, name != ""
	default:
		return item.Value, item.Kind == yaml.ScalarNode && item.Value != ""
	}
}

// Number occurrences in order. For repeated predicates with different targets
// use exact occurrences when all copies survive. If their identities changed,
// a rename and a reorder are indistinguishable and require manual resolution.
func indexSides(path string, b, l, r *yaml.Node) (side, side, side, error) {
	var sides [3]side
	dups := map[string][3]int{}
	for i, n := range []*yaml.Node{b, l, r} {
		step := 1
		switch n.Kind {
		case yaml.MappingNode:
			step = 2
		case yaml.SequenceNode:
		default:
			return side{}, side{}, side{}, errors.New("上游模块结构不支持逐项比较")
		}
		count := len(n.Content) / step
		s := side{node: n, byID: make(map[identity]entry, count), order: make([]identity, 0, count)}
		for j := 0; j < len(n.Content); j += step {
			entry := entry{node: n.Content[j+step-1], index: j/step + 1}
			var name string
			if step == 2 {
				entry.key = n.Content[j]
				name = entry.key.Value
			} else {
				var ok bool
				name, ok = itemName(path, entry.node)
				entry.ambiguous = !ok
			}
			counts := dups[name]
			counts[i]++
			dups[name] = counts
			id := identity{name, counts[i]}
			s.order = append(s.order, id)
			s.byID[id] = entry
		}
		sides[i] = s
	}
	for name, counts := range dups {
		if max(counts[0], counts[1], counts[2]) <= 1 {
			continue
		}
		exact, ambiguous := false, false
		switch path {
		case "rules":
			// Most predicates are unique. Build the more expensive exact
			// occurrence maps only for the ones that really are repeated.
			var variants [3]map[string]int
			var first string
			for i, s := range sides {
				variants[i] = make(map[string]int)
				for j := 1; j <= counts[i]; j++ {
					raw := s.byID[identity{name, j}].node.Value
					variants[i][raw]++
					if first == "" {
						first = raw
					}
					exact = exact || raw != first
				}
			}
			ambiguous = exact && (!maps.Equal(variants[0], variants[1]) || !maps.Equal(variants[0], variants[2]))
		case "proxies", "proxy-groups", "listeners":
			ambiguous = true
		}
		if !ambiguous && !exact {
			continue
		}
		for i := range sides {
			s := &sides[i]
			occurrences := map[string]int{}
			for j := 1; j <= counts[i]; j++ {
				id := identity{name, j}
				v := s.byID[id]
				if exact && !ambiguous {
					delete(s.byID, id)
					occurrences[v.node.Value]++
					id = identity{"\x00" + v.node.Value, occurrences[v.node.Value]}
					s.order[v.index-1] = id
				}
				v.ambiguous = ambiguous
				s.byID[id] = v
			}
		}
	}
	return sides[0], sides[1], sides[2], nil
}

// Keep labels short and never reveal inline credentials, URLs, local paths,
// configuration values or comments in the diff list.
func displayName(s string) string {
	if s == "" || strings.ContainsAny(s, "@?#\\\r\n") || strings.Contains(s, "://") || strings.IndexFunc(s, unicode.IsControl) != -1 {
		return "已隐藏"
	}
	if rs := []rune(s); len(rs) > 64 {
		return string(rs[:61]) + "…"
	}
	return s
}

func entryTitle(path string, id identity, l, r entry) string {
	name := displayName(id.name)
	if path == "" {
		return name
	}
	if path == "rules" {
		item := l.node
		if item == nil {
			item = r.node
		}
		v, ok := readRule(item)
		if !ok {
			return "rules / 复杂规则"
		}
		name = v.kind
		if strings.HasPrefix(v.kind, "DOMAIN") || v.kind == "RULE-SET" {
			name += " " + displayName(v.match)
		}
	}
	if id.occurrence > 1 {
		name += fmt.Sprintf(" · 第 %d 次", id.occurrence)
	}
	return path + " / " + name
}

func summary(path string, e entry) string {
	if e.node == nil {
		return "—"
	}
	if path == "rules" {
		if v, ok := readRule(e.node); ok {
			return displayName(v.target)
		}
		return "不支持的写法"
	}
	if e.key != nil {
		switch e.key.Value {
		case "mode", "mixed-port", "port", "socks-port", "redir-port", "tproxy-port", "allow-lan", "ipv6", "type", "enable", "strategy":
			if e.node.Kind == yaml.ScalarNode {
				return displayName(e.node.Value)
			}
		}
	}
	switch e.node.Kind {
	case yaml.MappingNode:
		return fmt.Sprintf("%d 个字段", len(e.node.Content)/2)
	case yaml.SequenceNode:
		return fmt.Sprintf("%d 条", len(e.node.Content))
	}
	return "值已隐藏"
}

// Show which fields changed even when the values themselves are sensitive.
func changedFields(before, after *yaml.Node) string {
	if before.Kind != yaml.MappingNode || after.Kind != yaml.MappingNode {
		return ""
	}
	original := make(map[string]*yaml.Node, len(before.Content)/2)
	for i := 0; i < len(before.Content); i += 2 {
		original[before.Content[i].Value] = before.Content[i+1]
	}
	var keys []string
	for i := 0; i < len(after.Content); i += 2 {
		k := after.Content[i].Value
		if !same(original[k], after.Content[i+1]) {
			keys = append(keys, displayName(k))
		}
		delete(original, k)
	}
	for i := 0; i < len(before.Content); i += 2 {
		k := before.Content[i].Value
		if original[k] != nil {
			keys = append(keys, displayName(k))
		}
	}
	if len(keys) == 0 {
		return "字段顺序变化"
	}
	if len(keys) > 3 {
		return fmt.Sprintf("%s 等 %d 个字段", strings.Join(keys[:3], "、"), len(keys))
	}
	return strings.Join(keys, "、") + " 已改动"
}
