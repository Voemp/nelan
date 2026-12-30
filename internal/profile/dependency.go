package profile

import (
	"context"
	"fmt"
	"strings"
	"unicode"

	"gopkg.in/yaml.v3"
)

// DependencyGraph describes declarations in one immutable document. IDs are
// indices local to this graph. Only named objects are resolved across sections.
// A provider's payload, for example, cannot satisfy a reference to a local node.
type DependencyGraph struct {
	Nodes []DependencyNode
	Links []DependencyLink
}

// Kind is the YAML section, "collection" for shared include-all inputs, or
// "builtin" for an explicitly used core policy.
// Name and Type are display labels. Location is private editor data: its path
// can contain arbitrary YAML keys, including DNS policy patterns and URLs.
type DependencyNode struct {
	Location         `json:"-"`
	Kind, Name, Type string
	Out, In          []int // link IDs in declaration order, including repeats
}

// A link's location points to the reference, not to the target definition.
// Position is one-based in ordered lists. To == -1 means there is no static
// target. Problem also covers references which require checking in the core.
type DependencyLink struct {
	Location `json:"-"`
	From, To int
	Field    string
	Position int
	Problem  string
	Cycle    bool
}

type dependencyBuilder struct {
	DependencyGraph
	doc   *Document
	named map[string]int
}

// DependencyGraph indexes the same expanded fields as Parse. It never reads
// provider files, looks up an interface or resolves an address. Cancellation
// discards the partial graph. Parse still gates invalid documents on import.
func (d *Document) DependencyGraph(ctx context.Context) *DependencyGraph {
	if d == nil || ctx.Err() != nil {
		return nil
	}
	b := dependencyBuilder{doc: d, named: make(map[string]int)}
	for _, g := range d.Groups {
		if ctx.Err() != nil {
			return nil
		}
		b.define("proxy-groups", g.Name, g.Location)
	}
	for _, p := range d.Proxies {
		if ctx.Err() != nil {
			return nil
		}
		b.define("proxies", p.Name, p.Location)
	}
	for _, section := range []struct{ kind, prefix string }{
		{"proxy-providers", provider}, {"rule-providers", ruleSet}, {"sub-rules", subRule},
	} {
		items, _ := d.collection(section.kind, yaml.MappingNode)
		for i := 0; i < len(items); i += 2 {
			key := items[i]
			path := child(section.kind, key.Value)
			id := b.add(section.kind, dependencyLabel(key), dependencyLabel(d.node(path+".type")), b.loc(path))
			b.named[section.prefix+key.Value] = id
		}
	}
	definitions := len(b.Nodes)
	for i, g := range d.Groups {
		if ctx.Err() != nil {
			return nil
		}
		b.group(i, g)
	}
	for i, p := range d.Proxies {
		if p.DialerProxy != "" {
			b.ref(len(d.Groups)+i, "dialer-proxy", outbound, p.DialerProxy, b.loc(p.Path+".dialer-proxy"), 0)
		}
	}
	for id := len(d.Groups) + len(d.Proxies); id < definitions; id++ {
		if ctx.Err() != nil {
			return nil
		}
		obj := b.Nodes[id]
		if obj.Kind == "sub-rules" {
			// Parse already validated these, but only retains top-level Rules.
			// Reuse its rule envelope for logical conditions and trailing flags.
			rules, _ := d.rules(obj.Path, "", graph{})
			b.rules(ctx, rules, id)
		} else {
			b.provider(id, obj)
		}
	}
	b.dns()
	main, ok := b.named["rules"]
	if !ok {
		main = -1
	}
	b.rules(ctx, d.Rules, main)
	b.inbounds()
	if !b.markCycles(ctx) {
		return nil
	}
	return &b.DependencyGraph
}

// Never project server addresses, rule payloads, resolver URLs, comments or
// arbitrary mapping keys into labels. An anchor may share a secret with a
// seemingly public name. Keep the locator intact even when hiding its label.
func dependencyLabel(n *yaml.Node) string {
	if absent(n) {
		return ""
	}
	s := value(n)
	if n.Kind != yaml.ScalarNode || n.Anchor != "" || n.Style&(yaml.TaggedStyle|yaml.LiteralStyle|yaml.FoldedStyle) != 0 ||
		len(s) > 256 || strings.ContainsAny(s, ":/\\@?#=&") ||
		strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 {
		return hidden
	}
	return s
}

func (b *dependencyBuilder) loc(path string) Location {
	loc, _ := b.doc.Locate(path)
	return loc
}

func (b *dependencyBuilder) add(kind, name, typ string, loc Location) int {
	id := len(b.Nodes)
	b.Nodes = append(b.Nodes, DependencyNode{Kind: kind, Name: name, Type: typ, Location: loc})
	return id
}

func (b *dependencyBuilder) define(kind, name string, loc Location) {
	n := b.doc.node(loc.Path + ".name")
	typ := b.doc.node(loc.Path + ".type")
	b.named[outbound+name] = b.add(kind, dependencyLabel(n), dependencyLabel(typ), loc)
}

func (b *dependencyBuilder) link(from, to int, field string, loc Location, pos int) *DependencyLink {
	id := len(b.Links)
	b.Links = append(b.Links, DependencyLink{From: from, To: to, Field: field, Position: pos, Location: loc})
	b.Nodes[from].Out = append(b.Nodes[from].Out, id)
	if to >= 0 {
		b.Nodes[to].In = append(b.Nodes[to].In, id)
	}
	return &b.Links[id]
}

func (b *dependencyBuilder) ref(from int, field, prefix, name string, loc Location, pos int) *DependencyLink {
	key := prefix + name
	to, ok := b.named[key]
	if !ok && prefix == outbound {
		switch name {
		case "DIRECT", "REJECT", "REJECT-DROP", "PASS", "PASS-RULE", "COMPATIBLE", "GLOBAL":
			to, ok = b.add("builtin", name, "", Location{}), true
			b.named[key] = to
		}
	}
	if !ok {
		link := b.link(from, -1, field, loc, pos)
		link.Problem = "失效引用 · 未找到定义"
		return link
	}
	return b.link(from, to, field, loc, pos)
}

func (b *dependencyBuilder) group(id int, g Group) {
	for i, m := range g.Members {
		b.ref(id, "proxies", outbound, m.Name, m.Location, i+1)
	}
	for i, m := range g.Use {
		b.ref(id, "use", provider, m.Name, m.Location, i+1)
	}
	// A filtered group doesn't imply that any particular member survived.
	filtered := false
	for _, key := range []string{"filter", "exclude-filter", "exclude-type"} {
		filtered = filtered || value(b.doc.node(g.Path+"."+key)) != ""
	}
	for _, option := range []struct {
		field string
		on    bool
	}{{"include-all", g.IncludeAll}, {"include-all-proxies", g.IncludeAllProxies}, {"include-all-providers", g.IncludeAllProviders}} {
		if !option.on {
			continue
		}
		loc := b.loc(g.Path + "." + option.field)
		before := len(b.Links)
		if !filtered {
			if option.field != "include-all-providers" && len(b.doc.Proxies) > 0 {
				b.link(id, b.all("proxies"), option.field, loc, 0)
			}
			if option.field != "include-all-proxies" && !absent(b.doc.node("proxy-providers")) {
				b.link(id, b.all("proxy-providers"), option.field, loc, 0)
			}
		}
		if len(b.Links) == before {
			b.link(id, -1, option.field, loc, 0)
		}
	}
	if path := g.Path + ".empty-fallback"; value(b.doc.node(path)) != "" {
		r := b.ref(id, "empty-fallback", outbound, value(b.doc.node(path)), b.loc(path), 0)
		if r.To >= 0 && (b.Nodes[r.To].Kind == "proxy-groups" || b.Nodes[r.To].Kind == "builtin" && b.Nodes[r.To].Name == "GLOBAL") {
			r.Problem = "失效引用 · 空组回退不能指向策略组"
		}
	}
	if path := g.Path + ".dialer-proxy"; value(b.doc.node(path)) != "" {
		r := b.ref(id, "dialer-proxy", outbound, value(b.doc.node(path)), b.loc(path), 0)
		if r.To >= 0 {
			r.Problem = "组上声明的中转可能无效，请核对节点配置"
		}
	}
}

// Compress unfiltered include-all declarations into shared source collections.
// This detects node → group → all nodes loops without G × N memberships.
func (b *dependencyBuilder) all(section string) int {
	if id, ok := b.named[section]; ok {
		return id
	}
	title := "本地节点集合"
	if section == "proxy-providers" {
		title = "节点提供方集合"
	}
	id := b.add("collection", title, section, b.loc(section))
	b.named[section] = id
	if section == "proxies" {
		for i, p := range b.doc.Proxies {
			b.link(id, b.named[outbound+p.Name], section, p.Location, i+1)
		}
	} else {
		items, _ := b.doc.collection(section, yaml.MappingNode)
		for i := 0; i < len(items); i += 2 {
			to := b.named[provider+items[i].Value]
			b.link(id, to, section, b.Nodes[to].Location, i/2+1)
		}
	}
	return id
}

func (b *dependencyBuilder) provider(id int, obj DependencyNode) {
	// Only HTTP providers use a download route. A leftover proxy field on
	// a file or inline provider cannot close a download dependency loop.
	if path := obj.Path + ".proxy"; value(b.doc.node(obj.Path+".type")) == "http" && value(b.doc.node(path)) != "" {
		b.ref(id, "proxy", outbound, value(b.doc.node(path)), b.loc(path), 0)
	}
	if obj.Kind != "proxy-providers" {
		return
	}
	// Apply the provider's actual precedence. An explicit empty override
	// clears the dialer, even when the payload declares a different one.
	field := "dialer-proxy"
	override := !absent(b.doc.node(obj.Path + ".override.dialer-proxy"))
	if override {
		field = "override.dialer-proxy"
	}
	path := obj.Path + "." + field
	via := value(b.doc.node(path))
	if via != "" {
		b.ref(id, field, outbound, via, b.loc(path), 0)
	}
	items, _ := b.doc.collection(obj.Path+".payload", yaml.SequenceNode)
	for i, n := range items {
		if n.Kind != yaml.MappingNode {
			continue
		}
		p := item(obj.Path+".payload", i)
		member := b.add("proxies", dependencyLabel(lookup(n, "name")), dependencyLabel(lookup(n, "type")), b.loc(p))
		b.link(id, member, "payload", b.loc(p), i+1)
		if dialer := value(lookup(n, "dialer-proxy")); dialer != "" && via == "" && !override {
			b.ref(member, "dialer-proxy", outbound, dialer, b.loc(p+".dialer-proxy"), 0)
		}
	}
}

func (b *dependencyBuilder) rules(ctx context.Context, rules []Rule, parent int) {
	for i, r := range rules {
		if ctx.Err() != nil {
			return
		}
		title := fmt.Sprintf("规则 %d", i+1)
		if parent >= 0 && b.Nodes[parent].Kind == "sub-rules" {
			title = b.Nodes[parent].Name + " · " + title
		}
		typ := r.Type
		if !simpleKey.MatchString(typ) {
			typ = hidden
		}
		id := b.add("rules", title, typ, r.Location)
		if parent >= 0 {
			b.link(parent, id, "rules", r.Location, i+1)
		}
		if r.Type == "SUB-RULE" {
			b.ref(id, "SUB-RULE", subRule, r.Target, r.Location, 0)
		} else {
			b.ref(id, "target", outbound, r.Target, r.Location, 0)
		}
		switch r.Type {
		case "RULE-SET":
			b.ref(id, "RULE-SET", ruleSet, r.Payload, r.Location, 0)
		case "AND", "OR", "NOT", "SUB-RULE":
			for j, m := range nestedRuleSet.FindAllStringSubmatch(r.Payload, -1) {
				b.ref(id, "RULE-SET", ruleSet, strings.TrimSpace(m[1]), r.Location, j+1)
			}
		}
	}
}

func (b *dependencyBuilder) inbounds() {
	for _, section := range []string{"listeners", "tunnels"} {
		list, _ := b.doc.collection(section, yaml.SequenceNode)
		for i, n := range list {
			path := item(section, i)
			loc, name := b.loc(path+".proxy"), value(lookup(n, "proxy"))
			if section == "tunnels" && n.Kind == yaml.ScalarNode {
				// The compact form's fourth field is optional. The third is
				// the destination address and must never become a proxy name.
				if parts := strings.SplitN(n.Value, ",", 5); len(parts) == 4 {
					loc, name = b.loc(path), strings.TrimSpace(parts[3])
				}
			}
			if name != "" {
				id := b.add(section, fmt.Sprintf("%s %d", section, i+1), "", b.loc(path))
				b.ref(id, "proxy", outbound, name, loc, 0)
			}
		}
	}
}
