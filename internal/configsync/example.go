package configsync

import (
	"bytes"
	"errors"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// ExampleRules is an opt-in offline override. Construct both snapshots from
// the original list so unrelated local rules never become example deletions.
// It exercises the same ordered comparison, selection and preview as a pull.
func ExampleRules(local []byte) (*Plan, error) {
	root, err := parse(local)
	if err != nil {
		return nil, err
	}
	list := field(root, "rules")
	if list == nil {
		return nil, errors.New("当前 YAML 没有 rules 模块，无法比较示例")
	}
	lines := bytes.Split(local, []byte("\n"))
	base, next := slices.Clone(list.Content), slices.Clone(list.Content)
	targets := map[string]int{"DIRECT": 1}
	for _, section := range []string{"proxies", "proxy-groups"} {
		for _, n := range items(field(root, section)) {
			targets[value(n, "name")]++
		}
	}
	// Only an unambiguous, single-line block item can be changed. An unknown
	// form with the same predicate still counts as another occurrence.
	find := func(prefix string) int {
		idx := -1
		for i, n := range list.Content {
			parts := strings.SplitN(n.Value, ",", 3)
			if len(parts) < 2 || strings.TrimSpace(parts[0])+","+strings.TrimSpace(parts[1]) != prefix {
				continue
			}
			if idx >= 0 || n.Style != 0 || n.Line < 1 || n.Line > len(lines) {
				return -1
			}
			line := strings.TrimSpace(string(lines[n.Line-1]))
			if !strings.HasPrefix(line, "- ") || !strings.HasPrefix(strings.TrimSpace(line[2:]), n.Value) {
				return -1
			}
			idx = i
		}
		return idx
	}
	var blocked []string
	for _, change := range []struct{ key, before, after string }{
		{"DOMAIN-SUFFIX,npmjs.org", "开发", "国际"},
		{"DOMAIN-SUFFIX,figma.com", "国际", "DIRECT"},
	} {
		i := find(change.key)
		from, to := change.key+","+change.before, change.key+","+change.after
		if i < 0 || targets[change.after] != 1 || list.Content[i].Value != from && list.Content[i].Value != to {
			blocked = append(blocked, change.key)
			continue
		}
		b, r := *list.Content[i], *list.Content[i]
		b.Value, r.Value = from, to
		base[i], next[i] = &b, &r
	}
	const suffix = "DOMAIN-SUFFIX,example.org"
	const exact = "DOMAIN,docs.example.org"
	i, j := find(suffix), find(exact)
	if i < 0 || j < 0 || (i+1 != j && j+1 != i) || targets["开发"] != 1 ||
		list.Content[i].Value != suffix+",DIRECT" || list.Content[j].Value != exact+",开发" ||
		list.Content[max(i, j)].Line != list.Content[min(i, j)].Line+1 {
		blocked = append(blocked, exact)
	} else {
		a, b := min(i, j), max(i, j)
		base[a], base[b] = list.Content[i], list.Content[j]
		next[a], next[b] = list.Content[j], list.Content[i]
	}
	snapshot := func(entries []*yaml.Node) ([]byte, error) {
		k := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "rules"}
		v := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: entries}
		return encode(&yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{k, v}})
	}
	b, err := snapshot(base)
	if err != nil {
		return nil, err
	}
	r, err := snapshot(next)
	if err != nil {
		return nil, err
	}
	p, err := Compare(b, local, r, "rules")
	if err != nil {
		return nil, err
	}
	for _, name := range blocked {
		p.append(Change{Kind: Conflict, Path: "rules / " + strings.Replace(name, ",", " ", 1),
			Before: "请核对本地规则", After: "未采用示例", Note: "规则或策略缺失、重名或已有本地改动"})
	}
	return p, nil
}
