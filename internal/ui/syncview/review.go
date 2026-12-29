package syncview

import (
	"fmt"
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/configsync"
	"nelan/internal/ui/kit"
)

func (p *page) review(v *comparison, preview *configsync.Preview) {
	first := "impact"
	if preview.Blocked() || len(preview.Impacts) == 0 {
		first = "checks"
	}
	mode := ui.NewSignal(first)
	selected := make([]configsync.Change, 0, p.selected.PeekLen())
	for _, c := range v.plan.Changes {
		if p.selected.PeekHas(c.ID) {
			selected = append(selected, c)
		}
	}
	ui.Row().Style(toolbar).Children(func() {
		ui.Text("影响预览").Style(kit.TextSection)
		ui.Text(v.label).Style(kit.TextMuted, flex, s.SingleLine(true))
		kit.Badge(scopeLabel(v.module), kit.ToneAccent, s.MaxWidth(200))
	})
	ui.Row().Style(toolbar, s.PaddingTop(0)).Children(func() {
		kit.Tabs(mode, func() []kit.TabItem {
			return []kit.TabItem{
				{ID: "impact", Label: "预计命中", Badge: strconv.Itoa(len(preview.Impacts))},
				{ID: "checks", Label: "兼容性预检", Badge: strconv.Itoa(len(preview.Findings))},
				{ID: "chosen", Label: "所选变更", Badge: strconv.Itoa(len(selected))},
			}
		}, kit.WithTabSize(kit.SizeSM), kit.WithAriaLabel("候选详情"))
	})
	ui.DynamicOn(mode.Get, func(tab string) {
		switch tab {
		case "impact":
			ui.Text("按顺序推演最多 64 个样例域名的新连接。结果仅表示首条命中策略，不代表实际连通性。").Style(kit.TextCaption, s.Padding(8, 20), s.NoShrink(true))
			impactsList(preview.Impacts)
		case "checks":
			ui.Text("已结合所选变更重新预检。路径、资源和插件需在接收端核对，未修改系统设置。").Style(kit.TextCaption, s.Padding(8, 20), s.NoShrink(true))
			findingsList(preview.Findings)
		default:
			columns()
			ui.List(selected, func(c configsync.Change) int { return c.ID }, func(c configsync.Change, _ ui.ListRow) {
				p.changeRow(v, c, false)
			}).RowHeight(84).RowStyle(s.Radius(0)).Style(fill).Label("已选变更清单")
		}
	})
	ui.Divider()
	ui.Row().Style(toolbar).Children(func() {
		p.button("返回差异", "return-diff", kit.ButtonSecondary, func() { p.show(screen{diff: v}) })
		info := "仅生成候选，确认与应用在审阅页完成。"
		color := kit.Tokens.TextMuted
		if preview.Blocked() {
			info, color = "预检未通过，请核对阻塞项并调整选择。", kit.Tokens.Danger
		}
		if p.opts.Preview == nil {
			info, color = "未接入公共审阅流程。", kit.Tokens.Warning
		}
		ui.Text(info).Style(kit.TextCaption, flex, s.TextColor(color), s.MaxLines(2))
		p.button("送交审阅", "handoff", kit.ButtonPrimary, func() { p.handoff(v, preview) },
			kit.WithDisabled(func() bool { return p.working() || preview.Blocked() || p.opts.Preview == nil }))
	})
}

type report struct {
	id                     int
	heading, detail, badge string
	tone                   kit.StatusTone
}

func reports(rows []report, label string) {
	ui.List(rows, func(r report) int { return r.id }, func(r report, _ ui.ListRow) {
		ui.Column().Style(s.Width(s.Fill), s.Height(66), s.Padding(6, 20), s.Gap(5)).Children(func() {
			ui.Row().Style(row).Children(func() {
				ui.Text(r.heading).Style(kit.TextSection, flex, s.SingleLine(true))
				if r.badge != "" {
					kit.Badge(r.badge, r.tone)
				}
			})
			ui.Text(r.detail).Style(kit.TextMuted, s.SingleLine(true)).Tooltip(r.detail)
			ui.Divider()
		})
	}).RowHeight(66).RowStyle(s.Radius(0)).Style(fill).Label(label)
}

func findingsList(findings []configsync.Finding) {
	if len(findings) == 0 {
		empty("未发现已知的兼容性问题，仍需接收端校验")
		return
	}
	rows := make([]report, 0, len(findings))
	for i, f := range findings {
		r := report{id: i + 1, heading: f.Category, detail: f.Detail, badge: "待核对", tone: kit.ToneWarning}
		if f.Line > 0 {
			r.heading += fmt.Sprintf(" · 第 %d 行", f.Line)
		}
		if f.Blocking {
			r.badge, r.tone = "阻塞", kit.ToneDanger
		}
		rows = append(rows, r)
	}
	reports(rows, "兼容性检查结果")
}

func impactsList(impacts []configsync.Impact) {
	if len(impacts) == 0 {
		empty("当前样例未发现可确认的策略改变")
		return
	}
	rows := make([]report, 0, len(impacts))
	for i, v := range impacts {
		format := func(policy string, pos int) string {
			if pos == 0 {
				return policy
			}
			return fmt.Sprintf("%s（第 %d 条）", policy, pos)
		}
		r := report{id: i + 1, heading: v.Target, detail: format(v.Before, v.From) + "  →  " + format(v.After, v.To), badge: "预计变更", tone: kit.ToneAccent}
		if v.Uncertain {
			r.badge, r.tone = "条件不足", kit.ToneWarning
		}
		rows = append(rows, r)
	}
	reports(rows, "预计命中清单")
}
