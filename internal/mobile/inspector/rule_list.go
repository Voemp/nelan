package inspector

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/policy"
	"nelan/internal/traffic"
	"nelan/internal/ui/kit"
)

func (v *ruleView) history() {
	ui.Show(func() bool {
		q, _ := v.draft()
		return v.historyID.Get() != "" && q == v.query.Get()
	}, func() {
		ui.Divider()
		ui.Text("历史命中  ·  内核记录").Style(kit.TextSection)
		ui.Text(func() string {
			r := v.record(v.historyID.Get())
			if r.ID == "" {
				return "原记录已不在列表中，保留推演条件。"
			}
			report := reportFor(r, "")
			return join(shortVersion(r.Version), r.App, r.Device, cmp.Or(report.Route.Rule, "规则未记录"), cmp.Or(report.Route.Path, "出口链未记录"))
		}).Style(note)
		if v.opts.Navigate != nil {
			button("查看原记录", "rules-original", kit.ButtonGhost, func() { v.Inspect(v.historyID.Peek()) })
		}
	})
}

func statusText(status policy.Status) string {
	switch status {
	case policy.Hit:
		return "推演命中"
	case policy.Shadowed:
		return "被遮挡"
	case policy.Unknown:
		return "待验证"
	case policy.Miss:
		return "不符合"
	case policy.Skipped:
		return "已跳过"
	case policy.Possible:
		return "条件候选"
	case policy.Unreached:
		return "未执行"
	}
	return ""
}

func (v *ruleView) step(i int) policy.Step {
	if d := v.result.Get(); d != nil && i < len(d.Result.Trace) {
		return d.Result.Trace[i]
	}
	return policy.Step{}
}

func (v *ruleView) count(i int) string {
	counts := v.opts.Hits()
	if counts == nil {
		return "未统计"
	}
	rules := v.p.Rules
	n := rules[i].Line
	if i > 0 && rules[i-1].Line == n || i+1 < len(rules) && rules[i+1].Line == n {
		return fmt.Sprintf("行合计 %d 次", counts[n])
	}
	return fmt.Sprintf("%d 次", counts[n])
}

func (v *ruleView) table() {
	search(v.rules.search, "rules-search", "搜索条件或策略")
	rows := ui.NewMemoFunc(func() []int {
		q := strings.ToLower(strings.TrimSpace(v.rules.search.Get()))
		out := make([]int, 0, len(v.p.Rules))
		for i, r := range v.p.Rules {
			if q == "" || strings.Contains(strings.ToLower(r.Raw), q) {
				out = append(out, i)
			}
		}
		return out
	}, slices.Equal[[]int])
	ui.Text(func() string {
		return fmt.Sprintf("%d / %d 条  ·  文件顺序  ·  %s", len(rows.Get()), len(v.p.Rules), shortVersion(v.doc.Version))
	}).Style(note, line)
	ui.Show(func() bool { return len(rows.Get()) == 0 }, func() {
		empty(kit.IconRules, "没有匹配的规则", "检查文件内容或调整搜索词。")
	}, func() {
		choose := func(i int) { v.detail.Set(i) }
		const height = 72
		list := ui.List(rows, func(i int) int { return i }, func(i int, r ui.ListRow) {
			rule := v.p.Rules[i]
			touchRow(fmt.Sprintf("rule-%d", i+1), fmt.Sprintf("查看第 %d 条规则", i+1), height, r.Selected, func() { choose(i) }, func() {
				ui.Column().Style(flex, s.Gap(4)).Children(func() {
					ui.Text(cmp.Or(rule.Payload, "其余流量")+" → "+rule.Target).Style(kit.TextSection, line, s.Width(s.Fill))
					ui.Text(fmt.Sprintf("%d  ·  第 %d 行  ·  %s", i+1, rule.Line, rule.Type)).Style(kit.TextCaption, line, s.Width(s.Fill))
				})
				ui.Column().Style(s.NoShrink(true), s.Align(s.End), s.MaxWidth(98), s.Gap(4)).Children(func() {
					ui.Text(func() string { return v.count(i) }).Style(kit.TextCaption, line, s.FontFeatures("tnum"))
					ui.Show(func() bool { return v.step(i).Status != "" }, func() {
						ui.Text(func() string { return statusText(v.step(i).Status) }).Style(kit.TextCaption, line,
							s.When(func() bool { return v.step(i).Status == policy.Hit }, s.TextColor(kit.Tokens.Success)),
							s.When(func() bool { k := v.step(i).Status; return k == policy.Shadowed || k == policy.Unknown }, s.TextColor(kit.Tokens.Warning)))
					})
				})
				chevron()
			})
		}).Select(ui.NewSignal(-1)).OnActivate(choose).RowHeight(height).RowStyle(s.Padding(0)).Style(fill, s.Padding(0)).
			RowLabel(func(i int) string { return v.p.Rules[i].Raw }).Label("规则列表")
		list.Element.Key("rules-list").TrackScroll(v.rules.scroll)
	})
}

func (v *ruleView) ruleDetail(i int) {
	records := ui.NewSignal(false)
	ui.Show(records, func() {
		v.related(i, func() { records.Set(false) })
	}, func() {
		v.ruleExplanation(i, func() { records.Set(true) })
	})
}

func (v *ruleView) ruleExplanation(i int, showRecords func()) {
	rule := v.p.Rules[i]
	ui.Row().Style(row).Children(func() {
		button("返回规则表", "rule-back", kit.ButtonGhost, func() { v.detail.Set(-1) })
		ui.Text(fmt.Sprintf("第 %d 条", i+1)).Style(kit.TextSection, flex)
		if v.opts.Locate != nil {
			button(fmt.Sprintf("定位第 %d 行", rule.Line), "rule-locate", kit.ButtonSoftAccent, func() { v.locate(v.doc.Version, rule.Line) })
		}
	})
	scroll("rule-detail", func() {
		ui.Text(rule.Raw).Style(body, s.BreakAll(true))
		field("版本", func() string { return shortVersion(v.doc.Version) })
		field("实际命中", func() string { return v.count(i) })
		ui.Show(func() bool { return v.step(i).Status != "" }, func() {
			field("本次推演", func() string { return statusText(v.step(i).Status) })
			ui.Text(func() string {
				return cmp.Or(v.step(i).Reason, "从上到下匹配，先符合条件的规则优先。")
			}).Style(note)
		})
		if v.opts.Navigate != nil || v.opts.Locate != nil && v.p.DefinitionLine(rule.Target) > 0 {
			ui.Row().Style(row, s.Wrap(true)).Children(func() {
				if n := v.p.DefinitionLine(rule.Target); n > 0 && rule.Type != "SUB-RULE" && v.opts.Locate != nil {
					button("定位策略定义", "rule-target", kit.ButtonSecondary, func() { v.locate(v.doc.Version, n) })
				}
				if v.opts.Navigate != nil {
					button("查看命中记录", "rule-records", kit.ButtonSoftAccent, showRecords)
				}
			})
		}
		ui.Divider()
		ui.Text("规则顺序").Style(kit.TextSection)
		ui.Text("靠前的规则优先。调整顺序只生成候选，需在预览中确认。").Style(note)
		ui.Row().Style(row).Children(func() {
			for _, d := range []struct {
				label string
				index int
			}{{"上移一条", i - 1}, {"下移一条", i + 1}} {
				button(d.label, "rule-"+d.label, kit.ButtonSecondary, func() {
					v.beginChange(i, d.index, false)
				}, kit.WithDisabled(func() bool {
					return v.fav.busy.Get() || v.opts.Preview == nil || d.index < 0 || d.index >= len(v.p.Rules)
				}))
			}
		})
	})
}

func (v *ruleView) related(i int, back func()) {
	rule := v.p.Rules[i]
	ui.Row().Style(row).Children(func() {
		button("返回规则", "records-back", kit.ButtonGhost, back)
		ui.Text(fmt.Sprintf("第 %d 条的命中记录", i+1)).Style(kit.TextSection, flex, line)
	})
	ui.Text("仅列出同一版本可唯一关联的记录。已移出的记录不在列表中。").Style(note)
	// A record may or may not report its target. Check uniqueness for
	// both cases once, rather than scanning all rules for each record.
	withTarget := reference(v.doc.Version, rule.Type, rule.Payload, rule.Target)
	withoutTarget := withTarget
	withoutTarget.target = ""
	allow := map[ruleRef]bool{
		withTarget:    withTarget.index(v.doc) == i,
		withoutTarget: withoutTarget.index(v.doc) == i,
	}
	results := ui.NewMemoFunc(func() []traffic.Record {
		var out []traffic.Record
		for _, r := range v.opts.Records() {
			if allow[observed(r)] {
				out = append(out, r)
			}
		}
		return out
	}, nil)
	ui.Show(func() bool { return len(results.Get()) == 0 }, func() {
		empty(kit.IconHistory, "暂无可关联记录", "无法从行级计数确认单条连接的归属。")
	}, func() {
		trafficList(results, v.selected, ui.NewScrollState(), v.Inspect)
	})
}

func (v *ruleView) favoriteList() {
	v.fav.status()
	ui.Show(func() bool { return len(v.fav.items.Get()) == 0 }, func() {
		empty(kit.IconRoutes, "尚无收藏目标", "在推演中输入目标并选择预期出口，可在本机收藏。")
	}, func() {
		ui.Text("点选目标，载入相同的协议与条件重新推演。").Style(note)
		choose := func(f policy.Favorite) { v.detail.Set(-1); v.useQuery(f.Query, "", f.Expected) }
		ui.List(v.fav.items, func(f policy.Favorite) policy.Query { return f.Query }, func(f policy.Favorite, rowState ui.ListRow) {
			q := f.Query
			ui.Row().Style(row, s.Height(72)).Children(func() {
				ui.Box().Style(flex).Children(func() {
					touchRow("favorite-"+q.Address(), "载入收藏 "+q.Address(), 72, rowState.Selected, func() { choose(f) }, func() {
						ui.Column().Style(flex, s.Gap(4)).Children(func() {
							ui.Text(q.Address()).Style(kit.TextSection, line, s.Width(s.Fill))
							ui.Text(join(cmp.Or(q.Network, "协议未知"), q.Process, "预期 "+f.Expected)).Style(kit.TextMuted, line, s.Width(s.Fill))
						})
					})
				})
				kit.IconButton(kit.IconTrash, "移除收藏 "+q.Address(), kit.WithSize(kit.SizeLG), kit.WithDisabled(v.fav.locked),
					kit.WithOnClick(func() { v.fav.change(f, true) }))
			})
		}).RowHeight(72).RowStyle(s.Padding(0)).Select(ui.NewSignal(policy.Query{})).OnActivate(choose).Style(fill, s.Padding(0)).Label("收藏目标")
	})
}
