package subscriptions

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	sub "nelan/internal/subscription"
	"nelan/internal/ui/kit"
)

type routeRow struct {
	sub.Route
	key       string
	confirmed *ui.Signal[bool]
}

func (p *page) policy(v screen) {
	d := v.review
	back := func() { v.kind = "review"; p.show(v) }
	p.header("新手模板与选路", back, nil)
	opt := d.opts
	auto, region, carrier, fixed := "自动选择", "固定地区", "固定运营商", "指定线路"
	mode, initial := auto, ""
	switch {
	case opt.Template.Fixed != "":
		mode, initial = fixed, opt.Template.Fixed
	case opt.Template.Region != "":
		mode, initial = region, opt.Template.Region
	case opt.Template.Carrier != "":
		mode, initial = carrier, opt.Template.Carrier
	}
	chosen := ui.NewSignal(mode)
	filter := ui.NewSignal(initial)
	relay := ui.NewSignal(opt.Template.Via)
	kind := "不限中转"
	if opt.Template.NoRelay {
		kind = "节点无需中转"
	} else if opt.Template.Via != "" {
		kind = "经指定中转"
	}
	transit := ui.NewSignal(kind)
	full := d.batch.Reports[0].Format == sub.FullConfig
	template := ui.NewSignal(!full || opt.NodesOnly)
	if full {
		kit.Checkbox(template, "只取节点，改用新手模板", "sub-template")
	}
	routes := d.batch.Routes()
	list := make([]routeRow, 0, len(routes))
	for i, r := range routes {
		list = append(list, routeRow{r, fmt.Sprintf("%s-%d", r.SourceID, i), ui.NewSignal(opt.Verified[r.ID].Verified)})
	}
	// A confirmation only attests to the exact condition shown at the time.
	ui.Watch(func() [2]string { return [2]string{chosen.Get(), filter.Get()} }, func(next, prev [2]string) {
		if prev[0] == "" {
			return
		}
		for _, row := range list {
			if row.confirmed.Peek() {
				row.confirmed.Set(false)
			}
		}
	})
	ui.Show(template, func() {
		ui.Row().Style(bar).Children(func() {
			kit.Select(chosen, []string{auto, region, carrier, fixed}, kit.WithKey("sub-route-mode"), kit.WithSelectWidth(125), kit.WithAriaLabel("选路条件"))
			kit.Select(transit, []string{"不限中转", "节点无需中转", "经指定中转"}, kit.WithKey("sub-transit"), kit.WithSelectWidth(145), kit.WithAriaLabel("中转条件"))
		})
		ui.Show(func() bool { return transit.Get() == "经指定中转" }, func() {
			field(relay, "sub-relay", "指定中转", "已有 dialer-proxy 的精确名称")
		})
		ui.Show(func() bool { return chosen.Get() != auto }, func() {
			kit.TextField(filter, kit.WithKey("sub-condition"), kit.WithAriaLabel("条件值"), kit.WithFullWidth(), kit.WithPlaceholder(func() string {
				switch chosen.Get() {
				case fixed:
					return "要固定的节点名称"
				case region:
					return "地区名称"
				default:
					return "运营商名称"
				}
			}))
		})
		ui.Show(func() bool { return chosen.Get() == region || chosen.Get() == carrier }, func() {
			ui.Text("只勾选你核实过符合条件的节点。其他节点按未知处理，名称不能证明属地或运营商。").Style(kit.TextMuted)
		}, func() {
			ui.Text("只筛选节点的中转链。本机直连目标由规则中的 DIRECT 指定。").Style(kit.TextMuted)
		})
		ui.List(func() []routeRow { return list }, func(r routeRow) string { return r.key }, func(r routeRow, _ ui.ListRow) {
			ui.Row().Style(bar, s.Padding(6, 4)).Children(func() {
				ui.Show(func() bool { return chosen.Get() == region || chosen.Get() == carrier }, func() {
					kit.Checkbox(r.confirmed, "", "verify-"+r.key).Label("已核实 " + display(r.Name))
				})
				ui.Text(display(r.Name)).Style(kit.TextSection, line, fill)
				if r.Relay != "" {
					ui.Text("经 "+display(r.Relay)).Style(kit.TextCaption, line)
				}
				ui.Text(sourceName(v.catalog, r.SourceID)).Style(kit.TextCaption, line)
				ui.Show(func() bool { return chosen.Get() == fixed }, func() {
					p.button("选用", "use-"+r.key, kit.ButtonSecondary, func() { filter.Set(r.Name) })
				})
			})
		}).Style(flex).Label("可用线路")
	}, func() {
		ui.Text("保留第一份完整配置的策略组、规则和其他设置。其他来源仅提供节点。").Style(kit.TextMuted, fill)
	})
	ui.Row().Style(bar).Children(func() {
		ui.Text("无匹配时不会放宽条件。固定地区不保证固定公网 IP。").Style(kit.TextCaption, fill)
		p.button("生成候选", "sub-policy-apply", kit.ButtonPrimary, func() {
			opt := d.opts
			opt.Decisions = nil
			opt.NodesOnly = template.Peek()
			opt.Template = sub.Policy{}
			opt.Verified = nil
			if opt.NodesOnly {
				q := strings.TrimSpace(filter.Peek())
				if chosen.Peek() != auto && q == "" {
					p.problem.Set("请填写选路条件")
					return
				}
				switch chosen.Peek() {
				case region:
					opt.Template.Region = q
				case carrier:
					opt.Template.Carrier = q
				case fixed:
					opt.Template.Fixed = q
				}
				switch transit.Peek() {
				case "节点无需中转":
					opt.Template.NoRelay = true
				case "经指定中转":
					opt.Template.Via = strings.TrimSpace(relay.Peek())
					if opt.Template.Via == "" {
						p.problem.Set("请填写中转名称")
						return
					}
				}
				if chosen.Peek() == region || chosen.Peek() == carrier {
					opt.Verified = map[string]sub.Facts{}
					for _, r := range list {
						if r.confirmed.Peek() {
							opt.Verified[r.ID] = sub.Facts{Region: opt.Template.Region, Carrier: opt.Template.Carrier, Verified: true}
						}
					}
				}
			}
			p.plan(v, opt)
		})
	})
}
