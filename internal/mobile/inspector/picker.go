package inspector

import (
	"cmp"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"nelan/internal/ui/kit"
)

// picker replaces the page body so even a large set of choices has a
// bounded, virtualized touch list and room for the on-screen keyboard.
func picker(title string, options func() []string, current, blank string, choose func(string), back func()) {
	term := ui.NewSignal("")
	ui.Row().Style(row).Children(func() {
		button("返回", "picker-back", kit.ButtonGhost, back)
		ui.Text("选择"+title).Style(kit.TextTitle, flex, line)
	})
	search(term, "picker-search", "搜索"+title)
	values := ui.NewMemoFunc(func() []string {
		q := strings.TrimSpace(strings.ToLower(term.Get()))
		all := options()
		if q == "" {
			return all
		}
		return slices.DeleteFunc(slices.Clone(all), func(v string) bool { return !strings.Contains(strings.ToLower(cmp.Or(v, blank)), q) })
	}, slices.Equal[[]string])
	ui.Show(func() bool { return len(values.Get()) == 0 }, func() {
		empty(kit.IconSearch, "没有匹配项", "请调整搜索词。")
	}, func() {
		ui.List(values, func(v string) string { return v }, func(v string, r ui.ListRow) {
			label := cmp.Or(v, blank)
			touchRow("choice-"+v, label, 50, r.Selected, func() { choose(v) }, func() {
				ui.Text(label).Style(body, line, flex)
				if v == current {
					kit.Icon(kit.IconCheck, 18, kit.Tokens.AccentFg)
				}
			})
		}).Select(ui.NewSignal(current)).OnActivate(choose).RowHeight(50).RowStyle(s.Padding(0)).Style(fill, s.Padding(0)).Label(title + "列表")
	})
}
