package subscription

import (
	"errors"
	"slices"

	"gopkg.in/yaml.v3"
)

// Resolve an incoming relay in the namespace of the source that declared
// it. If "hub" collides with a manual node and is imported as "hub (2)",
// the incoming chain must not silently start using the manual node.
func (m *merger) bindRelays() error {
	aliases := map[string]string{}
	for _, link := range m.result.Links {
		key := link.SourceID + "\x00" + link.Remote
		if prev, ok := aliases[key]; ok && prev != link.Name {
			aliases[key] = ""
		} else {
			aliases[key] = link.Name
		}
	}
	for _, link := range m.result.Links {
		if !m.selected[link.SourceID] {
			continue
		}
		n := m.byName[link.Name]
		relay := value(n, "dialer-proxy")
		if relay == nil {
			continue
		}
		name, ok := aliases[link.SourceID+"\x00"+relay.Value]
		if !ok || name == relay.Value {
			continue
		}
		if name == "" {
			return errors.New("同一来源存在同名中转，请在处理脚本中明确指定 dialer-proxy")
		}
		if anchored(relay) {
			return errLayout
		}
		relay.Value = name
	}
	return nil
}

// Reference changes are part of the approved node. A later refresh must not
// report them as manual edits, nor claim unrelated user edits as ours.
func (m *merger) finalizeLinks(orig *yaml.Node) {
	before, _ := definitions(orig)
	positions := map[string]int{}
	nodes, _ := sequenceField(m.root, "proxies")
	for i, n := range nodes {
		positions[field(n, "name")] = i + 1
	}
	for i, link := range m.result.Links {
		m.result.Links[i].Position = positions[link.Name]
		n := m.byName[link.Name]
		if n == nil {
			continue
		}
		if !m.selected[link.SourceID] && (before[link.Name] == nil || fingerprint(before[link.Name], false) != link.Hash) {
			continue
		}
		m.result.Links[i].Hash = fingerprint(n, false)
		m.result.Links[i].Body = fingerprint(n, true)
	}
	slices.SortStableFunc(m.result.Links, func(a, b Link) int { return a.Position - b.Position })
	m.result.Changes = slices.DeleteFunc(m.result.Changes, func(c Change) bool {
		return c.Kind == "修改" && c.Name == c.Previous && c.From == c.To && equal(before[c.Name], m.byName[c.Name])
	})
}
