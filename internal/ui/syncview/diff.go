package syncview

import (
	"fmt"
	"slices"
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/configsync"
	"nelan/internal/ui/kit"
)

func (p *page) sourceTitle(v *comparison) {
	ui.Row().Style(toolbar).Children(func() {
		ui.Text(v.label).Style(kit.TextSection, flex, s.SingleLine(true)).Tooltip(v.label)
		kit.Badge(scopeLabel(v.module), kit.ToneAccent, s.MaxWidth(210))
		p.button("重新比较", "refresh", kit.ButtonGhost, func() { p.recompare(v, "load") }, kit.WithIcon(kit.IconRefresh))
		p.button("更换来源", "source-settings", kit.ButtonSecondary, func() { p.show(screen{}) })
	})
}

func (p *page) differences(v *comparison) {
	p.sourceTitle(v)
	mode := ui.NewSignal("changes")
	filter := ui.NewSignal("全部差异")
	ui.Row().Style(toolbar, s.PaddingTop(0)).Children(func() {
		kit.Tabs(mode, func() []kit.TabItem {
			return []kit.TabItem{
				{ID: "changes", Label: "差异", Badge: strconv.Itoa(len(v.plan.Changes))},
				{ID: "checks", Label: "来源预检", Badge: strconv.Itoa(len(v.findings))},
			}
		}, kit.WithTabSize(kit.SizeSM), kit.WithAriaLabel("上游比较详情"))
		ui.Box().Style(flex)
		ui.Show(func() bool { return mode.Get() == "changes" }, func() {
			kit.Select(filter, []string{"全部差异", "仅可选项", "仅冲突", "保留本地", "已一致"}, kit.WithSelectWidth(112),
				kit.WithAriaLabel("筛选差异"), kit.WithSelectSize(kit.SizeSM))
		})
		if !v.provisional() && !v.example {
			p.button("重建基线", "reset-base", kit.ButtonGhost, func() { p.recompare(v, "align") })
		}
	})
	if v.provisional() {
		hint := "请核对按键名、名称和规则条件建立的对应关系。未匹配的本地项将保留，上游项按新增处理。"
		if v.proposed != nil {
			hint = "正在预览剪贴板提供的共同版本。请核对差异，确认后将替换此来源和范围的本机基线。"
		}
		ui.Text(hint).Style(kit.TextMuted, s.TextColor(kit.Tokens.Warning), s.Background(kit.Tokens.WarningSoft), s.Width(s.Fill), s.Padding(9, 20), s.NoShrink(true))
	}
	ui.DynamicOn(mode.Get, func(tab string) {
		if tab == "checks" {
			hint := "仅检查来源文件。选择变更后会结合本机其他模块重新预检。"
			if v.example {
				hint = "示例基于当前配置。选择变更后会重新预检。"
			}
			ui.Text(hint).Style(kit.TextCaption, s.Padding(8, 20))
			findingsList(v.findings)
			return
		}
		visible := ui.NewMemoFunc(func() []configsync.Change {
			kind := filter.Get()
			if kind == "全部差异" {
				return v.plan.Changes
			}
			var out []configsync.Change
			for _, c := range v.plan.Changes {
				if kind == "仅可选项" && c.Selectable() || kind == "仅冲突" && c.Kind == configsync.Conflict || kind == string(c.Kind) {
					out = append(out, c)
				}
			}
			return out
		}, slices.Equal)
		columns()
		ui.Show(func() bool { return len(visible.Get()) == 0 }, func() {
			message := "没有符合筛选条件的差异"
			if len(v.plan.Changes) == 0 {
				message = "所选范围已一致"
			}
			empty(message)
		}, func() {
			ui.List(visible, func(c configsync.Change) int { return c.ID }, func(c configsync.Change, _ ui.ListRow) {
				p.changeRow(v, c, !v.provisional() && c.Selectable())
			}).RowHeight(84).RowStyle(s.Radius(0)).Style(fill).Key("sync-changes").Label("逐项差异")
		})
	})
	ui.Divider()
	ui.Row().Style(toolbar).Children(func() {
		if v.provisional() {
			p.button("从剪贴板指定基线", "paste-base", kit.ButtonGhost, func() { p.recompare(v, "paste") })
			ui.Box().Style(flex)
			label := "确认对应并建立基线"
			if v.proposed != nil {
				label = "确认使用指定基线"
			}
			p.button(label, "establish", kit.ButtonPrimary, func() { p.establish(v) })
			return
		}
		kit.Button(func() string {
			if vcount := p.selected.Len(); vcount > 0 && vcount == len(v.available) {
				return "取消全选"
			}
			return "全选可用项"
		}, kit.WithKey("sync-all"), kit.WithVariant(kit.ButtonGhost), kit.WithSize(kit.SizeSM),
			kit.WithDisabled(func() bool { return p.working() || len(v.available) == 0 }), kit.WithOnClick(func() {
				if p.selected.PeekLen() == len(v.available) {
					p.selected.Clear()
					return
				}
				p.selected.Replace(v.available...)
				if len(v.available) > 0 {
					p.locate(v, v.plan.Changes[v.available[0]-1].Line)
				}
			}))
		ui.Text(func() string {
			return fmt.Sprintf("已选 %d 项，共 %d 项可用", p.selected.Len(), len(v.available))
		}).Style(kit.TextCaption, flex, s.SingleLine(true))
		p.button("预览更改", "preview", kit.ButtonPrimary, func() { p.preview(v) }, kit.WithDisabled(func() bool { return p.working() || p.selected.Len() == 0 }))
	})
}

func columns() {
	ui.Row().Style(row, s.Padding(7, 20), s.Background(kit.Tokens.SubCardBg)).Children(func() {
		ui.Text("当前配置").Style(kit.TextCaption, flex)
		ui.Text("上游建议").Style(kit.TextCaption, flex)
	})
}

func empty(text string) {
	ui.Column().Style(fill, s.Justify(s.Center), s.Align(s.Center), s.Padding(14)).Children(func() {
		ui.Text(text).Style(kit.TextMuted)
	})
}

func tone(kind configsync.Kind) kit.StatusTone {
	switch kind {
	case configsync.Conflict, configsync.Delete:
		return kit.ToneDanger
	case configsync.Modify:
		return kit.ToneWarning
	case configsync.Add, configsync.Aligned:
		return kit.ToneSuccess
	case configsync.Move:
		return kit.ToneAccent
	}
	return kit.ToneNeutral
}

func (p *page) changeRow(v *comparison, c configsync.Change, selectable bool) {
	chosen := func() bool { return p.selected.Has(c.ID) }
	ui.Column().Style(s.Width(s.Fill), s.Height(84), s.Gap(4), s.Padding(5, 18, 6, 18), s.When(chosen, s.Background(kit.Tokens.AccentSoft))).Children(func() {
		ui.Row().Style(row, s.Height(32)).Children(func() {
			if selectable {
				ui.ButtonBase().Role(ui.RoleCheckBox).Checked(chosen).Label("选择 "+c.Path).
					Key(fmt.Sprintf("sync-change-%d", c.ID)).Disabled(p.working).
					Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(9), flex, s.Height(32), s.Cursor(s.CursorPointer)).
					OnClick(func() {
						if !v.plan.Matches(p.current()) {
							p.fail(configsync.ErrChanged)
							return
						}
						p.selected.Toggle(c.ID)
						p.locate(v, c.Line)
					}).Children(func() {
					ui.Box().Style(s.Size(17), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Radius(5),
						s.Background(kit.Tokens.ControlBg), s.BorderWidth(1), s.BorderColor(kit.Tokens.BorderStrong),
						s.When(chosen, s.Background(kit.Tokens.Accent), s.BorderColor(kit.Tokens.Accent))).Children(func() {
						ui.Show(chosen, func() { kit.Icon(kit.IconCheck, 12, kit.Tokens.AccentText) })
					})
					ui.Text(c.Path).Style(kit.TextSection, flex, s.SingleLine(true)).Tooltip(c.Path)
				})
			} else {
				ui.Text(c.Path).Style(kit.TextSection, flex, s.SingleLine(true)).Tooltip(c.Path)
			}
			kit.Badge(string(c.Kind), tone(c.Kind))
			if c.Note != "" {
				ui.Text(c.Note).Style(kit.TextCaption, s.MaxWidth(280), s.SingleLine(true)).Tooltip(c.Note)
			}
			if c.Line > 0 && p.opts.Locate != nil {
				p.button(fmt.Sprintf("第 %d 行", c.Line), fmt.Sprintf("line-%d", c.ID), kit.ButtonGhost, func() { p.locate(v, c.Line) })
			}
		})
		ui.Row().Style(row, s.Gap(2), s.Height(32)).Children(func() {
			before, after := c.Before, c.After
			if c.Order && c.From > 0 && c.To > 0 {
				before = fmt.Sprintf("第 %d 条 · %s", c.From, c.Before)
				after = fmt.Sprintf("第 %d 条 · %s", c.To, c.After)
			}
			cell(before, c.Line, false, c.Kind)
			cell(after, c.RemoteLine, true, c.Kind)
		})
		ui.Divider()
	})
}

func cell(text string, line int, incoming bool, kind configsync.Kind) {
	bg, fg := kit.Tokens.SubCardBg, kit.Tokens.TextSecondary
	if kind == configsync.Modify || kind == configsync.Add || kind == configsync.Delete || kind == configsync.Move {
		if incoming {
			bg, fg = kit.Tokens.SuccessSoft, kit.Tokens.Success
		} else {
			bg, fg = kit.Tokens.DangerSoft, kit.Tokens.Danger
		}
	}
	ui.Row().Style(flex, s.Height(32), s.Gap(10), s.Align(s.Center), s.PaddingX(10), s.Background(bg)).Children(func() {
		if line > 0 {
			ui.Text(fmt.Sprintf("L%d", line)).Style(kit.TextCaption, s.NoShrink(true), s.FontFeatures("tnum"))
		}
		ui.Text(text).Style(kit.TextBody, flex, s.SingleLine(true), s.TextColor(fg)).Tooltip(text)
	})
}
