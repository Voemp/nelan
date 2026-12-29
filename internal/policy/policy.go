// Package policy predicts Mihomo rule selection from one immutable YAML
// snapshot. It never performs DNS, opens a provider or contacts a running core.
// Indexes are zero based. Line numbers refer to the original, one-based YAML.
package policy

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"

	"gopkg.in/yaml.v3"
)

// Policy contains only the public routing metadata of a snapshot. The original
// bytes are private so returning a result does not disclose proxy credentials.
// Treat the slices as read-only. Each edit returns a separate candidate.
type Policy struct {
	Mode      string
	RulesLine int
	Rules     []Rule
	Groups    []Group
	Proxies   []Proxy

	raw            []byte
	root, sequence *yaml.Node
	conditions     []condition
	definitions    map[string]definition
}

// Rule preserves both the decoded scalar and its position, including duplicates.
type Rule struct {
	Index   int
	Line    int
	Raw     string
	Type    string
	Payload string
	Target  string
	Params  []string
}

// Group and its members follow the order in the file. External means that the
// visible names alone do not establish the set of available members.
type Group struct {
	Name, Type           string
	Line                 int
	Members              []string
	MemberLines          []int
	DisableUDP, External bool
}

type Proxy struct {
	Name, Type string
	Line       int
	UDP        bool
	udpKnown   bool
}

type definition struct {
	line  int
	proxy *Proxy
	group *Group
}

// Parse accepts a single Mihomo mapping, including one without a rules section.
// Unknown rule types remain visible and are evaluated as unknown. Reject
// ambiguous structure instead of accidentally editing a different document.
func Parse(raw []byte) (*Policy, error) {
	var doc yaml.Node
	d := yaml.NewDecoder(bytes.NewReader(raw))
	if err := d.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("没有可读取的配置")
		}
		return nil, fmt.Errorf("无法解析 YAML，%w", err)
	}
	if err := d.Decode(new(yaml.Node)); err != io.EOF {
		return nil, errors.New("需要一份完整的 YAML 文档")
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("配置根节点应为 YAML 映射")
	}
	p := &Policy{raw: bytes.Clone(raw), root: doc.Content[0], Mode: "rule", definitions: make(map[string]definition)}
	fields, err := mapping(p.root)
	if err != nil {
		return nil, err
	}
	if n := fields["mode"]; n != nil {
		p.Mode = strings.ToLower(value(n))
	}
	if err := p.readDefinitions(fields); err != nil {
		return nil, err
	}
	for i := 0; i < len(p.root.Content); i += 2 {
		key := p.root.Content[i]
		if key.Value == "rules" {
			p.RulesLine = key.Line
		}
	}
	p.sequence = fields["rules"]
	n := deref(p.sequence)
	if n == nil || n.Tag == "!!null" {
		return p, nil
	}
	if n.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("第 %d 行的 rules 应为规则列表", n.Line)
	}
	p.Rules = make([]Rule, 0, len(n.Content))
	p.conditions = make([]condition, 0, len(n.Content))
	for i, item := range n.Content {
		s := deref(item)
		if s == nil || s.Kind != yaml.ScalarNode || s.Tag != "!!str" {
			return nil, fmt.Errorf("第 %d 行的规则应为字符串", item.Line)
		}
		r, cond, err := parseRule(s.Value)
		if err != nil {
			return nil, fmt.Errorf("第 %d 行的规则有误，%w", item.Line, err)
		}
		r.Index, r.Line = i, item.Line
		p.Rules = append(p.Rules, r)
		p.conditions = append(p.conditions, cond)
	}
	return p, nil
}

func deref(n *yaml.Node) *yaml.Node {
	if n != nil && n.Kind == yaml.AliasNode {
		return n.Alias
	}
	return n
}

// Work directly with the node tree, without decoding unrelated fields into
// application types or recursively expanding aliases.
func mapping(n *yaml.Node) (map[string]*yaml.Node, error) {
	return mergedMapping(n, make(map[*yaml.Node]map[string]*yaml.Node), 0)
}

func mergedMapping(n *yaml.Node, seen map[*yaml.Node]map[string]*yaml.Node, depth int) (map[string]*yaml.Node, error) {
	if m, ok := seen[n]; ok {
		if m == nil {
			return nil, fmt.Errorf("第 %d 行有循环的 YAML 合并键", n.Line)
		}
		return m, nil
	}
	if depth > 32 {
		return nil, errors.New("YAML 合并键嵌套过深")
	}
	seen[n] = nil
	if n.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("第 %d 行需要 YAML 映射", n.Line)
	}
	out := make(map[string]*yaml.Node, len(n.Content)/2)
	var merge *yaml.Node
	for i := 0; i < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		if k.Kind != yaml.ScalarNode || out[k.Value] != nil {
			return nil, fmt.Errorf("第 %d 行有重复或不明确的字段", k.Line)
		}
		if k.Tag == "!!merge" {
			if merge != nil {
				return nil, fmt.Errorf("第 %d 行有重复的 YAML 合并键", k.Line)
			}
			merge = deref(v)
			continue
		}
		out[k.Value] = v
	}
	if merge != nil {
		sources := []*yaml.Node{merge}
		if merge.Kind == yaml.SequenceNode {
			sources = merge.Content
		}
		for _, source := range sources {
			m, err := mergedMapping(deref(source), seen, depth+1)
			if err != nil {
				return nil, err
			}
			for k, v := range m {
				if out[k] == nil {
					out[k] = v
				}
			}
		}
	}
	seen[n] = out
	return out, nil
}

func value(n *yaml.Node) string {
	if n = deref(n); n != nil {
		return n.Value
	}
	return ""
}

func (p *Policy) readDefinitions(fields map[string]*yaml.Node) error {
	for _, section := range []string{"proxies", "proxy-groups"} {
		list := deref(fields[section])
		if list == nil || list.Tag == "!!null" {
			continue
		}
		if list.Kind != yaml.SequenceNode {
			return fmt.Errorf("第 %d 行的 %s 应为列表", list.Line, section)
		}
		if section == "proxies" {
			p.Proxies = make([]Proxy, 0, len(list.Content))
		} else {
			p.Groups = make([]Group, 0, len(list.Content))
		}
		for _, item := range list.Content {
			m, err := mapping(deref(item))
			if err != nil {
				return err
			}
			name, tp := value(m["name"]), strings.ToLower(value(m["type"]))
			if name == "" {
				return fmt.Errorf("第 %d 行的 %s 缺少名称", item.Line, section)
			}
			if _, exists := p.definitions[name]; exists || builtin(name) && name != "GLOBAL" {
				return fmt.Errorf("第 %d 行有重复的策略名称", item.Line)
			}
			def := definition{line: m["name"].Line}
			if section == "proxies" {
				proxy := Proxy{Name: name, Type: tp, Line: def.line}
				proxy.UDP, proxy.udpKnown = proxyUDP(tp, m)
				p.Proxies = append(p.Proxies, proxy)
				def.proxy = &p.Proxies[len(p.Proxies)-1]
			} else {
				group := Group{Name: name, Type: tp, Line: def.line}
				group.DisableUDP = strings.EqualFold(value(m["disable-udp"]), "true")
				group.External = m["use"] != nil || m["filter"] != nil || m["exclude-filter"] != nil || m["exclude-type"] != nil
				for _, k := range []string{"include-all", "include-all-proxies", "include-all-providers"} {
					group.External = group.External || strings.EqualFold(value(m[k]), "true")
				}
				if members := deref(m["proxies"]); members != nil && members.Tag != "!!null" {
					if members.Kind != yaml.SequenceNode {
						return fmt.Errorf("第 %d 行需要策略组成员列表", members.Line)
					}
					for _, member := range members.Content {
						if deref(member).Kind != yaml.ScalarNode {
							return fmt.Errorf("第 %d 行需要成员名称", member.Line)
						}
						group.Members = append(group.Members, value(member))
						group.MemberLines = append(group.MemberLines, member.Line)
					}
				}
				p.Groups = append(p.Groups, group)
				def.group = &p.Groups[len(p.Groups)-1]
			}
			p.definitions[name] = def
		}
	}
	return nil
}

// DefinitionLine locates a group or node definition. Built-ins do not have one.
func (p *Policy) DefinitionLine(name string) int { return p.definitions[name].line }

// UniqueRule locates an unchanged rule across versions. Never guess from a
// stale line number or choose the first of several identical occurrences.
func (p *Policy) UniqueRule(raw string) (Rule, bool) {
	var found Rule
	for _, r := range p.Rules {
		if r.Raw == raw {
			if found.Line != 0 {
				return Rule{}, false
			}
			found = r
		}
	}
	return found, found.Line != 0
}
