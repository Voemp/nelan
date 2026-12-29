package subscription

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

type reference struct {
	node                *yaml.Node
	target, owner, path string
	start, end          int        // target bytes within a scalar, e.g. the policy in a rule
	list                *yaml.Node // set only for removable group membership
}

func (r reference) replace(name string) {
	r.node.Value = r.node.Value[:r.start] + name + r.node.Value[r.end:]
	r.node.Tag = "!!str"
}

func sequenceField(n *yaml.Node, key string) ([]*yaml.Node, error) {
	list := value(n, key)
	if list == nil {
		return nil, nil
	}
	if list.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("%s 应为列表，请先在编辑器检查", key)
	}
	return list.Content, nil
}

func definitions(root *yaml.Node) (map[string]*yaml.Node, error) {
	if root.Kind != yaml.MappingNode {
		return nil, errors.New("工作区需要一份 YAML 映射")
	}
	byName := map[string]*yaml.Node{}
	for _, key := range []string{"proxies", "proxy-groups"} {
		nodes, err := sequenceField(root, key)
		if err != nil {
			return nil, err
		}
		for i, n := range nodes {
			name := field(n, "name")
			if !validName(name) || builtin(name) || byName[name] != nil {
				return nil, fmt.Errorf("%s 第 %d 项名称重复、保留或无法识别，请先检查", key, i+1)
			}
			byName[name] = n
		}
	}
	return byName, nil
}

// references identifies only policy-bearing fields. It never treats arbitrary
// scalar substrings, comments, server names or passwords as proxy names.
func references(root *yaml.Node) ([]reference, error) {
	var refs []reference
	add := func(v *yaml.Node, owner, path string, start, end int, list *yaml.Node) {
		if start >= end {
			return
		}
		refs = append(refs, reference{v, v.Value[start:end], owner, path, start, end, list})
	}
	groups, err := sequenceField(root, "proxy-groups")
	if err != nil {
		return nil, err
	}
	for _, g := range groups {
		list := value(g, "proxies")
		if list == nil {
			continue
		}
		if list.Kind != yaml.SequenceNode {
			return nil, errors.New("组成员使用了无法安全编辑的写法")
		}
		name := field(g, "name")
		for i, v := range list.Content {
			if v.Kind != yaml.ScalarNode || v.Value == "" {
				return nil, errors.New("组内有无效节点引用")
			}
			add(v, name, fmt.Sprintf("%s · %s 第 %d 项", safeLabel(name), field(g, "type"), i+1), 0, len(v.Value), list)
		}
	}
	rules := func(list *yaml.Node, path string) error {
		if list == nil {
			return nil
		}
		if list.Kind != yaml.SequenceNode {
			return errors.New("规则列表使用了无法安全编辑的写法")
		}
		for i, r := range list.Content {
			if r.Kind != yaml.ScalarNode {
				return errors.New("规则不是可识别的字符串")
			}
			s := r.Value
			if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(s)), "SUB-RULE,") {
				continue
			}
			comma := strings.LastIndexByte(s, ',')
			if comma < 0 {
				continue
			}
			for comma >= 0 {
				last := strings.TrimSpace(s[comma+1:])
				switch strings.ToLower(last) {
				case "no-resolve", "src", "dst":
					s = s[:comma]
					comma = strings.LastIndexByte(s, ',')
					continue
				}
				start := comma + 1 + strings.Index(s[comma+1:], last)
				add(r, "", fmt.Sprintf("%s 第 %d 条", path, i+1), start, start+len(last), nil)
				break
			}
		}
		return nil
	}
	if err := rules(value(root, "rules"), "规则"); err != nil {
		return nil, err
	}
	if sub := value(root, "sub-rules"); sub != nil && sub.Kind == yaml.MappingNode {
		for i := 1; i < len(sub.Content); i += 2 {
			if err := rules(sub.Content[i], "子规则"); err != nil {
				return nil, err
			}
		}
	}
	// Only inspect schema-defined positions. In particular, a literal
	// header named "proxy" inside ws-opts is not a dialer reference.
	policy := func(n *yaml.Node, section, owner, key string) error {
		v := value(n, key)
		if v == nil {
			return nil
		}
		if v.Kind != yaml.ScalarNode {
			return errLayout
		}
		add(v, owner, fmt.Sprintf("%s · %s 第 %d 行", section, key, v.Line), 0, len(v.Value), nil)
		return nil
	}
	for _, section := range []string{"proxies", "proxy-groups", "listeners", "tunnels"} {
		list := value(root, section)
		if list == nil || list.Kind != yaml.SequenceNode {
			continue
		}
		for _, child := range list.Content {
			if section == "proxies" || section == "proxy-groups" {
				if err := policy(child, section, field(child, "name"), "dialer-proxy"); err != nil {
					return nil, err
				}
			} else if err := policy(child, section, "", "proxy"); err != nil {
				return nil, err
			}
			if section == "tunnels" && child.Kind == yaml.ScalarNode {
				if comma := strings.LastIndexByte(child.Value, ','); comma >= 0 {
					target := strings.TrimSpace(child.Value[comma+1:])
					start := comma + 1 + strings.Index(child.Value[comma+1:], target)
					add(child, "", "隧道出站", start, start+len(target), nil)
				}
			}
		}
	}
	for _, section := range []string{"proxy-providers", "rule-providers"} {
		providers := value(root, section)
		if providers == nil || providers.Kind != yaml.MappingNode {
			continue
		}
		for i := 1; i < len(providers.Content); i += 2 {
			provider := providers.Content[i]
			if err := policy(provider, section, "", "proxy"); err != nil {
				return nil, err
			}
			if err := policy(value(provider, "override"), section, "", "dialer-proxy"); err != nil {
				return nil, err
			}
		}
	}
	var nameservers func(*yaml.Node)
	nameservers = func(n *yaml.Node) {
		if n == nil {
			return
		}
		switch n.Kind {
		case yaml.MappingNode:
			for i := 1; i < len(n.Content); i += 2 {
				nameservers(n.Content[i])
			}
		case yaml.SequenceNode:
			for _, child := range n.Content {
				nameservers(child)
			}
		case yaml.ScalarNode:
			if prefix, params, ok := strings.Cut(n.Value, "#"); ok {
				proxy, _, _ := strings.Cut(params, "&")
				if !strings.Contains(proxy, "=") && proxy != "RULES" {
					start := len(prefix) + 1
					add(n, "", "DNS 出站", start, start+len(proxy), nil)
				}
			}
		}
	}
	dns := value(root, "dns")
	for _, k := range []string{"nameserver", "default-nameserver", "proxy-server-nameserver", "direct-nameserver", "nameserver-policy", "fallback"} {
		nameservers(value(dns, k))
	}
	return refs, nil
}

func applyReferences(root *yaml.Node, replacements map[string]string) error {
	if len(replacements) == 0 {
		return nil
	}
	refs, err := references(root)
	if err != nil {
		return err
	}
	removed := map[*yaml.Node]bool{}
	lists := map[*yaml.Node]map[string]bool{}
	unchanged := map[*yaml.Node]map[string]*yaml.Node{}
	for _, r := range refs {
		target, ok := replacements[r.target]
		if !ok {
			if r.list != nil {
				if unchanged[r.list] == nil {
					unchanged[r.list] = map[string]*yaml.Node{}
				}
				if unchanged[r.list][r.target] == nil {
					unchanged[r.list][r.target] = r.node
				}
			}
			continue
		}
		if r.node.Kind != yaml.ScalarNode {
			return errLayout
		}
		if target == "" && r.list == nil {
			return fmt.Errorf("%s 需要指定替代出口", r.path)
		}
		if target != "" && r.list == nil && strings.ContainsAny(target, ",#&") {
			return fmt.Errorf("%s 不支持该名称，请先手动调整", r.path)
		}
		if r.list != nil {
			if lists[r.list] == nil {
				lists[r.list] = map[string]bool{}
			}
			lists[r.list][target] = true
			if target == "" {
				removed[r.node] = true
				continue
			}
		}
		r.replace(target)
	}
	for list, targets := range lists {
		// In a fallback chain [A, DIRECT, B], redirecting A to B must not
		// put DIRECT first. Keep the first post-substitution occurrence.
		seen := map[string]bool{}
		list.Content = slices.DeleteFunc(list.Content, func(v *yaml.Node) bool {
			if removed[v] {
				return true
			}
			if !targets[v.Value] {
				return false
			}
			if seen[v.Value] {
				return true
			}
			seen[v.Value] = true
			return false
		})
		if len(list.Content) == 0 {
			return errors.New("替换后组内没有成员，请保留节点或指定替代出口")
		}
		for i, v := range list.Content {
			if old := unchanged[list][v.Value]; targets[v.Value] && old != nil {
				list.Content[i] = old
			}
		}
	}
	return nil
}

func validateReferences(root *yaml.Node) error {
	byName, err := definitions(root)
	if err != nil {
		return err
	}
	refs, err := references(root)
	if err != nil {
		return err
	}
	edges := map[string][]string{}
	for _, r := range refs {
		if builtin(r.target) {
			continue
		}
		if byName[r.target] == nil {
			// DNS fragments may also select an interface by name.
			if r.path == "DNS 出站" {
				continue
			}
			return fmt.Errorf("%s 引用了不存在的出口，请先调整目标", r.path)
		}
		if r.owner != "" {
			edges[r.owner] = append(edges[r.owner], r.target)
		}
	}
	const (
		visiting = 1
		visited  = 2
	)
	state := map[string]int{}
	var visit func(string) bool
	visit = func(name string) bool {
		switch state[name] {
		case visiting:
			return false
		case visited:
			return true
		}
		state[name] = visiting
		for _, dst := range edges[name] {
			if !visit(dst) {
				return false
			}
		}
		state[name] = visited
		return true
	}
	for name := range byName {
		if !visit(name) {
			return errors.New("策略组或中转链出现循环引用，请调整成员或替代出口")
		}
	}
	return nil
}
