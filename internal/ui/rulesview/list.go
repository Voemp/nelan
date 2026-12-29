package rulesview

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/policy"
	"nelan/internal/ui/kit"
)

var (
	tableRow = style.Of(row, style.PaddingX(10), style.Height(42))
	ordinal  = style.Of(number, style.Width(48), style.NoShrink(true))
	ruleType = style.Of(caption, style.Width(140), style.NoShrink(true))
	strategy = style.Of(kit.TextBody, line, style.Width(120), style.NoShrink(true))
	outcome  = style.Of(caption, style.Width(70), style.NoShrink(true))
	location = style.Of(number, style.Width(66), style.NoShrink(true), style.TextAlign(style.End))
)

func (v *view) reveal(i int) {
	if i < 0 || i >= len(v.p.Rules) {
		return
	}
	v.tab.Set("rules")
	v.search.Set("")
	v.selected.Set(i)
	// Wait for the unfiltered list to be laid out before addressing its
	// virtual rows. Ignore a superseded selection or disposed page.
	v.c.After(0, func() {
		if v.ctx.Err() == nil && v.tab.Peek() == "rules" && v.search.Peek() == "" && v.selected.Peek() == i && v.list != nil {
			v.list.ScrollTo(i, style.Center)
		}
	})
}

func (v *view) ruleTable() {
	ui.Column().Style(fill).Children(func() {
		ui.Row().Style(tableRow, style.Height(32), style.Background(kit.Tokens.SubCardBg), style.Radius(6)).Children(func() {
			ui.Text("顺序").Style(ordinal)
			ui.Show(func() bool { return !v.narrow.Get() }, func() { ui.Text("规则类型").Style(ruleType) })
			ui.Text("匹配条件").Style(caption, flex)
			ui.Text("策略").Style(strategy, kit.TextCaption)
			ui.Text("本次推演").Style(outcome)
			ui.Text("配置行").Style(location)
		})
		list := ui.List(v.rows, func(i int) int { return i }, v.ruleRow).
			RowHeight(42).RowStyle(style.Radius(6)).
			Select(v.selected).RowLabel(func(i int) string { return fmt.Sprintf("第 %d 条，%s", i+1, v.p.Rules[i].Raw) }).
			OnActivate(func(i int) { v.locate(v.p.Rules[i].Line) })
		v.list = list
		if v.opts.Preview != nil {
			list.Reorder(v.reorder)
		}
		list.Style(fill).Key("rules-list").Label("按文件顺序排列的规则")
		list.Children(func() {
			ui.Text(func() string {
				if len(v.p.Rules) == 0 {
					return "当前配置没有规则，可从新增规则开始"
				}
				return "没有符合筛选条件的规则"
			}).Style(kit.TextMuted, style.Padding(16))
		})
		if i := v.selected.Peek(); i >= 0 && v.search.Peek() == "" {
			list.ScrollTo(i, style.Center)
		}
		ui.Divider()
		ui.DynamicOn(func() int {
			i := v.selected.Get()
			if i < 0 {
				return -1
			}
			if _, ok := slices.BinarySearch(v.rows.Get(), i); !ok {
				return -1
			}
			return i
		}, v.selection)
	})
}

func (v *view) reorder(indexes []int, to int) {
	if len(indexes) != 1 {
		return
	}
	if strings.TrimSpace(v.search.Peek()) != "" {
		v.notice.Set("筛选中不能拖动排序。清空搜索或用“移动”指定文件中的位置")
		return
	}
	from := indexes[0]
	if to > from {
		to--
	}
	v.move(from, to)
}

func (v *view) ruleRow(i int, r ui.ListRow) {
	item := v.p.Rules[i]
	label := item.Payload
	if label == "" {
		label = "其余流量"
	}
	// List owns the virtual row's key. Give only our content a lookup key.
	ui.Row().Key(fmt.Sprintf("rule-%d", i+1)).Style(tableRow, style.Radius(6), style.Hover(style.Background(kit.Tokens.SubCardHover)),
		style.When(r.Selected, style.Background(kit.Tokens.AccentSoft))).Children(func() {
		ui.Text(strconv.Itoa(i + 1)).Style(ordinal)
		ui.Show(func() bool { return !v.narrow.Get() }, func() { ui.Text(item.Type).Style(ruleType) })
		ui.Column().Style(flex).Children(func() {
			ui.Text(label).Style(kit.TextBody, line, style.When(r.Selected, style.TextColor(kit.Tokens.AccentFg))).TooltipTruncated()
			ui.Show(v.narrow, func() { ui.Text(item.Type).Style(caption) })
		})
		if lineNo := v.p.DefinitionLine(item.Target); lineNo > 0 && v.opts.Locate != nil && item.Type != "SUB-RULE" {
			textLink(item.Target, "定位策略 "+item.Target, fmt.Sprintf("rule-target-%d", i+1), 120, style.Start, func() {
				v.selected.Set(i)
				v.locate(lineNo)
			})
		} else {
			ui.Text(item.Target).Style(strategy)
		}
		ui.DynamicOn(func() policy.Status {
			if d := v.diagnosis(); d != nil && i < len(d.Result.Trace) {
				return d.Result.Trace[i].Status
			}
			return ""
		}, func(status policy.Status) {
			title, color := statusStyle(status)
			ui.Text(title).Style(outcome, style.TextColor(color))
		})
		if v.opts.Locate != nil {
			textLink(fmt.Sprintf("L%d", item.Line), fmt.Sprintf("定位第 %d 条规则", i+1), fmt.Sprintf("rule-line-%d", i+1), 66, style.End, func() {
				v.selected.Set(i)
				v.locate(item.Line)
			})
		} else {
			ui.Text(fmt.Sprintf("L%d", item.Line)).Style(location)
		}
	})
}

func textLink(text, label, key string, width float32, align style.Alignment, click func()) {
	ui.ButtonBase().Key(key).Label(label).OnClick(click).BaseStyle(
		style.Width(width), style.Height(kit.ControlHeight(kit.SizeSM)), style.NoShrink(true),
		style.Align(align), style.Justify(style.Center), style.Cursor(style.CursorPointer), style.Radius(6),
		style.Hover(style.Background(kit.Tokens.AccentSoftHover)),
	).Children(func() {
		ui.Text(text).Style(kit.TextBody, line, style.TextColor(kit.Tokens.AccentFg), style.MaxWidth(style.Fill))
	})
}

func statusStyle(s policy.Status) (string, style.Color) {
	switch s {
	case policy.Hit:
		return "命中", kit.Tokens.Success
	case policy.Unknown:
		return "待验证", kit.Tokens.Warning
	case policy.Skipped:
		return "跳过", kit.Tokens.Warning
	case policy.Shadowed:
		return "被遮挡", kit.Tokens.TextSecondary
	case policy.Possible:
		return "候选", kit.Tokens.Warning
	case policy.Miss:
		return "不符合", kit.Tokens.TextMuted
	case policy.Unreached:
		return "未执行", kit.Tokens.TextMuted
	}
	return "—", kit.Tokens.TextMuted
}

func (v *view) selection(i int) {
	if i < 0 {
		ui.Row().Style(row, style.MinHeight(38)).Children(func() {
			ui.Text(func() string {
				return fmt.Sprintf("%d / %d 条  ·  选择规则查看详情，回车定位配置行", len(v.rows.Get()), len(v.p.Rules))
			}).Style(caption, flex)
			if v.opts.Locate != nil && v.p.RulesLine > 0 {
				button("定位规则区", "rules-section", kit.ButtonGhost, func() { v.locate(v.p.RulesLine) })
			}
		})
		return
	}
	r := v.p.Rules[i]
	ui.Column().Style(style.Width(style.Fill), style.Gap(5), style.PaddingTop(8), style.NoShrink(true)).Children(func() {
		ui.Row().Style(row).Children(func() {
			ui.Text(fmt.Sprintf("第 %d 条  ·  L%d", i+1, r.Line)).Style(kit.TextSection, line)
			ui.Text(r.Raw).Style(kit.TextBody, line, flex).Key("rule-selected-raw").TooltipTruncated()
			if v.opts.Locate != nil {
				button("定位原文", "rule-locate", kit.ButtonGhost, func() { v.locate(r.Line) })
			}
			if v.opts.Connections != nil {
				button("关联连接", "rule-connections", kit.ButtonGhost, func() { v.opts.Connections(r.Raw) })
			}
		})
		ui.Row().Style(row, style.Wrap(true)).Children(func() {
			ui.Text(func() string {
				if d := v.diagnosis(); d != nil && i < len(d.Result.Trace) {
					return d.Result.Trace[i].Reason
				}
				return "先符合条件的规则优先"
			}).Style(caption, flex)
			if v.opts.Group != nil && v.p.DefinitionLine(r.Target) > 0 && r.Type != "SUB-RULE" {
				button("查看策略", "rule-group", kit.ButtonGhost, func() { v.opts.Group(r.Target) })
			}
			if r.Type != "SUB-RULE" {
				button("更换策略", "rule-retarget", kit.ButtonSecondary, func() { v.open(retarget, i) }, kit.WithDisabled(v.readOnly))
			}
			button("编辑", "rule-edit", kit.ButtonSecondary, func() { v.open(change, i) }, kit.WithDisabled(v.readOnly))
			button("移动", "rule-move", kit.ButtonSecondary, func() { v.open(reposition, i) }, kit.WithDisabled(func() bool { return v.readOnly() || len(v.p.Rules) <= 1 }))
			button("删除", "rule-delete", kit.ButtonDangerOutline, func() {
				v.preview(fmt.Sprintf("删除第 %d 条规则", i+1), func() ([]byte, error) { return v.p.Delete(i) })
			}, kit.WithDisabled(v.readOnly))
		})
	})
}
