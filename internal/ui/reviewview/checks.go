package reviewview

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/ui/kit"
)

func (v *view) checksList() {
	if v.controller && v.RemoveControllers != nil {
		button("预览移除冲突控制接口", "review-remove-controllers", kit.ButtonSoftAccent,
			v.RemoveControllers, kit.WithDisabled(v.busy))
	}
	v.findings(v.checks, "审阅预检与系统影响")
}

func (v *view) findings(items []finding, label string) {
	if v.positions[label] == nil {
		v.positions[label] = ui.NewScrollState()
	}
	list := ui.List(items, func(item finding) int { return item.id }, func(item finding, state ui.ListRow) {
		ui.Column().Style(s.Width(s.Fill), s.Padding(9, 8), s.Gap(5), s.Background(kit.Tokens.CardBg),
			s.When(state.Selected, s.Background(kit.Tokens.AccentSoft))).Children(func() {
			ui.Row().Style(row).Children(func() {
				kit.Badge(item.badge, item.tone)
				ui.Text(item.title).Style(kit.TextSection, line, flex).TooltipTruncated()
				if item.line > 0 {
					v.location(item.line)
				}
			})
			ui.Text(item.detail).Style(kit.TextMuted, s.TextColor(kit.Tokens.TextSecondary), s.Width(s.Fill))
		})
	}).Select(ui.NewSignal(-1)).RowLabel(func(item finding) string {
		return item.badge + "，" + item.title + "，" + item.detail
	}).OnActivate(func(item finding) { v.locate(item.line) }).Style(fill).Label(label)
	list.Element.TrackScroll(v.positions[label])
}

func (v *view) locate(line int) {
	if !v.busy() && line > 0 && v.Locate != nil {
		v.Locate(line)
	}
}

func (v *view) location(n int) {
	label := fmt.Sprintf("第 %d 行", n)
	if v.Locate == nil {
		ui.Text(label).Style(caption, figures)
		return
	}
	kit.Button(label, kit.WithSize(kit.SizeSM), kit.WithVariant(kit.ButtonGhost),
		kit.WithAriaLabel(fmt.Sprintf("定位候选第 %d 行", n)), kit.WithDisabled(v.busy),
		kit.WithOnClick(func() { v.locate(n) }), kit.WithStyle(s.PaddingX(5)))
}
