package proxies

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/subscription"
	"nelan/internal/ui/kit"
)

func (p *page) autoAction(group string, header bool) {
	if p.Delay == nil || p.Select == nil || group == "" {
		return
	}
	open := func(history bool) {
		c := p.data.Peek()
		if p.automatic.Peek() != nil || c.document == nil {
			return
		}
		if !history && (ui.Untrack(p.switchBusy) || c.selectionProblem(group) != "") {
			return
		}
		p.automatic.Set(&autoRequest{group: group, version: c.version(), history: history})
	}
	ui.Show(func() bool { return strings.EqualFold(p.group(group).Type, "select") }, func() {
		disabled := func() bool { return p.switchBusy() || p.data.Get().selectionProblem(group) != "" }
		hint := func() string {
			if why := p.data.Get().selectionProblem(group); why != "" {
				return why
			}
			return "为 " + group + " 设置测试目标和自动选择条件"
		}
		if header {
			label := "自动选择" + group + "线路"
			ui.Show(func() bool { return p.size.Get().Width >= 720 }, func() {
				kit.Button("自动选择", kit.WithAriaLabel(label), kit.WithIcon(kit.IconRoutes), kit.WithSize(kit.SizeSM),
					kit.WithVariant(kit.ButtonGhost), kit.WithDisabled(disabled), kit.WithOnClick(func() { open(false) })).Tooltip(hint)
			}, func() {
				icon(kit.IconRoutes, label, func() { open(false) }, kit.WithDisabled(disabled)).Tooltip(hint)
			})
			return
		}
		kit.Button("自动选择", kit.WithSize(kit.SizeSM), kit.WithVariant(kit.ButtonSoftAccent),
			kit.WithDisabled(disabled), kit.WithOnClick(func() { open(false) })).Tooltip(hint)
		ui.Show(func() bool { return p.reports.Get()[group] != nil }, func() {
			small("选路记录", func() { open(true) })
		})
	})
}

type autoDraft struct {
	address, region, carrier *ui.Signal[string]
	fixed, route, relay      *ui.Signal[string]
	repeat                   *ui.Signal[bool]
}

func (p *page) autoDialog(req *autoRequest, panel ui.Element) {
	initial := configure
	if req.history {
		initial = complete
	}
	a := &autoSession{page: p, window: ui.Current(), dialog: req,
		stage: ui.NewSignal(initial), progress: ui.NewSignal(0), older: ui.NewSignal(0)}
	f := ui.Untrack(p.conditions)
	draft := autoDraft{
		address: ui.NewSignal(""), region: ui.NewSignal(f.region), carrier: ui.NewSignal(f.carrier),
		fixed: ui.NewSignal(f.line), route: ui.NewSignal(f.route), relay: ui.NewSignal(f.relay), repeat: ui.NewSignal(false),
	}
	a.observe()
	size := a.window.Size()
	panel.Style(s.Height(func() float32 {
		height := float32(600)
		if a.stage.Get() == configure && draft.route.Get() != via && size.Get().Width >= 720 {
			height = 510
		}
		return min(height, size.Get().Height-48)
	}))
	panel.Children(func() {
		title := "自动选择  /  " + req.group
		if req.history {
			title = "最近一次选路  /  " + req.group
		}
		ui.Text(title).Style(kit.TextTitle, clip, s.Width(s.Fill)).Tooltip(req.group)
		ui.DynamicOn(a.stage.Get, func(stage autoStage) {
			switch stage {
			case configure:
				a.form(draft)
			case reviewScope:
				a.review()
			case measuring:
				ui.Text(func() string {
					return fmt.Sprintf("第 %d/%d 轮 · 已测 %d/%d 个节点", a.round, a.total, a.progress.Get(), a.scope.eligible)
				}).Style(kit.TextSection)
				ui.Text("全部测完后才会选择。停止会丢弃本轮未完成的结果。").Style(kit.TextMuted, s.Width(s.Fill))
				candidateList(a.scope.items, "", a.current)
				a.actions(stage)
			default:
				a.results(stage)
				a.actions(stage)
			}
		})
	})
}

var (
	autoBody = s.Of(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
	autoBar  = s.Of(s.Width(s.Fill), s.NoShrink(true), s.Gap(8), s.Align(s.Center), s.Justify(s.End), s.Wrap(true))
)

func (d autoDraft) policy() subscription.Policy {
	p := subscription.Policy{Region: strings.TrimSpace(d.region.Get()), Carrier: strings.TrimSpace(d.carrier.Get()),
		Fixed: d.fixed.Get(), NoRelay: d.route.Get() == unrelayed}
	if d.route.Get() == via {
		p.Via = d.relay.Get()
	}
	return p
}

func (a *autoSession) form(d autoDraft) {
	address := func() string { return strings.TrimSpace(d.address.Get()) }
	problem := func() string {
		c := a.data.Get()
		switch {
		case c.version() != a.dialog.version:
			return "配置已更改，请重新打开自动选择。"
		case c.selectionProblem(a.dialog.group) != "":
			return c.selectionProblem(a.dialog.group)
		case address() != "" && !validAutoTarget(address()):
			return "请填写 HTTP(S) 地址，不含账号、密码、查询参数或片段。"
		case !validAttribute(strings.TrimSpace(d.region.Get())) || !validAttribute(strings.TrimSpace(d.carrier.Get())):
			return "请使用已核实的地区和运营商名称，未知请留空。"
		case d.route.Get() == via && strings.TrimSpace(d.relay.Get()) == "":
			return "请填写指定中转的完整名称。"
		case d.route.Get() == direct || d.route.Get() == unknown:
			return "自动选择只比较代理节点，请明确更换当前的路径条件。"
		}
		return ""
	}
	disabled := func() bool { return address() == "" || problem() != "" || a.switchBusy() }
	ui.ScrollView().Style(autoBody).Children(func() {
		ui.Column().Style(s.Gap(12), s.Width(s.Fill)).Children(func() {
			ui.Text("在本组内优先满足所有条件，再按实测质量选择。只切换新连接的运行时出口，不修改文件或顺序。").
				Style(kit.TextBody, s.Width(s.Fill))
			kit.TextField(d.address, kit.WithFullWidth(), kit.WithLabel("测试目标"), kit.WithAriaLabel("自动选择测试目标"),
				kit.WithPlaceholder("输入不含敏感信息的 HTTP 或 HTTPS 地址"))
			ui.Row().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
				ui.Box().Style(flex).Children(func() {
					kit.TextField(d.region, kit.WithFullWidth(), kit.WithLabel("固定地区"), kit.WithPlaceholder("不限"))
				})
				ui.Box().Style(flex).Children(func() {
					kit.TextField(d.carrier, kit.WithFullWidth(), kit.WithLabel("固定运营商"), kit.WithPlaceholder("不限"))
				})
			})
			ui.Text("地区和运营商以节点详情中你确认的本地记录为准。指定条件时排除未知项。固定地区不保证固定公网 IP。").
				Style(kit.TextCaption, s.Width(s.Fill))
			ui.Row().Style(s.Width(s.Fill), s.Align(s.End), s.Gap(10)).Children(func() {
				ui.Box().Style(flex).Children(func() {
					kit.TextField(d.fixed, kit.WithFullWidth(), kit.WithLabel("指定线路"), kit.WithAriaLabel("固定节点"),
						kit.WithPlaceholder("完整名称，留空不限"))
				})
				kit.Select(d.route, []string{"", unrelayed, via}, kit.WithSelectWidth(158), kit.WithAriaLabel("自动选择中转条件"),
					kit.WithSelectFormat(func(v string) (string, string) {
						if v == "" {
							return "不限中转", ""
						}
						return v, ""
					}))
			})
			ui.Show(func() bool { return d.route.Get() == via }, func() {
				kit.TextField(d.relay, kit.WithFullWidth(), kit.WithLabel("指定中转"), kit.WithAriaLabel("自动选择指定中转"),
					kit.WithPlaceholder("dialer-proxy 声明的节点或组完整名称"))
			})
			ui.Text("中转依据文件中的 dialer-proxy 声明。节点未指定中转与本机直连目标不同。").
				Style(kit.TextCaption, s.Width(s.Fill))
			kit.Checkbox(d.repeat, fmt.Sprintf("连续 %d 轮，每轮结束后间隔 %.0f 秒", repeatRounds, repeatInterval.Seconds()), "proxies-repeat")
		})
	})
	ui.Text(func() string {
		if reason := problem(); reason != "" {
			return reason
		}
		return "默认仅测一轮。确认前不联网，关闭窗口或离开前台即停止。"
	}).Style(kit.TextCaption, s.Width(s.Fill), s.When(func() bool { return problem() != "" }, s.TextColor(kit.Tokens.Warning)))
	ui.Row().Style(autoBar).Children(func() {
		kit.Button("取消", kit.WithOnClick(a.close))
		kit.Button("核对候选", kit.WithVariant(kit.ButtonPrimary), kit.WithDisabled(disabled), kit.WithOnClick(func() {
			if a.automatic.Peek() != a.dialog || a.stage.Peek() != configure || ui.Untrack(disabled) {
				return
			}
			a.scope = a.data.Peek().scope(a.dialog.group, ui.Untrack(d.policy), a.facts.Peek())
			if a.scope == nil {
				a.finish(scopeChanged)
				return
			}
			a.current, a.target, a.total = a.scope.from, ui.Untrack(address), 1
			if d.repeat.Peek() {
				a.total = repeatRounds
			}
			a.stage.Set(reviewScope)
		}))
	})
}
