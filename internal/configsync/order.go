package configsync

import (
	"fmt"
	"slices"
	"sort"

	"gopkg.in/yaml.v3"
)

// With occurrence identities, an increasing subsequence of original positions
// gives an LCS in O(n log n) time and O(n) space, including repeated blocks.
// A tie favours earlier base entries, so [A,B] -> [B,A] moves B before A.
func moved(base, other side) map[identity]bool {
	tails := make([]int, 0, len(other.order))
	prev := make([]int, len(other.order))
	moves := make(map[identity]bool)
	for i, id := range other.order {
		pos := base.byID[id].index
		if pos == 0 {
			continue
		}
		moves[id] = true
		k := sort.Search(len(tails), func(j int) bool { return base.byID[other.order[tails[j]]].index >= pos })
		prev[i] = -1
		if k > 0 {
			prev[i] = tails[k-1]
		}
		if k == len(tails) {
			tails = append(tails, i)
		} else {
			tails[k] = i
		}
	}
	if len(tails) > 0 {
		for i := tails[len(tails)-1]; i != -1; i = prev[i] {
			delete(moves, other.order[i])
		}
	}
	return moves
}

// Compare against stable anchors, including when the middle element of a
// moved block still has its original immediate neighbours.
func neighbors(source, base, other side, moving map[identity]bool) map[identity][2]identity {
	adj := make(map[identity][2]identity)
	var prev identity
	for _, id := range source.order {
		if base.byID[id].node == nil || other.byID[id].node == nil {
			continue
		}
		if moving[id] {
			adj[id] = [2]identity{prev, {}}
		} else {
			prev = id
		}
	}
	var next identity
	for _, id := range slices.Backward(source.order) {
		if base.byID[id].node == nil || other.byID[id].node == nil {
			continue
		}
		if moving[id] {
			adj[id] = [2]identity{adj[id][0], next}
		} else {
			next = id
		}
	}
	return adj
}

func (p *Plan) compareOrder(s *section, path string, base side) {
	rm, lm := moved(base, s.remote), moved(base, s.local)
	if len(rm) == 0 && len(lm) == 0 {
		return
	}
	ln, rn := neighbors(s.local, base, s.remote, rm), neighbors(s.remote, base, s.local, rm)
	// Matching anchors alone are insufficient: both sides could have moved
	// the same block to the same place but in opposite internal order.
	var aligned []identity
	for _, id := range s.remote.order {
		if rm[id] && s.local.byID[id].node != nil && ln[id] == rn[id] {
			aligned = append(aligned, id)
		}
	}
	reversed := map[identity]bool{}
	highest, lowest := 0, len(s.local.order)+1
	for i, id := range aligned {
		rev := aligned[len(aligned)-1-i]
		a, b := s.local.byID[id].index, s.local.byID[rev].index
		if a < highest {
			reversed[id] = true
		}
		if b > lowest {
			reversed[rev] = true
		}
		highest, lowest = max(highest, a), min(lowest, b)
	}
	for _, id := range aligned {
		if reversed[id] {
			continue
		}
		delete(rm, id)
		delete(lm, id)
		l, r := s.local.byID[id], s.remote.byID[id]
		p.append(Change{Kind: Aligned, Order: true, Path: entryTitle(path, id, l, r), Line: l.line(), Before: summary(path, l), After: summary(path, r),
			RemoteLine: r.line(), From: l.index, To: r.index, Note: "顺序已一致"})
	}
	next := make([]int, len(s.remote.order))
	before := 0
	for i := len(next) - 1; i >= 0; i-- {
		id := s.remote.order[i]
		next[i] = before
		if pos := s.local.byID[id].index; pos != 0 && !rm[id] {
			before = pos
		}
	}
	previous := 0
	for i, id := range s.remote.order {
		if !rm[id] {
			if pos := s.local.byID[id].index; pos != 0 {
				previous = pos
			}
			continue
		}
		b, l, r := base.byID[id], s.local.byID[id], s.remote.byID[id]
		c := Change{Path: entryTitle(path, id, l, r), Order: true, Line: l.line(), RemoteLine: r.line(), From: l.index, To: r.index,
			BeforeIndex: next[i], Kind: Move, Before: summary(path, l), After: summary(path, r)}
		switch {
		case l.node == nil:
			c.Kind, c.Note = Conflict, "本地已删除，上游移动了此项"
		case l.ambiguous || r.ambiguous || b.ambiguous:
			c.Kind, c.Note = Conflict, "同名条目的顺序无法可靠合并"
		case reversed[id]:
			c.Kind, c.Note = Conflict, "双方移动了同一段，但段内顺序不同"
		case next[i] != 0 && previous > next[i]:
			c.Kind, c.Note = Conflict, "目标位置两侧的顺序已在本地反转"
		case lm[id] || !same(b.node, l.node) && !same(l.node, r.node):
			c.Kind, c.Note = Conflict, "本地也改动了该项或顺序，请手动核对"
		case next[i] == 0:
			c.Note = fmt.Sprintf("从第 %d 条移到末尾", l.index)
		default:
			c.Note = fmt.Sprintf("从第 %d 条移到第 %d 条之前", l.index, next[i])
		}
		s.moves[id] = p.append(c)
	}
	for _, id := range s.local.order {
		if !lm[id] || rm[id] {
			continue
		}
		l, r := s.local.byID[id], s.remote.byID[id]
		if r.node == nil {
			// A locally reordered entry cannot be silently removed.
			if k := s.edits[id]; k != 0 && p.Changes[k-1].Kind == Delete {
				p.Changes[k-1].Kind, p.Changes[k-1].Note = Conflict, "本地已移动，上游删除了此项"
			}
			continue
		}
		p.append(Change{Kind: Local, Order: true, Path: entryTitle(path, id, l, r), Line: l.line(), RemoteLine: r.line(),
			Before: summary(path, l), After: summary(path, r), From: l.index, To: r.index, Note: "保留本地顺序"})
	}
}

func (s *section) build(chosen map[int]bool, align bool) *yaml.Node {
	out := *s.local.node
	out.Content = nil
	// Pull selected moves and additions out as blocks, then place each block
	// immediately before its next surviving anchor. Unselected and local-only
	// entries are visited exactly once in their original order.
	inserts := map[identity][]identity{}
	var anchor identity
	if !align {
		for i := len(s.remote.order) - 1; i >= 0; i-- {
			id := s.remote.order[i]
			local := s.local.byID[id].node != nil
			if chosen[s.moves[id]] || !local && chosen[s.edits[id]] {
				inserts[anchor] = append(inserts[anchor], id)
			} else if local && s.moves[id] == 0 {
				anchor = id
			}
		}
	}
	emit := func(id identity) {
		l, r := s.local.byID[id], s.remote.byID[id]
		item := l
		if c := s.child[id]; c != nil {
			item.node = c.build(chosen, align)
		} else if chosen[s.edits[id]] {
			item = r
			if l.node != nil && r.node != nil {
				item.key = l.key
				v := *r.node
				if l.node.HeadComment != "" {
					v.HeadComment = l.node.HeadComment
				}
				if l.node.LineComment != "" {
					v.LineComment = l.node.LineComment
				}
				if l.node.FootComment != "" {
					v.FootComment = l.node.FootComment
				}
				item.node = &v
			}
		}
		if item.node == nil {
			return
		}
		if item.key != nil {
			out.Content = append(out.Content, item.key)
		}
		out.Content = append(out.Content, item.node)
	}
	flush := func(id identity) {
		for _, ins := range slices.Backward(inserts[id]) {
			emit(ins)
		}
	}
	for _, id := range s.local.order {
		if align && (s.filter != "" && id.name != s.filter || s.remote.byID[id].node == nil) {
			continue
		}
		flush(id)
		if !chosen[s.moves[id]] {
			emit(id)
		}
	}
	flush(identity{})
	return &out
}
