package proxies

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"nelan/internal/subscription"
)

const (
	samplesPerNode = 3
	probeWorkers   = 4
	sampleTimeout  = 10 * time.Second
	roundTimeout   = 3 * time.Minute
)

type candidate struct {
	subscription.Observation
	excluded string
	score    float64
}

// File order breaks ties. A name occurring more than once is one runtime
// endpoint, and a group is never probed as a substitute for a leaf node.
type selectionScope struct {
	group, version, from string
	members              []string
	policy               subscription.Policy
	items                []candidate
	eligible             int
}

func (c *catalog) scope(group string, policy subscription.Policy, facts localFacts) *selectionScope {
	if c.selectionProblem(group) != "" {
		return nil
	}
	g, live := c.groups[group], c.live[group]
	plan := &selectionScope{group: group, version: c.version(), from: live.Now, members: slices.Clone(live.All), policy: policy}
	seen := make(map[string]bool, len(g.items))
	for _, id := range g.items {
		if seen[id.name] {
			continue
		}
		seen[id.name] = true
		node := c.localNode(id)
		o := subscription.Observation{Name: id.name, Type: c.live[id.name].Type, Relay: node.DialerProxy,
			RelayUnknown: node.Name == "", Facts: facts[node.Location]}
		reason := c.exclusion(group, o, policy)
		plan.items = append(plan.items, candidate{Observation: o, excluded: reason})
		if reason == "" {
			plan.eligible++
		}
	}
	return plan
}

func groupProtocol(kind string) bool {
	switch strings.ToLower(strings.ReplaceAll(kind, "-", "")) {
	case "select", "selector", "urltest", "fallback", "loadbalance", "relay":
		return true
	}
	return false
}

func (c *catalog) exclusion(group string, o subscription.Observation, policy subscription.Policy) string {
	live := c.live[o.Name]
	switch {
	case !c.groups[group].active[o.Name]:
		return "内核未加载此成员"
	case c.groups[o.Name] != nil || live.All != nil || groupProtocol(o.Type):
		return "嵌套策略组，由内核选路"
	case isBuiltin(o.Name) || o.Name == "." || o.Name == "..":
		return "不是代理节点"
	case o.Type == "":
		return "内核未报告节点类型"
	case live.Name != "" && live.Name != o.Name || o.RelayUnknown && c.nodes[o.Name].Name != "":
		return "无法核实同名节点来源"
	}
	if n, ok := c.nodes[o.Name]; ok && !concrete(n) {
		return "无法确认代理节点定义"
	}
	return policy.Exclusion(o)
}

// Delay and Alive fluctuate with each poll. Only the approved identities,
// choices and hard constraints must stay unchanged throughout a run.
func (plan *selectionScope) valid(c *catalog, facts localFacts, expected string) bool {
	if plan == nil || c.version() != plan.version || c.selectionProblem(plan.group) != "" {
		return false
	}
	g := c.live[plan.group]
	if g.Now != expected || !slices.Equal(g.All, plan.members) {
		return false
	}
	for _, row := range plan.items {
		live := c.live[row.Name]
		if row.Type != live.Type || !row.RelayUnknown && row.Facts != facts[c.nodes[row.Name].Location] ||
			row.excluded == "" && (live.All != nil || live.Name != "" && live.Name != row.Name) {
			return false
		}
	}
	return true
}

type delayFunc func(context.Context, string, string, bool) (map[string]time.Duration, error)

// Each worker takes a whole node so that successive samples are ordered.
// Progress can arrive from several workers and must be posted to the UI.
func (plan *selectionScope) measure(ctx context.Context, target string, delay delayFunc, progress func(int)) []candidate {
	rows := slices.Clone(plan.items)
	var next, done atomic.Int64
	var wg sync.WaitGroup
	for range min(probeWorkers, plan.eligible) {
		wg.Go(func() {
			for ctx.Err() == nil {
				i := int(next.Add(1)) - 1
				if i >= len(rows) {
					return
				}
				if rows[i].excluded != "" {
					continue
				}
				measureNode(ctx, &rows[i].Observation, target, delay)
				if progress != nil && ctx.Err() == nil {
					progress(int(done.Add(1)))
				}
			}
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil // never select from a partial window
	}
	return rows
}

func measureNode(ctx context.Context, o *subscription.Observation, target string, delay delayFunc) {
	var previous, total, jitter time.Duration
	for range samplesPerNode {
		if ctx.Err() != nil {
			return
		}
		attempt, cancel := context.WithTimeout(ctx, sampleTimeout)
		result, err := delay(attempt, o.Name, target, false)
		d := result[o.Name]
		ok := err == nil && attempt.Err() == nil && d > 0 && d <= sampleTimeout
		cancel()
		o.Samples++
		if !ok {
			o.Failures++
			continue
		}
		total += d
		if previous > 0 {
			jitter += (d - previous).Abs()
		}
		previous = d
	}
	success := o.Samples - o.Failures
	if success > 0 {
		o.Latency = total / time.Duration(success)
	}
	// One success does not establish zero jitter.
	if success >= 2 {
		o.Available = true
		o.Jitter = jitter / time.Duration(success-1)
	}
}

// Only the measurements authorized at review enter Choose. Keep excluded
// rows alongside the resulting assessments for an auditable, ordered list.
func (plan *selectionScope) choose(now time.Time, previous subscription.Selection, rows []candidate) subscription.Selection {
	obs := make([]subscription.Observation, 0, plan.eligible)
	for _, r := range rows {
		if r.excluded == "" {
			obs = append(obs, r.Observation)
		}
	}
	choice, err := subscription.Choose(now, plan.policy, obs, previous)
	if err != nil && choice.Reason == "" {
		return subscription.Selection{At: now, Reason: "候选身份不明确，未切换"}
	}
	j := 0
	for i := range rows {
		row := &rows[i]
		if row.excluded != "" {
			continue
		}
		a := choice.Candidates[j]
		j++
		row.score, row.excluded = a.Score, a.Excluded
		if !row.Available {
			row.excluded = "成功样本不足 2 次"
		}
	}
	return choice
}

func (row candidate) summary() string {
	if row.Samples == 0 {
		return "未测量"
	}
	latency, jitter := "未知", "未知"
	if row.Latency > 0 {
		latency = fmt.Sprintf("%.1f ms", float64(row.Latency)/float64(time.Millisecond))
	}
	if row.Available {
		jitter = fmt.Sprintf("%.1f ms", float64(row.Jitter)/float64(time.Millisecond))
	}
	return fmt.Sprintf("均值 %s · 失败 %d/%d · 抖动 %s", latency, row.Failures, row.Samples, jitter)
}
