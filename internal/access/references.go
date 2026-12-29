package access

import (
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// References lists explicit uses of the reserved outbound. It also works
// when an edited document has a dangling reference or a name collision.
func References(raw []byte) ([]Reference, error) {
	doc, err := decode(raw)
	if err != nil {
		return nil, err
	}
	if !mentionsAccess(doc.Content[0]) {
		return nil, nil
	}
	refs, err := scanReferences(doc.Content[0])
	if err != nil {
		return nil, err
	}
	out := make([]Reference, len(refs))
	for i, ref := range refs {
		out[i] = ref.Reference
	}
	return out, nil
}

func scanReferences(root *yaml.Node) ([]reference, error) {
	var refs []reference
	var visit func(n *yaml.Node, path, key string) error
	visit = func(n *yaml.Node, path, key string) error {
		switch n.Kind {
		case yaml.MappingNode:
			seen := make(map[string]bool)
			for i := 0; i < len(n.Content); i += 2 {
				k, v := n.Content[i], n.Content[i+1]
				if k.Kind != yaml.ScalarNode || seen[k.Value] {
					return fmt.Errorf("第 %d 行有重复或复杂的 YAML 字段，无法确定引用", k.Line)
				}
				seen[k.Value] = true
				name := k.Value
				if path != "" {
					name = path + "." + name
				}
				if err := visit(v, name, k.Value); err != nil {
					return err
				}
			}
		case yaml.SequenceNode:
			for i, v := range n.Content {
				if err := visit(v, fmt.Sprintf("%s[%d]", path, i), key); err != nil {
					return err
				}
			}
		case yaml.AliasNode:
			// A rule or group can inherit a reference from an arbitrary
			// extension field. Never rewrite its shared anchor, and never
			// expand an alias graph recursively.
			if n.Alias != nil && mentionsAccess(n.Alias) {
				refs = append(refs, reference{Reference{Path: path, Line: n.Line, Kind: "alias"}, n})
			}
		case yaml.ScalarNode:
			if !strings.Contains(n.Value, ProxyName) {
				return nil
			}
			kind := ""
			switch {
			case strings.HasPrefix(path, "rules[") || strings.HasPrefix(path, "sub-rules."):
				if _, ok := replaceRuleTarget(n.Value); ok {
					kind = "rule"
				}
			case key == "name" && n.Value == ProxyName:
				kind = "proxy"
			case key == "proxies" && n.Value == ProxyName:
				kind = "member"
			case (key == "dialer-proxy" || key == "proxy" || key == "empty-fallback") && n.Value == ProxyName:
				kind = "chain"
			case key == "exclude-filter":
				return nil
			case n.Value == ProxyName || strings.Contains(n.Value, "#"+ProxyName):
				kind = "other"
			}
			if kind != "" {
				refs = append(refs, reference{Reference{Path: path, Line: n.Line, Kind: kind}, n})
			}
		}
		return nil
	}
	if err := visit(root, "", ""); err != nil {
		return nil, err
	}
	return refs, nil
}

func (r reference) problem() error {
	return fmt.Errorf("第 %d 行 %s 引用了专用安全接入出口，请先处理该引用", r.Line, r.Path)
}

// Only rewrite a known policy slot. In particular, leave a coincidental
// occurrence in a regular expression, address or comment alone.
func replaceRuleTarget(value string) (string, bool) {
	parts := strings.Split(value, ",")
	idx := 2
	switch strings.ToUpper(strings.TrimSpace(parts[0])) {
	case "MATCH":
		idx = 1
	case "AND", "OR", "NOT", "DOMAIN-REGEX", "PROCESS-NAME-REGEX", "PROCESS-PATH-REGEX":
		idx = len(parts) - 1
	case "SUB-RULE":
		return "", false
	}
	if idx >= len(parts) || strings.TrimSpace(parts[idx]) != ProxyName {
		return "", false
	}
	parts[idx] = "REJECT"
	return strings.Join(parts, ","), true
}

func (r reference) block() bool {
	if r.node.Anchor != "" {
		return false
	}
	switch r.Kind {
	case "rule":
		value, ok := replaceRuleTarget(r.node.Value)
		if !ok {
			return false
		}
		r.node.Value = value
	case "member", "chain":
		r.node.Value = "REJECT"
	default:
		return false
	}
	return true
}
