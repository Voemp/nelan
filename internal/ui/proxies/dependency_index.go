package proxies

import (
	"context"
	"fmt"
	"strings"

	"nelan/internal/profile"
)

// Only display labels and schema names enter the index. In particular, an
// editor path may contain a private provider name or a DNS policy key.
type dependencyIndex struct {
	*profile.DependencyGraph
	items      []dependencyItem
	linkSearch []string
	checks     int
}

type dependencyItem struct {
	kind, search     string
	dialer, fallback bool
	issues           []int
}

const (
	allDependencies   = "全部类型"
	checkDependencies = "待检查"
)

var dependencyFilters = []string{allDependencies, "策略组", "节点", "拨号链", "DNS", "规则", "故障转移", "提供方", "入口", "内置策略", checkDependencies}

var dependencyKinds = map[string]string{
	"proxy-groups": "策略组", "proxies": "节点", "proxy-providers": "节点提供方",
	"rules": "规则", "rule-providers": "规则集", "sub-rules": "子规则",
	"collection": "自动包含", "builtin": "内置策略", "dns": "DNS",
	"listeners": "监听器", "tunnels": "隧道",
}

func indexDependencies(ctx context.Context, doc *profile.Document) *dependencyIndex {
	graph := doc.DependencyGraph(ctx)
	if graph == nil {
		return nil
	}
	g := &dependencyIndex{DependencyGraph: graph, items: make([]dependencyItem, len(graph.Nodes)), linkSearch: make([]string, len(graph.Links))}
	for id, n := range g.Nodes {
		if ctx.Err() != nil {
			return nil
		}
		row := &g.items[id]
		row.kind = dependencyKinds[n.Kind]
		row.search = strings.ToLower(strings.Join([]string{n.Name, n.Type, n.Kind, row.kind, dependencyLine(n.Location)}, " "))
		row.fallback = n.Kind == "proxy-groups" && strings.EqualFold(n.Type, "fallback")
		row.dialer = n.Kind == "proxy-groups" && strings.EqualFold(n.Type, "relay")
		for _, edge := range n.Out {
			if ctx.Err() != nil {
				return nil
			}
			r := g.Links[edge]
			// Format numbered occurrences once off the UI thread. Endpoint
			// names remain shared even for popular groups with many rules.
			g.linkSearch[edge] = strings.ToLower(r.Field + " " + g.relation(r) + " " + problem(r) + " " + dependencyLine(r.Location))
			switch r.Field {
			case "dialer-proxy", "override.dialer-proxy":
				row.dialer = true
			case "empty-fallback", "fallback":
				row.fallback = true
			}
			if r.Cycle || r.Problem != "" {
				row.issues = append(row.issues, edge)
				g.checks++
			}
		}
	}
	return g
}

func dependencyLine(loc profile.Location) string {
	if loc.Line <= 0 {
		return "内核内置"
	}
	return fmt.Sprintf("第 %d 行", loc.Line)
}

func (g *dependencyIndex) included(id int, filter string) bool {
	row := &g.items[id]
	switch filter {
	case allDependencies:
		return true
	case checkDependencies:
		return len(row.issues) > 0
	case "故障转移":
		return row.fallback
	case "拨号链":
		return row.dialer
	case "规则":
		return row.kind == "规则" || row.kind == "子规则" || row.kind == "规则集"
	case "提供方":
		return row.kind == "节点提供方" || row.kind == "规则集"
	case "入口":
		return row.kind == "监听器" || row.kind == "隧道"
	default:
		return row.kind == filter
	}
}

func (g *dependencyIndex) rows(filter, query string) []int {
	q := strings.ToLower(strings.TrimSpace(query))
	var ids []int
	for id, n := range g.Nodes {
		if !g.included(id, filter) {
			continue
		}
		if q == "" || strings.Contains(g.items[id].search, q) ||
			q == "拨号链" && g.items[id].dialer || q == "故障转移" && g.items[id].fallback {
			ids = append(ids, id)
			continue
		}
		for _, edge := range n.Out {
			if g.matchEdge(edge, false, q) {
				ids = append(ids, id)
				break
			}
		}
	}
	return ids
}

func (g *dependencyIndex) matchEdge(edge int, reverse bool, query string) bool {
	target := g.Links[edge].To
	if reverse {
		target = g.Links[edge].From
	}
	return target >= 0 && strings.Contains(g.items[target].search, query) || strings.Contains(g.linkSearch[edge], query)
}

func problem(r profile.DependencyLink) string {
	if r.Cycle {
		if r.Problem != "" {
			return "循环引用 · " + r.Problem
		}
		return "循环引用"
	}
	return r.Problem
}

var relationNames = map[string]string{
	"proxies": "组成员", "use": "节点提供方", "payload": "内联节点", "proxy-providers": "节点提供方",
	"dialer-proxy": "拨号中转", "override.dialer-proxy": "覆盖中转", "empty-fallback": "空组回退",
	"include-all": "自动包含", "include-all-proxies": "包含全部节点", "include-all-providers": "包含全部提供方",
	"target": "规则出口", "rules": "规则", "RULE-SET": "匹配规则集", "SUB-RULE": "转入子规则",
	"nameserver": "上游解析", "default-nameserver": "引导解析", "fallback": "备用解析",
	"direct-nameserver": "直连域名解析", "proxy-server-nameserver": "节点域名解析",
	"nameserver-policy": "域名策略", "proxy-server-nameserver-policy": "节点域名策略",
	"fake-ip-filter": "虚拟地址筛选", "respect-rules": "遵循分流规则", "#RULES": "按规则分流", "#proxy": "DNS 出口",
	"ts": "Tailscale 解析节点", "tailscale": "Tailscale 解析节点", "et": "EasyTier 解析节点", "easytier": "EasyTier 解析节点",
}

func (g *dependencyIndex) relation(r profile.DependencyLink) string {
	source := g.Nodes[r.From]
	name := relationNames[r.Field]
	switch r.Field {
	case "proxies":
		switch {
		case source.Kind == "collection":
			name = "本地节点"
		case strings.EqualFold(source.Type, "fallback"):
			name = "故障转移"
		case strings.EqualFold(source.Type, "relay"):
			name = "中继"
		}
	case "proxy":
		name = "指定出口"
		if source.Kind == "proxy-providers" || source.Kind == "rule-providers" {
			name = "下载出口"
		}
	}
	if r.Position > 0 {
		return fmt.Sprintf("%s %d", name, r.Position)
	}
	return name
}

// Summarize only explicit dialer hops. A group's options are alternatives,
// not the selected route. Each hop remains individually navigable in the list.
func (g *dependencyIndex) description(id int) string {
	n := g.Nodes[id]
	switch n.Kind {
	case "proxy-groups":
		if strings.EqualFold(n.Type, "fallback") {
			return "按文件顺序故障转移。空组回退仅在没有成员时使用。"
		}
		return policy(n.Type)
	case "builtin":
		return "内核内置策略，本文件没有对应定义。"
	case "collection":
		return "按文件顺序列出来源，实际加载的成员由内核确定。"
	case "dns":
		return "仅展示解析器与出口的声明，地址和匹配条件已隐藏。"
	case "rules", "sub-rules":
		return "规则按文件顺序显示。匹配条件请定位到原文查看。"
	}
	if !g.items[id].dialer {
		if n.Kind == "proxies" {
			return "此节点未单独指定拨号中转。"
		}
		return "仅检查本地声明，未读取外部资源。"
	}
	chain := []string{n.Name}
	for len(chain) < 8 {
		next := -1
		for _, edge := range g.Nodes[id].Out {
			r := g.Links[edge]
			if r.Field == "dialer-proxy" || r.Field == "override.dialer-proxy" {
				next = r.To
				if next < 0 {
					chain = append(chain, "失效引用")
				}
				break
			}
		}
		if next < 0 {
			break
		}
		id = next
		chain = append(chain, g.Nodes[id].Name)
		if g.Nodes[id].Kind != "proxies" {
			break
		}
		if len(chain) == 8 && g.items[id].dialer {
			chain = append(chain, "…")
		}
	}
	return "拨号链  " + strings.Join(chain, " → ")
}
