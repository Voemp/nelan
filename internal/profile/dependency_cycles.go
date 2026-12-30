package profile

import "context"

// markCycles uses both existing adjacency lists for two iterative DFS passes
// (Kosaraju). Only edges within the same strongly connected component close a
// cycle. A rule pointing into that component is not itself part of the loop.
// Work and space stay linear, even with deep chains and shared destinations.
func (g *DependencyGraph) markCycles(ctx context.Context) bool {
	type frame struct{ node, next int }
	seen := make([]bool, len(g.Nodes))
	order := make([]int, 0, len(g.Nodes))
	var stack []frame
	for root := range g.Nodes {
		if seen[root] {
			continue
		}
		seen[root] = true
		stack = append(stack, frame{node: root})
		for len(stack) > 0 {
			if ctx.Err() != nil {
				return false
			}
			f := &stack[len(stack)-1]
			out := g.Nodes[f.node].Out
			if f.next == len(out) {
				order = append(order, f.node)
				stack = stack[:len(stack)-1]
				continue
			}
			to := g.Links[out[f.next]].To
			f.next++
			if to >= 0 && !seen[to] {
				seen[to] = true
				stack = append(stack, frame{node: to})
			}
		}
	}

	component := make([]int, len(g.Nodes))
	var pending []int
	for i := len(order) - 1; i >= 0; i-- {
		if ctx.Err() != nil {
			return false
		}
		root := order[i]
		if component[root] != 0 {
			continue
		}
		component[root] = root + 1
		pending = append(pending, root)
		for len(pending) > 0 {
			id := pending[len(pending)-1]
			pending = pending[:len(pending)-1]
			for _, edge := range g.Nodes[id].In {
				r := &g.Links[edge]
				if component[r.From] == 0 {
					component[r.From] = root + 1
					pending = append(pending, r.From)
				}
				r.Cycle = component[r.From] == root+1
			}
		}
	}
	return ctx.Err() == nil
}
