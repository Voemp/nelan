package topology

import (
	"cmp"
	"fmt"

	"github.com/egoist/mygo/ui"

	"nelan/internal/ui/kit"
)

type tone uint8

const (
	active tone = iota
	secondary
	reference
	principle
	unknown
	fault
	confirmed
)

type nodeID struct{ view, path, role string }

// A role identifies one visual occurrence. Several nodes can point to the
// same field without sharing a drag offset or a focus target.
type node struct {
	id                nodeID
	box               ui.Rect
	title, sub, field string
	icon              *ui.SVG
	tone              tone
}

type wire struct {
	from, to int
	tone     tone
}

type diagram struct {
	nodes         []node
	wires         []wire
	view          string
	width, height float32
}

func layout(paths []Path, p Path, view string, size ui.Size) diagram {
	d := diagram{view: view, width: size.Width, height: size.Height}
	if p.ID == "" || d.width < 1 || d.height < 1 {
		return d
	}
	switch view {
	case ViewDetail:
		d.detail(p)
	case ViewProtocol:
		d.protocol(p)
	case ViewReturn:
		d.returns(p)
	default:
		d.simple(paths, p)
	}
	return d
}

func (d *diagram) add(p Path, role string, r ui.Rect, field, title, sub string, icon *ui.SVG, color tone) int {
	if p.Predicted && color == active {
		color = reference
	}
	if p.Failure != "" && p.FailedAt != "" && p.FailedAt == role && !p.Predicted && d.view != ViewProtocol {
		color, sub = fault, p.Failure
	}
	d.nodes = append(d.nodes, node{nodeID{d.view, p.ID, role}, r, title, sub, field, icon, color})
	return len(d.nodes) - 1
}

func (d *diagram) link(from, to int, color tone) {
	a, b := d.nodes[from].tone, d.nodes[to].tone
	if a == unknown || b == unknown || a == fault {
		color = unknown
	} else if b == fault {
		color = fault
	} else if color == active && (a == reference || b == reference) {
		color = reference
	}
	d.wires = append(d.wires, wire{from, to, color})
}

func centered(x, y, width, height float32) ui.Rect {
	return ui.Rect{X: x - width/2, Y: y - height/2, W: width, H: height}
}

// Three rows of cards still fit when the whole component is only 220 DIPs
// tall. Keep extra space between columns for arrows and connection ports.
func (d *diagram) grid(cols, col, row int) ui.Rect {
	step := d.width / float32(cols)
	dy := min(114, d.height/3)
	width := min(186, step-min(42, step*.16))
	return centered((float32(col)+.5)*step, d.height/2+float32(row-1)*dy, width, min(52, dy*.79))
}

func recorded(value string) tone {
	if value == "" {
		return unknown
	}
	return active
}

func (d *diagram) simple(paths []Path, p Path) {
	capacity := max(2, min(7, int(d.height/46)))
	sources, exits := branches(paths, p, true, capacity), branches(paths, p, false, capacity)
	w, h := d.width, d.height
	hub := d.add(p, "engine", centered(.343*w, h/2, min(125, .17*w), 76), "engine",
		cmp.Or(p.Engine, "分流内核"), join(p.Executor, p.Rule), kit.IconApps, active)
	row := func(i, total int) (float32, float32) {
		spacing := min(90, h/float32(total))
		return h/2 + (float32(i)-float32(total-1)/2)*spacing, min(52, spacing*.8)
	}
	for i, b := range sources {
		q := *b.path
		y, bh := row(i, len(sources))
		title, sub := cmp.Or(q.App, q.Device, "来源未记录"), join(q.Device, b.summary())
		color := secondary
		if q.ID == p.ID {
			color = recorded(cmp.Or(q.App, q.Device))
		}
		if q.App == "" {
			sub = b.summary()
		}
		icon := cmp.Or(q.SourceIcon, kit.IconApps)
		if b.other > 0 {
			title, sub = "其他来源", b.summary()
			icon = kit.IconApps
		}
		source := d.add(q, "app", centered(.122*w, y, min(183, .21*w), bh), "app", title, sub, icon, color)
		d.link(source, hub, color)
	}
	for i, b := range exits {
		q := *b.path
		y, bh := row(i, len(exits))
		color := secondary
		if q.ID == p.ID {
			color = recorded(cmp.Or(q.Node, q.Protocol))
		}
		title, sub, icon := q.exit(), join(q.Group, q.kind()), kit.IconServer
		host, hint := cmp.Or(q.Host, "目标未记录"), b.summary()
		if b.count == 1 {
			hint = cmp.Or(join(q.Network, q.Port), "请求目标")
		} else if b.varied {
			hint = join(hint, "含其他目标")
		}
		if q.kind() == "DIRECT" {
			icon = kit.IconExternalLink
		}
		if b.other > 0 {
			title, sub, host, hint = "其他出口", b.summary(), "其他目标", "点击切换连接"
		}
		out := d.add(q, "node", centered(.58*w, y, min(186, .216*w), bh), "node", title, sub, icon, color)
		targetTone := color
		if q.Host == "" || q.Failure != "" || q.kind() == "REJECT" {
			targetTone = unknown
		}
		dst := d.add(q, "target", centered(.868*w, y, min(205, .232*w), bh), "target", host, hint, nil, targetTone)
		d.link(hub, out, color)
		d.link(out, dst, color)
	}
}

func (d *diagram) detail(p Path) {
	add := func(col, row int, role, field, title, sub string, icon *ui.SVG, color tone) int {
		return d.add(p, role, d.grid(5, col, row), field, title, sub, icon, color)
	}
	app := add(0, 1, "app", "app", cmp.Or(p.App, p.Device, "来源未记录"), join(p.Device, p.Network), cmp.Or(p.SourceIcon, kit.IconApps), recorded(cmp.Or(p.App, p.Device)))
	entry := add(1, 1, "entry", "entry", cmp.Or(p.Entry, "入口未记录"), cmp.Or(join(p.Executor, p.Engine), "接管入口"), kit.IconDownload, recorded(p.Entry))
	rule := add(2, 1, "rule", "rule", cmp.Or(p.Rule, "规则未记录"), "分流判断", kit.IconLogs, recorded(p.Rule))
	d.link(app, entry, active)
	d.link(entry, rule, active)
	strategy := rule
	outRow := 1
	if p.Group != "" {
		strategy = add(3, 1, "group", "group", p.Group, "策略组", kit.IconApps, active)
		d.link(rule, strategy, active)
		outRow = 2
	}
	out := add(3, outRow, "node", "node", p.exit(), cmp.Or(p.kind(), "出口"), kit.IconServer, recorded(cmp.Or(p.Node, p.Protocol)))
	d.link(strategy, out, active)
	host := cmp.Or(p.Host, "目标未记录")
	target := add(4, 1, "target", "target", host, cmp.Or(join(p.Network, p.Port), "请求目标"), nil, recorded(p.Host))
	if p.kind() != "REJECT" {
		title := cmp.Or(p.kind(), p.Network, "协议")
		if p.kind() == "TROJAN" {
			title = "TLS 通道"
		}
		transport := add(4, 2, "transport", "type", title, "协议示意", kit.IconShield, principle)
		d.link(out, transport, principle)
		d.link(transport, target, principle)
	}
	dnsTone := reference
	if p.DNS == "" && p.Resolver == "" {
		dnsTone = unknown
	}
	dns := add(1, 0, "dns", "dns", "DNS", cmp.Or(p.DNS, "未记录"), kit.IconGlobe, dnsTone)
	d.link(entry, dns, reference)
	if p.Resolver != "" {
		resolver := add(2, 0, "resolver", "resolver", "解析器", p.Resolver, kit.IconServer, reference)
		d.link(dns, resolver, reference)
	}
	if p.Alternative != "" {
		backup := add(3, 0, "alternative", "alternative", p.Alternative, "备选节点", kit.IconServer, reference)
		d.link(strategy, backup, reference)
	}
	request := add(0, 2, "request", "target", "请求目标", join(host, p.Port), nil, reference)
	d.link(app, request, reference)
	if p.Condition != "" {
		condition := add(2, 2, "condition", "rule", "匹配条件", p.Condition, kit.IconSearch, reference)
		d.link(request, condition, reference)
		d.link(condition, rule, reference)
	}
}

func (n node) description() string {
	switch n.tone {
	case principle:
		return join(n.sub, "协议原理示意，未采集握手")
	case reference:
		return join(n.sub, "配置或请求依据")
	case unknown:
		return join(n.sub, "缺少对应证据")
	case fault:
		return join(n.sub, "分析故障")
	case confirmed:
		return join(n.sub, "回程记录")
	case secondary:
		return join(n.sub, "选择此分支")
	default:
		return n.sub
	}
}

func (n node) tooltip(p Path) string {
	if n.id.path != p.ID {
		return join(n.title, n.description())
	}
	return fmt.Sprintf("%s\n%s", join(n.title, n.description()), join(p.Device, p.Executor, p.Time, p.ID, p.Version))
}
