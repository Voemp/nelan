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
	var walk func(*yaml.Node, string, string)
	walk = func(n *yaml.Node, section, owner string) {
		switch n.Kind {
		case yaml.SequenceNode:
			for _, child := range n.Content {
				who := owner
				if section == "proxies" || section == "proxy-groups" {
					who = field(child, "name")
				}
				walk(child, section, who)
			}
		case yaml.MappingNode:
			for i := 0; i < len(n.Content); i += 2 {
				key, v := n.Content[i].Value, n.Content[i+1]
				if v.Kind == yaml.ScalarNode && (key == "proxy" || key == "dialer-proxy") {
					add(v, owner, fmt.Sprintf("%s · %s 第 %d 行", section, key, v.Line), 0, len(v.Value), nil)
				} else if (key == "proxy" || key == "dialer-proxy") && v.Kind == yaml.AliasNode {
					// Unknown aliases cannot be rewritten or dereferenced safely.
					add(v, owner, "别名引用", 0, len(v.Value), nil)
				} else {
					walk(v, section, owner)
				}
			}
		case yaml.ScalarNode:
			if section == "dns" {
				if prefix, params, ok := strings.Cut(n.Value, "#"); ok {
					proxy, _, _ := strings.Cut(params, "&")
					if !strings.Contains(proxy, "=") && proxy != "RULES" {
						start := len(prefix) + 1
						add(n, "", "DNS 出站", start, start+len(proxy), nil)
					}
				}
			}
			if section == "tunnels" {
				if comma := strings.LastIndexByte(n.Value, ','); comma >= 0 {
					target := strings.TrimSpace(n.Value[comma+1:])
					start := comma + 1 + strings.Index(n.Value[comma+1:], target)
					add(n, "", "隧道出站", start, start+len(target), nil)
				}
			}
		}
	}
	for _, section := range []string{"proxies", "proxy-groups", "proxy-providers", "rule-providers", "listeners", "tunnels", "dns"} {
		if n := value(root, section); n != nil {
			walk(n, section, "")
		}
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
	lists := map[*yaml.Node]bool{}
	for _, r := range refs {
		target, ok := replacements[r.target]
		if !ok {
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
			lists[r.list] = true
			if target == "" || slices.ContainsFunc(r.list.Content, func(v *yaml.Node) bool { return v.Value == target && !removed[v] }) {
				removed[r.node] = true
				continue
			}
		}
		r.replace(target)
	}
	for list := range lists {
		list.Content = slices.DeleteFunc(list.Content, func(v *yaml.Node) bool { return removed[v] })
		if len(list.Content) == 0 {
			return errors.New("替换后组内没有成员，请保留节点或指定替代出口")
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
