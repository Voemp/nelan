package editor

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	code "github.com/egoist/mygo/ui/editor"

	"nelan/internal/ui/kit"
)

var (
	barStyle = s.Of(s.MinWidth(0), s.Padding(6), s.Gap(4), s.Background(kit.Tokens.CardBg), s.Radius(10),
		s.BorderWidth(1), s.BorderColor(kit.Tokens.Border), s.Shadow(kit.CardShadow))
	// FindBar needs the native *TextInputElement so it can manage selection,
	// focus, submission, keyboard navigation and composition itself.
	inputStyle = s.Of(s.Width(172), s.MinWidth(0), s.Height(kit.ControlHeight(kit.SizeSM)), s.FontSize(13),
		s.Radius(8), s.Padding(0, 8), s.Background(kit.Tokens.ControlBg), s.TextColor(kit.Tokens.TextPrimary),
		s.BorderWidth(1), s.BorderColor(kit.Tokens.BorderStrong), s.Focused(s.BorderColor(kit.Tokens.Accent)),
		s.Invalid(s.BorderColor(kit.Tokens.Danger)))
)

func (m *Model) findBar(bar ui.Element, f *code.FindBar) {
	// MyGo selects a typed query's first match during layout, after its
	// ordinary input notification. Follow the resulting status as well.
	ui.Watch(func() [2]string { return [2]string{f.Query().Get(), f.Status().Get()} }, func(_, _ [2]string) {
		ui.OnCleanup(ui.Current().After(0, m.state.Refresh))
	})
	bar.Style(barStyle)
	if m.opts.Phone {
		// On touch devices there is no Enter/Shift+Enter shortcut. Keep
		// both directions available even in the editor's narrowest layout.
		ui.Row().Style(s.MinWidth(0), s.Gap(2), s.Align(s.Center)).Children(func() {
			f.QueryInput(ui.TextInput(f.Query()).Placeholder("查找")).Invalid(f.Invalid()).Label("查找文本").
				Style(inputStyle, s.Width(124), s.Grow(1), s.Height(kit.ControlHeightLG))
			kit.IconButton(kit.IconChevronDown, "上一个匹配", kit.WithSize(kit.SizeLG), kit.WithOnClick(f.Previous)).Style(s.Rotate(180))
			kit.IconButton(kit.IconChevronDown, "下一个匹配", kit.WithSize(kit.SizeLG), kit.WithOnClick(f.Next))
			kit.IconButton(kit.IconClose, "关闭查找", kit.WithSize(kit.SizeLG), kit.WithOnClick(f.Close))
		})
		return
	}
	wide := func() bool { return f.Size().Get() > 0 }
	toggle := func(label, help string, on *ui.Signal[bool]) {
		kit.Button(label, kit.WithAriaLabel(help), kit.WithSize(kit.SizeSM), kit.WithVariant(kit.ButtonGhost),
			kit.WithStyle(s.Width(30), s.Padding(0), s.Checked(s.Background(kit.Tokens.AccentSoft), s.TextColor(kit.Tokens.AccentFg))),
			kit.WithOnClick(func() { on.Set(!on.Peek()) }),
		).Checked(on).Tooltip(help)
	}
	ui.Row().Style(s.MinWidth(0), s.Gap(2), s.Align(s.Center)).Children(func() {
		in := f.QueryInput(ui.TextInput(f.Query()).Placeholder("查找"))
		in.Invalid(f.Invalid()).Label("查找文本").Style(inputStyle)
		ui.Show(wide, func() {
			toggle("Aa", "区分大小写", f.CaseSensitive())
			toggle("ab", "全词匹配", f.WholeWord())
			toggle(".*", "正则表达式", f.Regexp())
			toggle("[ ]", "在选区中查找", f.InSelection())
		})
		ui.Show(func() bool { return f.Size().Get() > 1 }, func() {
			ui.Text(func() string {
				if f.Status().Get() == "" {
					return ""
				}
				if f.Invalid().Get() {
					return "表达式无效"
				}
				n, i := f.Matches()
				if n == 0 {
					return "无匹配"
				}
				return fmt.Sprintf("%d / %d", i+1, n)
			}).Style(kit.TextCaption, s.MinWidth(56), s.Padding(0, 4)).Role(ui.RoleStatus)
		})
		ui.Show(wide, func() {
			tool(kit.IconChevronDown, "上一个匹配", f.Previous).Style(s.Rotate(180))
			tool(kit.IconChevronDown, "下一个匹配", f.Next)
		})
		if f.CanReplace() {
			toggle("⇄", "显示或隐藏替换", f.Replacing())
		}
		tool(kit.IconClose, "关闭查找", f.Close)
	})
	ui.Show(f.Replacing(), func() {
		ui.Row().Style(s.MinWidth(0), s.Align(s.Center), s.Gap(4)).Children(func() {
			f.ReplacementInput(ui.TextInput(f.Replacement()).Placeholder("替换为")).Label("替换文本").Style(inputStyle)
			ui.Show(wide, func() {
				kit.Button("替换", kit.WithSize(kit.SizeSM), kit.WithOnClick(f.Replace))
				kit.Button("全部替换", kit.WithSize(kit.SizeSM), kit.WithOnClick(f.ReplaceAll))
			})
		})
	})
}

func goToLineBar(bar ui.Element, g *code.GoToLineBar) {
	bar.Style(barStyle, s.Direction(s.Horizontal), s.Align(s.Center))
	g.Input(ui.TextInput(g.Text()).Placeholder(fmt.Sprintf("行号 1–%d", g.LineCount()))).
		Label("转到行").Style(inputStyle)
	tool(kit.IconClose, "关闭行号定位", g.Close)
}
