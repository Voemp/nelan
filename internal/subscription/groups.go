package subscription

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

func fieldSequence(root *yaml.Node, key string) *yaml.Node {
	list := value(root, key)
	if list == nil {
		list = sequence()
		put(root, key, list)
	}
	return list
}

func (m *merger) arrange(feeds []processed) error {
	list := value(m.root, "proxies")
	if list == nil && len(m.added) == 0 {
		return nil
	}
	list = fieldSequence(m.root, "proxies")
	list.Content = slices.DeleteFunc(list.Content, func(n *yaml.Node) bool { return m.removed[n] })
	for _, p := range feeds {
		s := p.source
		newNodes := m.added[s.ID]
		if len(newNodes) > 0 {
			at := len(list.Content)
			if s.Before != "" {
				at = slices.IndexFunc(list.Content, func(n *yaml.Node) bool { return field(n, "name") == s.Before })
				if at < 0 {
					return fmt.Errorf("%s 的插入位置不存在，请重新选择", safeLabel(s.Name))
				}
			}
			list.Content = slices.Insert(list.Content, at, newNodes...)
		}
		if m.sorted[s.ID] {
			reorder(list, m.members[s.ID], "name", m.owners, s.ID)
		}
	}
	positions := map[string]int{}
	for i, n := range list.Content {
		positions[field(n, "name")] = i + 1
	}
	seen := map[string]bool{}
	for i := range m.result.Changes {
		c := &m.result.Changes[i]
		if c.Kind != "删除" && c.Kind != "跨源去重" && c.Kind != "保留本地" {
			c.To = positions[c.Name]
			seen[c.Name] = true
		}
	}
	for _, p := range feeds {
		id := p.source.ID
		if !m.sorted[id] {
			continue
		}
		for _, name := range m.members[id] {
			if !seen[name] && m.originalOrder[name] != positions[name] && m.owners[name] == id {
				m.result.Changes = append(m.result.Changes, Change{SourceID: id, Name: name, Kind: "移动", From: m.originalOrder[name], To: positions[name], References: m.paths(name)})
			}
		}
	}
	return nil
}

// Reorder only the source's own slots, never moving a manually supplied row.
func reorder(list *yaml.Node, order []string, key string, owners map[string]string, id string) {
	rank := make(map[string]int, len(order))
	for i, name := range order {
		if owners[name] == id {
			rank[name] = i + 1
		}
	}
	name := func(n *yaml.Node) string {
		if key != "" {
			return field(n, key)
		}
		return n.Value
	}
	var nodes []*yaml.Node
	var slots []int
	for i, n := range list.Content {
		if rank[name(n)] != 0 {
			nodes = append(nodes, n)
			slots = append(slots, i)
		}
	}
	slices.SortStableFunc(nodes, func(a, b *yaml.Node) int { return rank[name(a)] - rank[name(b)] })
	for i, slot := range slots {
		list.Content[slot] = nodes[i]
	}
}

func group(name, kind string, members []string) *yaml.Node {
	g := mapping()
	put(g, "name", name)
	put(g, "type", kind)
	list := fieldSequence(g, "proxies")
	for _, member := range members {
		list.Content = append(list.Content, str(member))
	}
	return g
}

const AutoGroup = "自动选择"
const MainGroup = "代理"
const TestURL = "https://www.gstatic.com/generate_204"

func (m *merger) template() error {
	list := fieldSequence(m.root, "proxies")
	if len(list.Content) == 0 {
		return errors.New("没有可生成新手模板的节点，请检查筛选条件")
	}
	list.Style = 0
	policy := m.opt.Template
	var eligible []string
	unknown := 0
	for _, n := range list.Content {
		name := field(n, "name")
		if name == MainGroup || name == AutoGroup {
			return errors.New("节点与模板组重名，请在处理脚本中重命名")
		}
		facts := m.opt.Verified[routeID(m.owners[name], n)]
		if reason := policy.excluded(name, field(n, "type"), field(n, "dialer-proxy"), facts); reason != "" {
			if strings.Contains(reason, "未知") {
				unknown++
			}
			continue
		}
		eligible = append(eligible, name)
	}
	if len(eligible) == 0 {
		return fmt.Errorf("没有符合全部条件的节点（%d 个属性未知），未放宽限制", unknown)
	}
	groups := fieldSequence(m.root, "proxy-groups")
	if policy.Fixed == "" {
		auto := group(AutoGroup, "url-test", eligible)
		put(auto, "url", TestURL)
		put(auto, "interval", 300)
		put(auto, "tolerance", 50)
		groups.Content = append(groups.Content, auto)
		eligible = append([]string{AutoGroup}, eligible...)
		m.result.Notes = append(m.result.Notes, "自动选择使用内核 url-test，每 300 秒探测 "+TestURL+"，容差 50 毫秒。")
	}
	groups.Content = append(groups.Content, group(MainGroup, "select", eligible))
	rules := fieldSequence(m.root, "rules")
	rules.Content = []*yaml.Node{str("MATCH," + MainGroup)}
	m.result.Notes = append(m.result.Notes, fmt.Sprintf("创建“代理”选择组，默认规则 MATCH,代理。本机混合端口 %d，不启用 TUN 或系统代理。", m.opt.TemplatePort))
	if policy != (Policy{}) {
		m.result.Notes = append(m.result.Notes, fmt.Sprintf("按已确认条件固定本次组成员，%d 个节点属性未知。地区不保证固定公网 IP，后续扩充组成员需另行审阅。", unknown))
	}
	return nil
}

func (m *merger) groups(feeds []processed) error {
	byName, err := definitions(m.root)
	if err != nil {
		return err
	}
	groups := map[string]*yaml.Node{}
	current, _ := sequenceField(m.root, "proxy-groups")
	for _, g := range current {
		groups[field(g, "name")] = g
	}
	for _, p := range feeds {
		s := p.source
		members := m.members[s.ID]
		if len(members) == 0 {
			continue
		}
		for _, name := range s.Groups {
			g := groups[name]
			if m.result.Mode == Template && (name == AutoGroup || name == MainGroup) {
				return errors.New("请勿通过指定组绕过新手模板的选路条件")
			}
			if g == nil {
				if builtin(name) || byName[name] != nil {
					return errors.New("目标组名称与已有节点或保留名称冲突")
				}
				g = group(name, "select", nil)
				groups[name] = g
				list := fieldSequence(m.root, "proxy-groups")
				list.Content = append(list.Content, g)
				m.result.Notes = append(m.result.Notes, "创建手动选择组“"+safeLabel(name)+"”")
			}
			list := fieldSequence(g, "proxies")
			if list.Kind != yaml.SequenceNode {
				return errLayout
			}
			existing := map[string]bool{}
			at := len(list.Content)
			var before []string
			for i, v := range list.Content {
				if v.Value == s.Before {
					at = i
				}
				existing[v.Value] = true
				before = append(before, v.Value)
			}
			var additions []*yaml.Node
			for _, member := range members {
				if existing[member] {
					continue
				}
				existing[member] = true
				additions = append(additions, str(member))
			}
			list.Content = slices.Insert(list.Content, at, additions...)
			if m.sorted[s.ID] {
				reorder(list, members, "", m.owners, s.ID)
			}
			if len(additions) > 0 || m.sorted[s.ID] {
				var after []string
				for _, v := range list.Content {
					after = append(after, v.Value)
				}
				if !slices.Equal(before, after) {
					m.result.Notes = append(m.result.Notes, fmt.Sprintf("“%s”保持 %s 类型，从第 %d 项加入 %d 个成员，组内共 %d 项。", safeLabel(name), field(g, "type"), at+1, len(additions), len(after)))
				}
			}
		}
	}
	return nil
}
