// Package proxies presents the configured order and the current Mihomo
// snapshot side by side. A display change never edits either of them.
package proxies

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"nelan/internal/mihomo"
	"nelan/internal/profile"
	"nelan/internal/traffic"
)

// A name can occur in several groups, even twice in one group. A negative
// index denotes a runtime-only membership, never an invented YAML location.
// An empty name identifies the header. The empty group is for loose nodes.
type item struct {
	group, name string
	index       int
}

type section struct {
	profile.Group
	items  []item
	active map[string]bool // members actually reported by the core
}

type catalog struct {
	document *profile.Document
	live     map[string]mihomo.Proxy
	order    []string
	groups   map[string]*section
	nodes    map[string]profile.Proxy
}

func indexDocument(d *profile.Document, live map[string]mihomo.Proxy) *catalog {
	c := &catalog{document: d, live: live, groups: make(map[string]*section), nodes: make(map[string]profile.Proxy)}
	if d == nil {
		return c
	}
	used := make(map[string]bool)
	for _, g := range d.Groups {
		s := &section{Group: g, active: make(map[string]bool)}
		c.order = append(c.order, g.Name)
		c.groups[g.Name] = s
		inFile := make(map[string]bool, len(g.Members))
		for i, m := range g.Members {
			s.items = append(s.items, item{g.Name, m.Name, i})
			inFile[m.Name], used[m.Name] = true, true
		}
		// All also contains explicit members. It is the only evidence of
		// provider and include-all membership after the core's filters.
		for _, name := range live[g.Name].All {
			if name == "" || s.active[name] {
				continue
			}
			s.active[name], used[name] = true, true
			if !inFile[name] {
				s.items = append(s.items, item{g.Name, name, -1})
			}
		}
	}
	loose := &section{}
	for _, n := range d.Proxies {
		c.nodes[n.Name] = n
		if !used[n.Name] {
			loose.items = append(loose.items, item{name: n.Name, index: -1})
		}
	}
	if len(loose.items) != 0 {
		c.order = append(c.order, "")
		c.groups[""] = loose
	}
	return c
}

func (c *catalog) reference(id item) profile.Location {
	if g := c.groups[id.group]; g != nil && id.index >= 0 && id.index < len(g.Members) {
		if m := g.Members[id.index]; m.Name == id.name {
			return m.Location
		}
	}
	return profile.Location{}
}

func (c *catalog) definition(name string) profile.Location {
	if g := c.groups[name]; g != nil {
		return g.Location
	}
	return c.nodes[name].Location
}

// A provider-only group can report a name also defined elsewhere in YAML.
// Without a membership reference or include-all-proxies, the shared name
// does not bind that member to the local definition or its verified facts.
func (c *catalog) localNode(id item) profile.Proxy {
	n := c.nodes[id.name]
	if g := c.groups[id.group]; g != nil && id.group != "" && id.index < 0 && !g.IncludeAll && !g.IncludeAllProxies {
		return profile.Proxy{}
	}
	return n
}

func (c *catalog) memberDefinition(id item) profile.Location {
	if c.groups[id.name] != nil {
		return c.definition(id.name)
	}
	return c.localNode(id).Location
}

func (c *catalog) conflictingSource(id item) bool {
	return id.index < 0 && c.nodes[id.name].Name != "" && c.localNode(id).Name == ""
}

// resolve scrolls to the first matching row in file order. It does not
// locate a YAML field. A stale group must never lead to an unrelated row.
func (c *catalog) resolve(group, name string) (item, bool) {
	if group == "" && name != "" {
		if c.groups[name] != nil {
			return item{group: name}, true
		}
		for _, key := range c.order {
			if id, ok := c.find(key, name); ok {
				return id, true
			}
		}
	}
	if id, ok := c.find(group, name); ok {
		return id, true
	}
	// Connection links may give us the outer group and the final node.
	// Follow only reported group choices, never another unrelated group
	// that happens to contain a same-named node.
	seen := make(map[string]bool)
	for group != "" && !seen[group] {
		seen[group] = true
		g, next := c.groups[group], c.live[group].Now
		if g == nil || !g.active[next] || c.groups[next] == nil {
			break
		}
		if id, ok := c.find(next, name); ok {
			return id, true
		}
		group = next
	}
	return item{}, false
}

func (c *catalog) find(group, name string) (item, bool) {
	if g := c.groups[group]; g != nil {
		if name == "" {
			return item{group: group}, true
		}
		for _, id := range g.items {
			if id.name == name {
				return id, true
			}
		}
	}
	return item{}, false
}

func (c *catalog) current(id item) bool {
	return id.group != "" && id.name != "" && c.live[id.group].Now == id.name
}

func (c *catalog) selectionProblem(group string) string {
	g, live := c.groups[group], c.live[group]
	switch {
	case g == nil || !strings.EqualFold(g.Type, "select"):
		return "仅手动选择组可用，其他策略由内核处理"
	case len(live.All) == 0:
		return "内核未报告组成员"
	case live.Name != "" && live.Name != group || !strings.EqualFold(live.Type, "selector") && !strings.EqualFold(live.Type, "select"):
		return "内核未确认手动选择组"
	case live.Now == "" || !g.active[live.Now]:
		return "内核未确认当前线路"
	}
	return ""
}

func (c *catalog) selectable(id item) bool {
	return c.selectionProblem(id.group) == "" && c.groups[id.group].active[id.name] && !c.current(id)
}

func (c *catalog) kind(name string) string {
	if g := c.groups[name]; g != nil {
		return "策略组 · " + g.Type
	}
	if n, ok := c.nodes[name]; ok {
		return n.Type
	}
	if isBuiltin(name) {
		return "内置策略"
	}
	return cmp.Or(c.live[name].Type, "类型未知")
}

// path follows choices reported in this snapshot and explicit dialer-proxy
// references. It describes dependencies, never a measured connection path.
func (c *catalog) path(name string) string {
	seen := make(map[string]bool)
	var path strings.Builder
	for name != "" {
		if seen[name] {
			path.WriteString("循环引用")
			break
		}
		seen[name] = true
		path.WriteString(name)
		if c.groups[name] != nil || len(c.live[name].All) > 0 {
			name = c.live[name].Now
			path.WriteString(" → ")
			if name == "" {
				path.WriteString("未报告选择")
			}
		} else {
			name = c.nodes[name].DialerProxy
			if name != "" {
				path.WriteString(" 经 ")
			}
		}
	}
	return path.String()
}

func activeCounts(records []traffic.Record) map[string]int {
	counts := make(map[string]int)
	for _, r := range records {
		if r.State != traffic.Active {
			continue
		}
		for i, name := range r.Chain {
			if name != "" && !slices.Contains(r.Chain[:i], name) {
				counts[name]++
			}
		}
	}
	return counts
}

// A row holds a header or one strip of cards. This lets the same virtual
// list serve the compact view and arbitrarily large provider groups.
type row struct {
	cells [3]item
	cols  int
}

func (r row) key() item    { return r.cells[0] }
func (r row) header() bool { return r.cols == 0 }

func (r row) contains(id item) bool {
	return id == r.key() || id.name != "" && slices.Contains(r.cells[:r.cols], id)
}

type filter struct {
	conditions
	facts   localFacts
	query   string
	columns int
	folded  func(string) bool
	delay   func(string) time.Duration // nil retains file order
}

func (c *catalog) rows(f filter) []row {
	q := strings.ToLower(strings.TrimSpace(f.query))
	filtered := f.conditions != (conditions{})
	var rows []row
	for _, name := range c.order {
		g := c.groups[name]
		whole := q == "" || matches(q, name, g.Type) || slices.ContainsFunc(g.Use, func(m profile.Member) bool { return matches(q, m.Name) })
		header := row{cells: [3]item{{group: name}}}
		if q == "" && !filtered && f.folded != nil && f.folded(name) {
			rows = append(rows, header)
			continue
		}
		ids := g.items
		if !whole || filtered {
			ids = nil
			for _, id := range g.items {
				n := c.localNode(id)
				if f.accepts(id.name, n, f.facts[n.Location]) && (whole || matches(q, id.name, c.kind(id.name), n.Server, n.DialerProxy)) {
					ids = append(ids, id)
				}
			}
			if len(ids) == 0 {
				continue
			}
		}
		if f.delay != nil {
			if whole && !filtered {
				ids = slices.Clone(ids)
			}
			slices.SortStableFunc(ids, func(a, b item) int {
				x, y := f.delay(a.name), f.delay(b.name)
				if x <= 0 || y <= 0 {
					return cmp.Compare(max(y, 0), max(x, 0))
				}
				return cmp.Compare(x, y)
			})
		}
		rows = append(rows, header)
		cols := max(1, min(f.columns, len(header.cells)))
		for strip := range slices.Chunk(ids, cols) {
			r := row{cols: cols}
			copy(r.cells[:], strip)
			rows = append(rows, r)
		}
	}
	return rows
}

func matches(q string, fields ...string) bool {
	for _, field := range fields {
		if strings.Contains(strings.ToLower(field), q) {
			return true
		}
	}
	return false
}

func (g *section) candidates(except string, running bool) string {
	var names []string
	count := 0
	for _, id := range g.items {
		if id.name != except && (!running || g.active[id.name]) {
			count++
			if len(names) < 6 {
				names = append(names, id.name)
			}
		}
	}
	if count == 0 {
		if except == "" {
			return "暂无成员"
		}
		return "无其他成员"
	}
	if count > len(names) {
		names = append(names, fmt.Sprintf("等 %d 项", count))
	}
	return strings.Join(names, "、")
}

// The proxy snapshot does not identify the provider of an individual
// runtime member. Link to the actual group inputs without inventing a
// member reference or attributing it to any one provider.
type sourceLink struct {
	label string
	loc   profile.Location
}

func (c *catalog) sources(group string) []sourceLink {
	g := c.groups[group]
	if g == nil || group == "" || c.document == nil {
		return nil
	}
	var links []sourceLink
	add := func(enabled bool, field, label string) {
		if enabled {
			if loc, ok := c.document.Locate(g.Path + "." + field); ok {
				links = append(links, sourceLink{label, loc})
			}
		}
	}
	add(len(g.Use) > 0, "use", "提供方引用")
	add(g.IncludeAll, "include-all", "自动包含声明")
	add(g.IncludeAllProviders, "include-all-providers", "全部提供方声明")
	add(g.IncludeAllProxies, "include-all-proxies", "全部节点声明")
	return links
}
