package subscriptions

import (
	"bytes"
	"fmt"
	"maps"
	"regexp"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	sub "nelan/internal/subscription"
	"nelan/internal/ui/kit"
)

func (p *page) review(v screen) {
	d := v.review
	proposal := d.proposal
	title := "聚合预览"
	if proposal != nil {
		title = proposal.Mode
	}
	initial := len(bytes.TrimSpace(d.base)) == 0
	policy := func() {
		v.kind = "policy"
		p.show(v)
	}
	replan := func() {
		next := *d
		next.opts.Decisions = nil
		next.base = p.current()
		next.proposal = nil
		v.review = &next
		p.show(v)
		p.plan(v, next.opts)
	}
	actions := func() {
		if initial {
			p.button("新手模板与选路", "sub-policy", kit.ButtonSecondary, policy).Style(s.When(p.compact, s.Grow(1)))
		}
		p.button("重新计算", "sub-replan", kit.ButtonSecondary, replan).Style(s.When(p.compact, s.Grow(1)))
	}
	p.header(title, func() { p.home(v.catalog) }, func() {
		if initial {
			ui.Show(p.wide, actions)
			ui.Show(p.short, func() {
				p.iconButton(kit.IconRoutes, "新手模板与选路", "sub-policy", kit.ButtonSecondary, policy)
				p.iconButton(kit.IconRefresh, "重新计算", "sub-replan", kit.ButtonSecondary, replan)
			})
		} else {
			actions()
		}
	})
	if initial {
		ui.Show(func() bool { return p.compact() && !p.short() }, func() { ui.Row().Style(bar).Children(actions) })
	}
	stale := func() bool { return !bytes.Equal(p.options.Current(), d.base) }
	ui.Show(stale, func() {
		ui.Text("当前 YAML 已变化，请重新计算并检查新差异。").Style(kit.TextBody, s.TextColor(kit.Tokens.Warning))
	})
	if proposal != nil && len(proposal.Conflicts) > 0 {
		p.conflict(v)
		return
	}
	var rows, steps, nodes []detailRow
	nodeCount := 0
	for _, r := range d.batch.Reports {
		nodeCount += r.Output
		steps = append(steps, detailRow{id: r.ID, title: r.Name + "  ·  " + r.Format, detail: fmt.Sprintf("原始 %d → 输出 %d  ·  版本 %.12s", r.Input, r.Output, r.Version)})
		if r.Insecure > 0 {
			rows = append(rows, detailRow{id: "tls-" + r.ID, title: r.Name, detail: fmt.Sprintf("%d 个节点声明跳过证书验证，请核对安全影响。", r.Insecure), tone: kit.ToneWarning})
		}
		for i, step := range r.Steps {
			msg := step.Example
			if step.Excluded != "" {
				msg += "   排除示例  " + step.Excluded
			}
			steps = append(steps, detailRow{id: fmt.Sprintf("step-%s-%d", r.ID, i), title: fmt.Sprintf("%d. %s  ·  %d → %d", i+1, step.Operation, step.In, step.Out), detail: msg})
		}
		for i, name := range r.Names {
			nodes = append(nodes, detailRow{id: fmt.Sprintf("node-%s-%d", r.ID, i), title: display(name), detail: fmt.Sprintf("%s  ·  第 %d 项", r.Name, i+1)})
		}
	}
	if proposal != nil {
		for i, note := range proposal.Notes {
			rows = append(rows, detailRow{id: fmt.Sprintf("note-%d", i), title: "配置影响", detail: note, tone: kit.ToneAccent})
		}
		for i, change := range proposal.Changes {
			name := display(change.Name)
			if change.Previous != "" && change.Previous != change.Name {
				name = display(change.Previous) + " → " + name
			}
			detail := sourceName(v.catalog, change.SourceID)
			switch {
			case change.From > 0 && change.To > 0 && change.From != change.To:
				detail += fmt.Sprintf("  ·  第 %d 项 → 第 %d 项", change.From, change.To)
			case change.To > 0:
				detail += fmt.Sprintf("  ·  第 %d 项", change.To)
			case change.From > 0:
				detail += fmt.Sprintf("  ·  原第 %d 项", change.From)
			}
			if len(change.References) > 0 {
				detail += "  ·  " + strings.Join(change.References, "、")
			}
			tone := kit.ToneNeutral
			switch change.Kind {
			case "新增", "导入":
				tone = kit.ToneSuccess
			case "修改", "移动":
				tone = kit.ToneWarning
			case "删除":
				tone = kit.ToneDanger
			}
			rows = append(rows, detailRow{id: fmt.Sprintf("change-%d", i), title: name, badge: change.Kind, detail: detail, tone: tone})
		}
	}
	initialTab := "changes"
	if proposal == nil {
		initialTab = "steps"
	}
	tab := ui.NewSignal(initialTab)
	p.tabs(tab, "sub-preview-kind", kit.TabItem{ID: "changes", Label: "变更与影响"}, kit.TabItem{ID: "steps", Label: "处理步骤"}, kit.TabItem{ID: "nodes", Label: "来源节点"})
	filter := ui.NewSignal("")
	kit.TextField(filter, kit.WithKey("sub-filter"), kit.WithLeadingIcon(kit.IconSearch), kit.WithPlaceholder("按正则筛选，不影响送审内容"),
		kit.WithAriaLabel("筛选预览"), kit.WithFullWidth(), kit.WithInputSize(kit.SizeSM),
		kit.WithStyle(s.When(p.compact, s.Height(kit.ControlHeight(kit.SizeLG)))))
	data := map[string][]detailRow{"steps": steps, "nodes": nodes, "changes": rows}
	filtered := ui.NewMemoFunc(func() []detailRow {
		list := data[tab.Get()]
		query := strings.TrimSpace(filter.Get())
		if query == "" {
			return list
		}
		if len(query) > 512 {
			return []detailRow{{id: "error", title: "正则表达式过长", tone: kit.ToneWarning}}
		}
		exp, err := regexp.Compile("(?i)" + query)
		if err != nil {
			return []detailRow{{id: "error", title: "正则表达式无效或过长", tone: kit.ToneWarning}}
		}
		var out []detailRow
		for _, item := range list {
			if exp.MatchString(item.title) || exp.MatchString(item.detail) || exp.MatchString(item.badge) {
				out = append(out, item)
			}
		}
		return out
	}, nil)
	ui.Show(func() bool { return len(filtered.Get()) == 0 }, func() {
		ui.Text(func() string {
			if filter.Get() != "" {
				return "没有匹配项，清空筛选后可查看全部内容。"
			}
			if tab.Get() == "nodes" {
				return "没有输出节点，请检查处理步骤。"
			}
			return "没有节点变更。"
		}).Style(kit.TextMuted)
	})
	ui.List(filtered, func(row detailRow) string { return row.id }, func(row detailRow, _ ui.ListRow) {
		ui.Column().Style(s.Width(s.Fill), s.Padding(6, 4), s.Gap(4)).Children(func() {
			ui.Row().Style(bar).Children(func() {
				if row.badge != "" {
					kit.StatusBadge(row.badge, row.tone)
				}
				ui.Text(row.title).Style(kit.TextSection, s.SingleLine(p.wide), fill)
			})
			if row.detail != "" {
				text := ui.Text(row.detail).Style(kit.TextMuted)
				if row.tone == kit.ToneWarning || row.tone == kit.ToneDanger {
					text.Style(s.TextColor(kit.Tokens.Warning))
				}
			}
		})
	}).Style(flex, s.Padding(0)).Key("sub-details").Label("预览明细")
	if proposal == nil {
		return
	}
	ui.Divider()
	ui.Row().Style(bar).Children(func() {
		ui.Text(func() string {
			if p.compact() {
				return fmt.Sprintf("%d 个来源 · %d 项变更\n%d 个输出节点", len(d.batch.Reports), len(proposal.Changes), nodeCount)
			}
			return fmt.Sprintf("%d 个来源  ·  %d 个输出节点  ·  %d 项变更", len(d.batch.Reports), nodeCount, len(proposal.Changes))
		}).Style(kit.TextMuted, fill)
		kit.Button("送至工作区审阅", kit.WithKey("sub-submit"), kit.WithVariant(kit.ButtonPrimary), kit.WithSize(kit.SizeSM), p.buttonStyle(),
			kit.WithDisabled(func() bool { return p.working() || stale() }), kit.WithOnClick(func() { p.submit(v) }))
	})
}

type detailRow struct {
	id, title, detail, badge string
	tone                     kit.StatusTone
}

func (p *page) conflict(v screen) {
	d := v.review
	conflicts := d.proposal.Conflicts
	first := conflicts[0]
	action := ui.NewSignal("")
	suggested := first.Suggested
	if strings.Contains(suggested, "://") {
		suggested = ""
	}
	alias := ui.NewSignal(suggested)
	target := ui.NewSignal("")
	ui.Row().Style(bar).Children(func() {
		kit.StatusBadge(fmt.Sprintf("待处理 %d 项", len(conflicts)), kit.ToneWarning)
		ui.Text(first.Reason).Style(kit.TextSection, fill)
	})
	ui.ScrollView().Style(flex).Label("冲突详情").Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(2, 8, 16, 2), s.Gap(12), s.NoShrink(true)).Children(func() {
			ui.Text(display(first.Name)).Style(kit.TextTitle)
			origin := "来源  " + sourceName(v.catalog, first.SourceID)
			if first.Other != "" && first.Other != first.SourceID {
				origin += "  ·  现有归属  " + sourceName(v.catalog, first.Other)
			}
			ui.Text(origin).Style(kit.TextMuted)
			if len(first.References) > 0 {
				ui.Text("受影响的引用").Style(kit.TextSection)
				ui.Text(strings.Join(first.References, "、")).Style(kit.TextMuted)
			}
			ui.Divider()
			var choices []string
			for _, a := range first.Actions {
				choices = append(choices, string(a))
			}
			kit.Select(action, choices, kit.WithPlaceholder("选择处理方式"), kit.WithKey("sub-action"), kit.WithAriaLabel("处理方式"), kit.WithFullWidth(),
				kit.WithStyle(s.When(p.compact, s.Height(kit.ControlHeight(kit.SizeLG)))))
			ui.DynamicOn(action.Get, func(a string) {
				switch sub.Action(a) {
				case sub.Rename:
					field(alias, "sub-alias", "新节点名称", "保留本地节点，另存输入节点")
				case sub.Retarget:
					field(target, "sub-target", "将引用改为", "输入已有节点或策略组的名称")
					ui.Text("会同时替换上方列出的引用，并删除原节点。").Style(kit.TextCaption)
				case sub.Keep:
					ui.Text("保留现有内容，跳过本次输入。此前由此来源管理的冲突节点将转为手动维护。").Style(kit.TextMuted)
				case sub.Adopt:
					ui.Text("使用本次输入替换节点，覆盖该节点的手动修改。").Style(kit.TextMuted)
				case sub.Drop:
					ui.Text("删除节点及列出的组内引用，保留其他成员的相对顺序。").Style(kit.TextMuted)
				case sub.Delete:
					ui.Text("候选将删除这个手动改过的节点。").Style(kit.TextMuted)
				}
			})
		})
	})
	ui.Row().Style(bar).Children(func() {
		ui.Text("处理完成后仍需审阅 YAML 差异。").Style(kit.TextCaption, fill)
		kit.Button("确认此项", kit.WithKey("sub-resolve"), kit.WithVariant(kit.ButtonPrimary), kit.WithSize(kit.SizeSM), p.buttonStyle(), kit.WithDisabled(func() bool { return p.working() || action.Get() == "" }), kit.WithOnClick(func() {
			opt := d.opts
			opt.Decisions = maps.Clone(opt.Decisions)
			if opt.Decisions == nil {
				opt.Decisions = map[string]sub.Decision{}
			}
			decision := sub.Decision{Action: sub.Action(action.Peek())}
			if decision.Action == sub.Rename {
				decision.Name = alias.Peek()
			} else if decision.Action == sub.Retarget {
				decision.Name = target.Peek()
			}
			opt.Decisions[first.ID] = decision
			p.plan(v, opt)
		}))
	})
}
