package configsync

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// Module is the top-level key to track. An empty string tracks the full file.
// Use GroupModule(name) to track a single named proxy group and its members.
func GroupModule(name string) string { return "proxy-groups/" + name }

type Kind string

const (
	Add      Kind = "新增"
	Modify   Kind = "修改"
	Delete   Kind = "删除"
	Move     Kind = "移动"
	Conflict Kind = "冲突"
	Local    Kind = "保留本地"
	Aligned  Kind = "已一致"
)

// Change contains display-safe summaries only. Line and RemoteLine are 1-based.
// From and BeforeIndex refer to positions in the original local list, with a
// zero BeforeIndex denoting the end. To is the upstream position.
type Change struct {
	ID                        int
	Kind                      Kind
	Path, Before, After, Note string
	Line, RemoteLine          int
	From, BeforeIndex, To     int
	Order                     bool
}

func (c Change) Selectable() bool {
	return c.Kind == Add || c.Kind == Modify || c.Kind == Delete || c.Kind == Move
}

type Plan struct {
	Module              string
	NeedsBaseline       bool
	Changes             []Change
	Matched             int
	localRaw, remoteRaw []byte
	root                *section
}

// Compare never infers consent. With a nil base the result is a provisional
// two-way alignment for inspection only. A caller must explicitly establish
// the correspondence (or provide a known common version) and compare again.
func Compare(base, local, upstream []byte, module string) (*Plan, error) {
	if len(local) == 0 {
		local = []byte("{}\n")
	}
	l, err := parse(local)
	if err != nil {
		return nil, fmt.Errorf("本地配置 · %w", err)
	}
	r, err := parse(upstream)
	if err != nil {
		return nil, fmt.Errorf("上游配置 · %w", err)
	}
	b := l
	if base != nil {
		b, err = parse(base)
		if err != nil {
			return nil, fmt.Errorf("共同基线 · %w", err)
		}
	}
	name, group, hasGroup := strings.Cut(module, "/")
	if hasGroup && (name != "proxy-groups" || group == "") || strings.ContainsRune(module, 0) {
		return nil, errors.New("请指定一个顶层模块或策略组名称")
	}
	if name != "" && field(r, name) == nil && (base == nil || field(b, name) == nil) {
		return nil, errors.New("上游未包含指定模块，请核对来源与范围")
	}
	if hasGroup {
		for _, root := range []*yaml.Node{l, r, b} {
			if field(root, name) == nil {
				// A missing parent must never turn a single-group import into
				// replacement of all groups.
				root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: name},
					&yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"})
			}
			if field(root, name).Kind != yaml.SequenceNode {
				return nil, errors.New("策略组列表格式无效")
			}
		}
		if !hasName(field(r, name), group) && (base == nil || !hasName(field(b, name), group)) {
			return nil, errors.New("上游未包含指定策略组")
		}
	}
	p := &Plan{Module: module, NeedsBaseline: base == nil, localRaw: bytes.Clone(local), remoteRaw: bytes.Clone(upstream)}
	p.root, err = p.compareSection("", b, l, r, name, group)
	if err != nil {
		return nil, err
	}
	return p, nil
}

func hasName(list *yaml.Node, name string) bool {
	for _, item := range list.Content {
		if value(item, "name") == name {
			return true
		}
	}
	return false
}

// Correspondence returns only the matched local entries in their original
// order. Unmatched local entries stay local, incoming ones appear as additions.
// The UI asks for explicit approval before storing this as the initial baseline.
func (p *Plan) Correspondence() ([]byte, error) {
	if !p.NeedsBaseline {
		return nil, errors.New("已存在共同基线")
	}
	return encode(p.root.build(nil, true))
}

// Matches checks the local version again at the review handoff.
func (p *Plan) Matches(current []byte) bool {
	return bytes.Equal(current, p.localRaw) || len(current) == 0 && string(p.localRaw) == "{}\n"
}

// Candidate applies only checked operations to a copy, never to the active
// file. Conflict, local-only, stale and provisional selections fail closed.
func (p *Plan) Candidate(current []byte, ids []int) ([]byte, error) {
	if p.NeedsBaseline {
		return nil, errors.New("请先人工确认对应关系，建立共同基线")
	}
	if !p.Matches(current) {
		return nil, ErrChanged
	}
	if len(ids) == 0 {
		return nil, errors.New("请先选择要预览的变更")
	}
	chosen := make(map[int]bool, len(ids))
	for _, id := range ids {
		if id < 1 || id > len(p.Changes) || !p.Changes[id-1].Selectable() {
			return nil, errors.New("所选项包含冲突或不可自动合并的变更")
		}
		chosen[id] = true
	}
	out := p.root.build(chosen, false)
	if p.Module == "" && same(out, p.root.remote.node) && sameComments(out, p.root.remote.node) {
		return bytes.Clone(p.remoteRaw), nil
	}
	return render(p.localRaw, p.root.local.node, out)
}

type identity struct {
	name       string
	occurrence int
}

type entry struct {
	key, node *yaml.Node
	index     int
	ambiguous bool
}

func (e entry) line() int {
	if e.key != nil {
		return e.key.Line
	}
	if e.node != nil {
		return e.node.Line
	}
	return 0
}

type side struct {
	node  *yaml.Node
	order []identity
	byID  map[identity]entry
}

type section struct {
	local, remote side
	child         map[identity]*section
	edits, moves  map[identity]int
	filter        string
}

func (p *Plan) append(c Change) int {
	c.ID = len(p.Changes) + 1
	p.Changes = append(p.Changes, c)
	return c.ID
}

func (p *Plan) compareSection(path string, b, l, r *yaml.Node, filter, group string) (*section, error) {
	base, local, remote, err := indexSides(path, b, l, r)
	if err != nil {
		return nil, err
	}
	s := &section{local: local, remote: remote, filter: filter, child: make(map[identity]*section),
		edits: make(map[identity]int), moves: make(map[identity]int)}
	// Visit in file order, including deletions, local-only items and additions.
	all := slices.Clone(local.order)
	for _, id := range remote.order {
		if local.byID[id].node == nil {
			all = append(all, id)
		}
	}
	for _, id := range base.order {
		if local.byID[id].node == nil && remote.byID[id].node == nil {
			all = append(all, id)
		}
	}
	for _, id := range all {
		if filter != "" && id.name != filter {
			continue
		}
		bv, lv, rv := base.byID[id], local.byID[id], remote.byID[id]
		if p.NeedsBaseline && rv.node == nil {
			bv = entry{}
		}
		if lv.node != nil && rv.node != nil {
			p.Matched++
		}
		if group == "" && same(bv.node, lv.node) && same(bv.node, rv.node) {
			// Ordering is handled independently, including for unchanged entries.
			continue
		}
		title := entryTitle(path, id, lv, rv)
		detail := Change{Path: title, Before: summary(path, lv), After: summary(path, rv), Line: lv.line(), RemoteLine: rv.line(), From: lv.index, To: rv.index}
		if bv.ambiguous || lv.ambiguous || rv.ambiguous {
			detail.Kind, detail.Note = Conflict, "重名或重复条件无法唯一对应，请手动核对"
			if path == "rules" && (detail.Before == "不支持的写法" || detail.After == "不支持的写法") {
				detail.Note = "复杂规则无法安全合并，请手动核对"
			}
			p.append(detail)
			continue
		}
		if lv.node != nil && rv.node != nil {
			if bv.node != nil && bv.node.Kind == lv.node.Kind && lv.node.Kind == rv.node.Kind && splitSection(path, id.name, lv.node) {
				nestedFilter := ""
				if path == "" && id.name == "proxy-groups" {
					nestedFilter = group
				}
				child, err := p.compareSection(title, bv.node, lv.node, rv.node, nestedFilter, "")
				if err != nil {
					return nil, err
				}
				s.child[id] = child
				continue
			}
		}
		switch {
		case same(lv.node, rv.node):
			if same(bv.node, lv.node) {
				continue
			}
			detail.Kind, detail.Note = Aligned, "两边已一致"
		case same(bv.node, rv.node):
			detail.Kind, detail.Note = Local, "仅本地修改"
			if bv.node == nil {
				detail.Note = "本地独有，继续保留"
			} else if lv.node == nil {
				detail.Note = "本地已删除，上游未改"
			}
		case !same(bv.node, lv.node):
			detail.Kind, detail.Note = Conflict, "双方都已改动，保留本地并手动核对"
			if path == "rules" && bv.node != nil {
				detail.Note = "双方都已改动 · 基线策略 " + summary(path, bv)
			}
		case lv.node == nil:
			detail.Kind = Add
		case rv.node == nil:
			detail.Kind = Delete
		default:
			detail.Kind = Modify
			detail.Note = changedFields(lv.node, rv.node)
		}
		s.edits[id] = p.append(detail)
	}
	if filter == "" {
		p.compareOrder(s, path, base)
	}
	return s, nil
}

// Split ordered core collections and each group's members. A node/provider
// definition is kept atomic so credentials cannot be mixed across versions.
func splitSection(path, name string, n *yaml.Node) bool {
	if path == "" {
		switch name {
		case "rules", "proxy-groups", "proxies", "listeners", "rule-providers", "proxy-providers", "dns", "tun", "sub-rules":
			return n.Kind == yaml.MappingNode || n.Kind == yaml.SequenceNode
		}
	}
	return path == "proxy-groups" && n.Kind == yaml.MappingNode ||
		strings.HasPrefix(path, "proxy-groups / ") && (name == "proxies" || name == "use") && n.Kind == yaml.SequenceNode
}

func same(a, b *yaml.Node) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.Kind != b.Kind || a.Value != b.Value || a.ShortTag() != b.ShortTag() || len(a.Content) != len(b.Content) {
		return false
	}
	for i := range a.Content {
		if !same(a.Content[i], b.Content[i]) {
			return false
		}
	}
	return true
}

func sameComments(a, b *yaml.Node) bool {
	if a.HeadComment != b.HeadComment || a.LineComment != b.LineComment || a.FootComment != b.FootComment {
		return false
	}
	for i := range a.Content {
		if !sameComments(a.Content[i], b.Content[i]) {
			return false
		}
	}
	return true
}
