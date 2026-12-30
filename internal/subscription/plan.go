package subscription

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// Link is an approved association, not a second configuration. No passwords,
// server values or proxy definitions are needed to recognize a local edit.
type Link struct {
	SourceID, Remote, Name, Alias  string
	Endpoint, Original, Hash, Body string
	Position                       int // One-based position in the last approved proxies sequence.
}

func endpointID(n *yaml.Node) string {
	return digest([]byte(strings.Join([]string{field(n, "type"), field(n, "server"), field(n, "port")}, "\x00")))
}

func association(id string, remote, local *yaml.Node, alias string) Link {
	return Link{SourceID: id, Remote: field(remote, "name"), Name: field(local, "name"), Alias: alias,
		Endpoint: endpointID(remote), Original: fingerprint(remote, true), Hash: fingerprint(local, false), Body: fingerprint(local, true)}
}

type Action string

const (
	Keep     Action = "保留本地"
	Adopt    Action = "采用订阅"
	Rename   Action = "另存为"
	Drop     Action = "移除组内引用"
	Retarget Action = "替换引用"
	Delete   Action = "删除节点"
)

type Decision struct {
	Action Action
	Name   string
}

type Conflict struct {
	ID, SourceID, Name, Reason, Other, Suggested string
	Actions                                      []Action
	References                                   []string
}

type Change struct {
	SourceID, Name, Previous, Kind string
	From, To                       int // one-based, zero when absent
	References                     []string
}

type PlanOptions struct {
	Decisions map[string]Decision
	// NodesOnly ignores the first source's non-node modules even when starting
	// an empty workspace. Existing configurations always use nodes only.
	NodesOnly   bool
	Deduplicate bool
	Template    Policy
	// Used only to seed an empty workspace with a new template. A complete
	// import or a refresh always keeps the document's own listener settings.
	TemplatePort uint16
	// Verified attributes are keyed by Route.ID, never inferred from names.
	Verified map[string]Facts
}

type Route struct {
	ID, SourceID, Name, Relay string
}

func routeID(source string, n *yaml.Node) string {
	return digest([]byte(source + "\x00" + fingerprint(n, true)))
}

func (b *Batch) Routes() []Route {
	var routes []Route
	for _, p := range b.feeds {
		for _, it := range p.items {
			routes = append(routes, Route{routeID(p.source.ID, it.node), p.source.ID, field(it.node, "name"), field(it.node, "dialer-proxy")})
		}
	}
	return routes
}

// Proposal.Raw is nil while any conflict remains. Its links become the new
// baseline only after the workspace confirms the exact candidate.
type Proposal struct {
	Raw       []byte
	Base      string
	Mode      string
	Conflicts []Conflict
	Changes   []Change
	Links     []Link
	Notes     []string
}

const (
	DefaultMixedPort = 7890
	Initialize       = "以完整 YAML 建立配置"
	Template         = "使用新手模板"
	Update           = "仅更新节点"
)

type tracked struct {
	Link
	used, ambiguous bool
}

type merger struct {
	opt              PlanOptions
	result           Proposal
	root             *yaml.Node
	old              []*tracked
	byRemote, byBody map[string][]*tracked
	byName           map[string]*yaml.Node
	localByBody      map[string][]*yaml.Node
	owners           map[string]string
	refs             map[string][]reference
	replacements     map[string]string
	originalOrder    map[string]int
	selected         map[string]bool
	// Stored by local name so new and existing nodes share the same ordering
	// and group assignment logic without touching unrelated rows.
	members map[string][]string
	added   map[string][]*yaml.Node
	removed map[*yaml.Node]bool
	seen    map[string]string
	sorted  map[string]bool
}

func (b *Batch) Plan(current []byte, baseline []Link, opt PlanOptions) (*Proposal, error) {
	if b == nil || len(b.feeds) == 0 {
		return nil, errors.New("尚未读取来源")
	}
	m := &merger{opt: opt, result: Proposal{Base: digest(current), Mode: Update},
		byRemote: map[string][]*tracked{}, byBody: map[string][]*tracked{}, localByBody: map[string][]*yaml.Node{},
		owners: map[string]string{}, refs: map[string][]reference{}, replacements: map[string]string{}, originalOrder: map[string]int{},
		selected: map[string]bool{}, members: map[string][]string{}, added: map[string][]*yaml.Node{}, removed: map[*yaml.Node]bool{},
		seen: map[string]string{}, sorted: map[string]bool{}}
	seed := current
	first := b.feeds[0]
	if len(bytes.TrimSpace(current)) == 0 {
		baseline = nil
		if first.input.kind == FullConfig && !opt.NodesOnly {
			m.result.Mode = Initialize
			m.result.Notes = append(m.result.Notes, "首次采用第一份完整配置。后续更新只处理节点及明确指定的组和引用。")
			seed = first.input.raw
			for _, n := range first.input.nodes {
				baseline = append(baseline, association(first.source.ID, n, n, ""))
			}
		} else {
			m.result.Mode = Template
			if m.opt.TemplatePort == 0 {
				m.opt.TemplatePort = DefaultMixedPort
			}
			seed = fmt.Appendf(nil, "mixed-port: %d\nallow-lan: false\nmode: rule\nproxies: []\n", m.opt.TemplatePort)
		}
	}
	orig, err := document(seed)
	if err != nil {
		return nil, err
	}
	m.root = clone(orig)
	m.byName, err = definitions(m.root)
	if err != nil {
		return nil, err
	}
	list, _ := sequenceField(m.root, "proxies")
	for i, n := range list {
		name := field(n, "name")
		m.originalOrder[name] = i + 1
		key := fingerprint(n, true)
		m.localByBody[key] = append(m.localByBody[key], n)
	}
	refs, err := references(m.root)
	if err != nil {
		return nil, err
	}
	for _, r := range refs {
		m.refs[r.target] = append(m.refs[r.target], r)
	}
	for _, p := range b.feeds {
		m.selected[p.source.ID] = true
	}
	for _, link := range baseline {
		if m.owners[link.Name] != "" {
			return nil, errors.New("来源记录重复，请检查历史基线")
		}
		m.owners[link.Name] = link.SourceID
		if !m.selected[link.SourceID] {
			m.result.Links = append(m.result.Links, link)
			continue
		}
		old := &tracked{Link: link}
		m.old = append(m.old, old)
		prefix := link.SourceID + "\x00"
		m.byRemote[prefix+link.Remote] = append(m.byRemote[prefix+link.Remote], old)
		m.byBody[prefix+link.Original] = append(m.byBody[prefix+link.Original], old)
	}
	for i, p := range b.feeds {
		if p.input.noList && slices.ContainsFunc(m.old, func(link *tracked) bool { return link.SourceID == p.source.ID }) {
			return nil, errors.New("此来源不再包含 proxies 列表，无法确认是否应删除原节点")
		}
		for _, step := range b.Reports[i].Steps {
			if step.Operation == "sort" {
				m.sorted[p.source.ID] = true
			}
		}
		for _, it := range p.items {
			if err := m.accept(p.source.ID, it, fmt.Sprintf("in-%d-%d", i, it.original)); err != nil {
				return nil, err
			}
		}
	}
	for i, old := range m.old {
		if old.used {
			continue
		}
		if err := m.remove(old, fmt.Sprintf("out-%d", i)); err != nil {
			return nil, err
		}
	}
	if len(m.result.Conflicts) > 0 {
		return &m.result, nil
	}
	if err := m.arrange(b.feeds); err != nil {
		return nil, err
	}
	if err := m.bindRelays(); err != nil {
		return nil, err
	}
	if err := applyReferences(m.root, m.replacements); err != nil {
		return nil, err
	}
	if m.result.Mode == Template {
		if err := m.template(); err != nil {
			return nil, err
		}
	}
	if err := m.groups(b.feeds); err != nil {
		return nil, err
	}
	if err := validateReferences(m.root); err != nil {
		return nil, err
	}
	m.finalizeLinks(orig)
	if m.result.Mode == Template {
		text, err := encode(m.root, false)
		if err != nil {
			return nil, err
		}
		m.result.Raw = []byte(text + "\n")
		check, err := document(m.result.Raw)
		if err != nil || !equal(m.root, check) {
			return nil, errLayout
		}
	} else {
		m.result.Raw, err = editYAML(seed, orig, m.root)
		if err != nil {
			return nil, err
		}
	}
	for _, k := range []string{"proxy-providers", "rule-providers", "geox-url", "external-ui-url"} {
		if value(m.root, k) != nil {
			m.result.Notes = append(m.result.Notes, k+" 引用外部资源，内核可能自行获取或更新。")
		}
	}
	return &m.result, nil
}

func (m *merger) find(id string, raw *yaml.Node) (*tracked, bool) {
	prefix := id + "\x00"
	exact := m.byBody[prefix+fingerprint(raw, true)]
	byName := m.byRemote[prefix+field(raw, "name")]
	if len(exact) == 1 && !exact[0].used && (len(byName) == 0 || slices.Contains(byName, exact[0])) {
		return exact[0], false
	}
	if len(byName) == 1 && !byName[0].used {
		link := byName[0]
		if link.Original == fingerprint(raw, true) {
			return link, false
		}
		return link, link.Endpoint != endpointID(raw) || field(raw, "server") == "" || field(raw, "port") == ""
	}
	for _, link := range byName {
		link.ambiguous = true
	}
	for _, link := range exact {
		link.ambiguous = true
	}
	return nil, len(byName) > 0 || len(exact) > 1
}

func (m *merger) paths(name string) []string {
	var paths []string
	for _, ref := range m.refs[name] {
		paths = append(paths, ref.path)
	}
	return paths
}

func (m *merger) reserved(name string) bool {
	return builtin(name) || m.result.Mode == Template && (name == MainGroup || name == AutoGroup)
}

func (m *merger) resolve(c Conflict) (Decision, error) {
	d := m.opt.Decisions[c.ID]
	if d.Action == "" {
		m.result.Conflicts = append(m.result.Conflicts, c)
		return Decision{}, nil
	}
	if !slices.Contains(c.Actions, d.Action) {
		return Decision{}, errors.New("冲突已变化，请重新选择处理方式")
	}
	d.Name = strings.TrimSpace(d.Name)
	switch d.Action {
	case Rename:
		if !validName(d.Name) || m.reserved(d.Name) || m.byName[d.Name] != nil || m.owners[d.Name] != "" {
			return Decision{}, errors.New("另存名称无效或已占用")
		}
	case Retarget:
		if !validName(d.Name) || d.Name == c.Name || (m.byName[d.Name] == nil && !builtin(d.Name)) {
			return Decision{}, errors.New("请指定一个有效且不同的替代出口")
		}
	}
	return d, nil
}

func (m *merger) accept(id string, it item, key string) error {
	old, uncertain := m.find(id, it.raw)
	var local *yaml.Node
	desired := clone(it.node)
	desired.Line, desired.Column = 0, 0
	alias, previous, reason := "", "", ""
	if old != nil {
		old.used = true
		previous = old.Name
		local = m.byName[previous]
		if m.originalOrder[previous] == 0 {
			local = nil
		}
		if local == nil {
			reason = "本地已删除或改名"
			if candidates := m.localByBody[old.Body]; len(candidates) == 1 && m.owners[field(candidates[0], "name")] == "" {
				local = candidates[0]
				previous = field(local, "name")
			}
		} else if fingerprint(local, false) != old.Hash {
			reason = "本地节点有手工修改"
		}
		alias = old.Alias
		if alias != "" {
			put(desired, "name", alias)
		}
	}
	if uncertain && reason == "" {
		reason = "名称相同，但无法确认节点身份"
	}
	name := field(desired, "name")
	body := fingerprint(desired, true)
	if m.opt.Deduplicate && old == nil && m.seen[body] != "" {
		existing := m.seen[body]
		m.members[id] = append(m.members[id], existing)
		m.result.Changes = append(m.result.Changes, Change{SourceID: id, Name: name, Previous: existing, Kind: "跨源去重"})
		return nil
	}
	reserved := m.owners[name] != "" && (old == nil || old.Name != name)
	collision := m.byName[name] != nil && m.byName[name] != local || m.reserved(name) || reserved
	if collision {
		reason = "与已有节点、组或保留名称重名"
	}
	if reason != "" {
		actions := []Action{Keep, Rename}
		if old != nil && !collision {
			actions = append(actions, Adopt)
		}
		conflict := Conflict{ID: key, SourceID: id, Name: name, Reason: reason, Actions: actions, Other: m.owners[name], References: m.paths(previous)}
		if collision {
			conflict.References = m.paths(name)
		}
		for suffix := 2; ; suffix++ {
			conflict.Suggested = fmt.Sprintf("%s (%d)", name, suffix)
			if m.byName[conflict.Suggested] == nil && m.owners[conflict.Suggested] == "" {
				break
			}
		}
		d, err := m.resolve(conflict)
		if err != nil {
			return err
		}
		switch d.Action {
		case "":
			return nil
		case Keep:
			m.result.Changes = append(m.result.Changes, Change{SourceID: id, Name: name, Previous: previous, Kind: "保留本地"})
			return nil
		case Rename:
			name, alias = d.Name, d.Name
			put(desired, "name", name)
			local = nil
			previous = ""
		}
	}
	change := Change{SourceID: id, Name: name, Previous: previous, From: m.originalOrder[previous], References: m.paths(previous)}
	if local != nil {
		alignMappingOrder(local, desired)
		changed := !equal(local, desired)
		if changed && (anchored(local) || anchored(desired)) {
			return errLayout
		}
		desired.Line, desired.Column = local.Line, local.Column
		*local = *desired
		if name != previous {
			m.replacements[previous] = name
		}
		if changed {
			change.Kind = "修改"
		} else if m.result.Mode == Initialize {
			change.Kind = "导入"
		}
	} else {
		if anchored(desired) {
			return errLayout
		}
		m.added[id] = append(m.added[id], desired)
		local = desired
		change.Kind = "新增"
	}
	if change.Kind != "" {
		m.result.Changes = append(m.result.Changes, change)
	}
	m.byName[name] = local
	m.owners[name] = id
	m.members[id] = append(m.members[id], name)
	m.seen[body] = name
	m.result.Links = append(m.result.Links, association(id, it.raw, local, alias))
	return nil
}

func (m *merger) remove(old *tracked, key string) error {
	name := old.Name
	local := m.byName[name]
	if local == nil || m.originalOrder[name] == 0 {
		return nil
	}
	paths := m.paths(name)
	change := Change{SourceID: old.SourceID, Name: name, Previous: name, Kind: "删除", From: m.originalOrder[name], References: paths}
	if len(paths) > 0 || fingerprint(local, false) != old.Hash || old.ambiguous {
		c := Conflict{ID: key, SourceID: old.SourceID, Name: name, Reason: "来源已移除，本地仍有手改", Actions: []Action{Keep}, References: paths}
		if old.ambiguous {
			c.Reason = "来源身份不唯一，无法确认原节点是否移除"
		}
		if len(paths) > 0 {
			c.Reason = "来源已移除，仍有引用"
			c.Actions = append(c.Actions, Retarget)
			if !slices.ContainsFunc(m.refs[name], func(r reference) bool { return r.list == nil || len(r.list.Content) <= 1 }) {
				c.Actions = append(c.Actions, Drop)
			}
		} else {
			c.Actions = append(c.Actions, Delete)
		}
		d, err := m.resolve(c)
		if err != nil {
			return err
		}
		switch d.Action {
		case "":
			return nil
		case Keep:
			change.Kind = "保留本地"
			m.result.Changes = append(m.result.Changes, change)
			return nil
		case Retarget:
			m.replacements[name] = d.Name
		case Drop:
			m.replacements[name] = ""
		}
	}
	if anchored(local) {
		return errLayout
	}
	m.removed[local] = true
	m.result.Changes = append(m.result.Changes, change)
	return nil
}
