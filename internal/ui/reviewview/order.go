package reviewview

import (
	"context"
	"fmt"

	"nelan/internal/client"
	"nelan/internal/profile"
	"nelan/internal/ui/kit"
)

// Position comparisons use profile's immutable identities. Names, scalar
// values, provider keys and raw rules never become display labels here.
type orderReport struct {
	items []finding
	moves map[[2]int]string
}

func compareOrder(ctx context.Context, r *client.Review) orderReport {
	o := orderReport{moves: make(map[[2]int]string)}
	next, old := r.Next, r.Before
	if old == nil {
		o.items = append(o.items, finding{title: "首次建立配置", badge: "顺序", tone: kit.ToneAccent,
			detail: fmt.Sprintf("候选包含 %d 条规则、%d 个策略组和 %d 个节点。按 YAML 原有顺序加载。", len(next.Rules), len(next.Groups), len(next.Proxies))})
	} else {
		o.items = append(o.items, finding{title: "与上次启用的配置比较", badge: "顺序", tone: kit.ToneAccent,
			detail: fmt.Sprintf("规则 %d → %d 条，策略组 %d → %d 个，节点 %d → %d 个。先符合条件的规则优先。", len(old.Rules), len(next.Rules), len(old.Groups), len(next.Groups), len(old.Proxies), len(next.Proxies))})
		if old.Version != next.Version {
			positions(ctx, &o, "规则", "条", old.Rules, next.Rules, func(r profile.Rule) profile.Location { return r.Location })
			positions(ctx, &o, "策略组", "个", old.Groups, next.Groups, func(g profile.Group) profile.Location { return g.Location })
			positions(ctx, &o, "节点", "个", old.Proxies, next.Proxies, func(p profile.Proxy) profile.Location { return p.Location })
			groups := make(map[string]int, len(old.Groups))
			for i, g := range old.Groups {
				groups[g.Identity] = i
			}
			for i, g := range next.Groups {
				if ctx.Err() != nil {
					return orderReport{}
				}
				if j, ok := groups[g.Identity]; ok {
					title := fmt.Sprintf("第 %d 组成员", i+1)
					if i != j {
						title = fmt.Sprintf("原第 %d 组 → 第 %d 组成员", j+1, i+1)
					}
					pos := func(m profile.Member) profile.Location { return m.Location }
					positions(ctx, &o, title, "项", old.Groups[j].Members, g.Members, pos)
					positions(ctx, &o, fmt.Sprintf("第 %d 组提供方", i+1), "项", old.Groups[j].Use, g.Use, pos)
				}
			}
		}
	}
	if ctx.Err() != nil {
		return orderReport{}
	}
	o.references(ctx, next)
	return o
}

// Compare the positions of unchanged objects. An insertion can shift a
// whole suffix without moving those lines in the diff. Never infer intent
// from a position change, or match an arbitrary occurrence of a duplicate.
func positions[T any](ctx context.Context, o *orderReport, name, unit string, old, next []T, location func(T) profile.Location) {
	equal := len(old) == len(next)
	if equal {
		for i := range old {
			if location(old[i]).Identity != location(next[i]).Identity {
				equal = false
				break
			}
		}
	}
	if equal || ctx.Err() != nil {
		return
	}
	index := func(items []T) map[string]int {
		m := make(map[string]int, len(items))
		for i, item := range items {
			p := location(item)
			if p.Ambiguous || p.Identity == "" {
				m[p.Identity] = -1
			} else {
				m[p.Identity] = i
			}
		}
		return m
	}
	from, to := index(old), index(next)
	ambiguous := false
	for i, item := range next {
		if i%512 == 0 && ctx.Err() != nil {
			return
		}
		n := location(item)
		j, exists := from[n.Identity]
		switch {
		case n.Ambiguous || n.Identity == "" || exists && j < 0:
			ambiguous = true
		case exists && j != i:
			oldLine := location(old[j]).Line
			text := fmt.Sprintf("%s  ·  第 %d %s → 第 %d %s", name, j+1, unit, i+1, unit)
			o.items = append(o.items, finding{title: text, badge: "位置变化", tone: kit.ToneAccent, line: n.Line,
				detail: fmt.Sprintf("旧第 %d 行 → 新第 %d 行", oldLine, n.Line)})
			key := [2]int{oldLine, n.Line}
			if o.moves[key] != "" {
				text = "调整" + name + "顺序"
			}
			o.moves[key] = text
		case !exists:
			title := fmt.Sprintf("%s  ·  新第 %d %s", name, i+1, unit)
			f := finding{title: title, badge: "新增", tone: kit.ToneSuccess, line: n.Line, detail: fmt.Sprintf("新增至第 %d 行。", n.Line)}
			if i < len(old) {
				p := location(old[i])
				if _, kept := to[p.Identity]; !kept && !p.Ambiguous {
					f.badge, f.tone, f.detail = "内容变化", kit.ToneWarning, fmt.Sprintf("旧第 %d 行 → 新第 %d 行，按差异核对内容。", p.Line, n.Line)
				}
			}
			o.items = append(o.items, f)
		}
	}
	for i, item := range old {
		if i%512 == 0 && ctx.Err() != nil {
			return
		}
		p := location(item)
		if _, kept := to[p.Identity]; kept {
			continue
		}
		if p.Ambiguous || p.Identity == "" {
			ambiguous = true
			continue
		}
		if i < len(next) {
			n := location(next[i])
			if _, was := from[n.Identity]; !was && !n.Ambiguous {
				continue
			}
		}
		o.items = append(o.items, finding{title: fmt.Sprintf("%s  ·  原第 %d %s", name, i+1, unit), badge: "删除", tone: kit.ToneDanger,
			detail: fmt.Sprintf("旧第 %d 行已移除。请在差异中查看原位置。", p.Line)})
	}
	if ambiguous {
		o.items = append(o.items, finding{title: name + "存在重复项", badge: "需核对", tone: kit.ToneWarning,
			detail: "无法唯一对应新旧位置，请按差异中的行号核对实际顺序。"})
	}
}

func (o *orderReport) references(ctx context.Context, d *profile.Document) {
	def := make(map[string]string, len(d.Proxies)+len(d.Groups))
	for i, p := range d.Proxies {
		def[p.Name] = fmt.Sprintf("第 %d 个节点（第 %d 行）", i+1, p.Line)
	}
	for i, g := range d.Groups {
		def[g.Name] = fmt.Sprintf("第 %d 个策略组（第 %d 行）", i+1, g.Line)
	}
	target := func(name string) string {
		if text := def[name]; text != "" {
			return text
		}
		switch name {
		case "DIRECT", "REJECT", "REJECT-DROP", "PASS", "PASS-RULE", "COMPATIBLE", "GLOBAL":
			return name
		}
		return "需核对的策略"
	}
	edge := func(title, detail string, line int) {
		o.items = append(o.items, finding{title: title, detail: detail, line: line, badge: "引用", tone: kit.ToneNeutral})
	}
	for i, g := range d.Groups {
		if ctx.Err() != nil {
			return
		}
		for j, m := range g.Members {
			if j%512 == 0 && ctx.Err() != nil {
				return
			}
			edge(fmt.Sprintf("第 %d 组  ·  成员 %d", i+1, j+1), "引用"+target(m.Name)+"。", m.Line)
		}
		if len(g.Use) > 0 || g.IncludeAll || g.IncludeAllProxies || g.IncludeAllProviders {
			edge(fmt.Sprintf("第 %d 组  ·  动态成员", i+1), fmt.Sprintf("显式引用 %d 个提供方。实际成员和顺序需在加载后核对。", len(g.Use)), g.Line)
		}
	}
	for i, p := range d.Proxies {
		if p.DialerProxy != "" {
			edge(fmt.Sprintf("第 %d 个节点  ·  拨号中转", i+1), "经"+target(p.DialerProxy)+"建立连接。", p.Line)
		}
	}
	for i, rule := range d.Rules {
		if i%512 == 0 && ctx.Err() != nil {
			return
		}
		if dest, ok := def[rule.Target]; ok && rule.Type != "SUB-RULE" {
			edge(fmt.Sprintf("第 %d 条规则", i+1), "命中时交给"+dest+"。", rule.Line)
		}
	}
}
