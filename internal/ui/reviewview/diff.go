package reviewview

import (
	"fmt"
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/profile"
	"nelan/internal/ui/kit"
)

var (
	rail      = s.Of(kit.TextCaption, figures, s.Width(48), s.TextAlign(s.End), s.NoShrink(true))
	lineStyle = s.Of(row, s.Height(kit.ControlHeight(kit.SizeSM)), s.Gap(4), s.PaddingX(6))
)

func (v *view) diff() {
	hunks := v.Review.Diff.Hunks
	if len(hunks) == 0 {
		empty("没有文本差异", "确认后仍将校验并重新加载配置。")
		return
	}
	ui.Row().Style(row).Children(func() {
		ui.Text("YAML 差异").Style(kit.TextSection, line)
		ui.Text(fmt.Sprintf("+%d", v.added)).Style(kit.TextBody, figures, s.TextColor(kit.Tokens.Success))
		ui.Text(fmt.Sprintf("−%d", v.removed)).Style(kit.TextBody, figures, s.TextColor(kit.Tokens.Danger))
		ui.Box().Style(flex)
		if v.canPick() {
			ui.Text(func() string {
				return fmt.Sprintf("已选 %d / %d", v.selectedCount(), len(hunks))
			}).Style(caption, figures)
			kit.Button(func() string {
				if v.selectedCount() > 0 {
					return "清空"
				}
				return "全选"
			}, kit.WithSize(kit.SizeSM), kit.WithVariant(kit.ButtonGhost), kit.WithKey("review-all"),
				kit.WithDisabled(v.busy), kit.WithOnClick(func() {
					v.all.Set(ui.Untrack(v.selectedCount) == 0)
					v.marks.Clear()
				}))
		}
	})
	ui.Row().Style(lineStyle, s.Background(kit.Tokens.SubCardBg), s.Radius(5)).Children(func() {
		ui.Text("旧行").Style(rail)
		ui.Text("新行").Style(rail)
		ui.Text("敏感值已遮蔽").Style(caption, flex, s.PaddingLeft(22))
	})
	list := ui.List(v.rows, func(r diffRow) diffRow { return r }, func(r diffRow, state ui.ListRow) {
		if r.offset == -1 {
			v.hunk(r.hunk, state)
			return
		}
		v.renderLine(hunks[r.hunk].Lines[r.offset], state)
	})
	list.RowHeight(kit.ControlHeight(kit.SizeSM)).RowStyle(s.Radius(0)).Select(v.cursor).RowLabel(func(r diffRow) string {
		if r.offset < 0 {
			return v.titles[r.hunk]
		}
		l := hunks[r.hunk].Lines[r.offset]
		text := clipped(l.Text, 768)
		switch l.Kind {
		case "+":
			return fmt.Sprintf("新增，新第 %d 行，%s", l.NewLine, text)
		case "-":
			return fmt.Sprintf("删除，旧第 %d 行，%s", l.OldLine, text)
		}
		return fmt.Sprintf("上下文，旧第 %d 行，新第 %d 行，%s", l.OldLine, l.NewLine, text)
	}).OnActivate(func(r diffRow) {
		if r.offset >= 0 {
			v.locate(hunks[r.hunk].Lines[r.offset].NewLine)
		} else if v.canPick() && !v.busy() {
			v.marks.Toggle(hunks[r.hunk].ID)
		}
	}).Style(fill).Key("review-diff").Label("配置差异与上下文")
	list.Element.TrackScroll(v.scroll)
}

func (v *view) hunk(i int, state ui.ListRow) {
	id, title := v.Review.Diff.Hunks[i].ID, v.titles[i]
	chosen := func() bool { return v.all.Get() != v.marks.Has(id) }
	if !v.canPick() {
		ui.Row().Style(lineStyle, s.Background(kit.Tokens.SubCardBg), s.When(state.Selected, s.Background(kit.Tokens.AccentSoft))).Children(func() {
			ui.Text(title).Style(kit.TextBody, line, flex, s.TextColor(kit.Tokens.AccentFg)).TooltipTruncated()
		})
		return
	}
	ui.ButtonBase().Role(ui.RoleCheckBox).Checked(chosen).Label(fmt.Sprintf("选择第 %d 项", id)).
		Key(fmt.Sprintf("review-hunk-%d", id)).Disabled(v.busy).
		Style(s.Direction(s.Horizontal), lineStyle, s.Gap(9), s.PaddingX(12), s.Cursor(s.CursorPointer),
			s.Background(kit.Tokens.SubCardBg), s.Hover(s.Background(kit.Tokens.SubCardHover)),
			s.When(state.Selected, s.Background(kit.Tokens.AccentSoftHover)), s.When(chosen, s.Background(kit.Tokens.AccentSoft))).
		OnClick(func() { v.marks.Toggle(id) }).Children(func() {
		ui.Box().Style(s.Size(16), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			s.BorderWidth(1), s.BorderColor(kit.Tokens.BorderStrong), s.Background(kit.Tokens.ControlBg),
			s.When(chosen, s.Background(kit.Tokens.Accent), s.BorderColor(kit.Tokens.Accent))).Children(func() {
			ui.Show(chosen, func() { kit.Icon(kit.IconCheck, 12, kit.Tokens.AccentText) })
		})
		ui.Text(title).Style(kit.TextBody, line, flex, s.TextColor(kit.Tokens.AccentFg)).TooltipTruncated()
	})
}

func (v *view) renderLine(l profile.DiffLine, state ui.ListRow) {
	bg, fg := kit.Tokens.CardBg, kit.Tokens.TextMuted
	switch l.Kind {
	case "+":
		bg, fg = kit.Tokens.SuccessSoft, kit.Tokens.Success
	case "-":
		bg, fg = kit.Tokens.DangerSoft, kit.Tokens.Danger
	}
	ui.Row().Style(lineStyle, s.Background(bg), s.When(state.Selected, s.Background(kit.Tokens.AccentSoft))).Children(func() {
		ui.Text(number(l.OldLine)).Style(rail)
		if l.NewLine > 0 && v.Locate != nil {
			ui.ButtonBase().Label(fmt.Sprintf("定位候选第 %d 行", l.NewLine)).Disabled(v.busy).
				Style(s.Width(48), s.NoShrink(true), s.Height(kit.ControlHeight(kit.SizeSM)), s.Align(s.Center), s.Justify(s.Center),
					s.Cursor(s.CursorPointer), s.Hover(s.Background(kit.Tokens.AccentSoftHover)), s.Radius(5)).
				OnClick(func() { v.locate(l.NewLine) }).Children(func() {
				ui.Text(number(l.NewLine)).Style(rail, s.TextColor(kit.Tokens.AccentFg))
			})
		} else {
			ui.Text(number(l.NewLine)).Style(rail)
		}
		ui.Text(l.Kind).Style(kit.TextSection, s.Width(18), s.TextAlign(s.Center), s.TextColor(fg))
		ui.Text(clipped(l.Text, 768)).Style(kit.TextBody, flex, line, s.TextColor(fg)).TooltipTruncated()
	})
}

func number(n int) string {
	if n <= 0 {
		return ""
	}
	return strconv.Itoa(n)
}
