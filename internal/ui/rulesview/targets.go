package rulesview

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/ui/kit"
)

func targetLabel(s string) string {
	if s == "" {
		return "未指定期望"
	}
	return s
}

// Small sets use the regular kit dropdown. A subscription can expose thousands
// of proxies, so don't construct a full popup tree for large target lists.
func (v *view) targetPicker(selected *ui.Signal[string], optional bool) {
	label, key, size := "新的策略", "rule-new-target", kit.WithFullWidth()
	if optional {
		label, key, size = "期望策略", "rules-expected", kit.WithStyle(style.Width(138))
	}
	targets := func() []string {
		names := v.p.Targets()
		if optional {
			return slices.Insert(names, 0, "")
		}
		return names
	}
	if len(v.p.Groups)+len(v.p.Proxies) <= 48 {
		kit.SelectDynamic(selected, targets, size, kit.WithSelectWidth(126), kit.WithKey(key), kit.WithAriaLabel(label),
			kit.WithSelectFormat(func(s string) (string, string) { return targetLabel(s), "" }))
		return
	}
	open := ui.NewSignal(false)
	kit.Button(func() string { return targetLabel(selected.Get()) }, size, kit.WithKey(key), kit.WithIcon(kit.IconSearch), kit.WithAriaLabel(label),
		kit.WithOnClick(func() { open.Set(true) }))
	kit.Modal(open, 460, func(panel ui.Element) {
		all := targets()
		search := ui.NewSignal("")
		choice := ui.NewSignal(selected.Peek())
		rows := ui.NewMemoFunc(func() []string {
			term := strings.ToLower(strings.TrimSpace(search.Get()))
			if term == "" {
				return all
			}
			var out []string
			for _, name := range all {
				if strings.Contains(strings.ToLower(targetLabel(name)), term) {
					out = append(out, name)
				}
			}
			return out
		}, slices.Equal[[]string])
		apply := func(name string) { selected.Set(name); open.Set(false) }
		panel.Children(func() {
			ui.Text(label).Style(kit.TextTitle)
			kit.TextField(search, kit.WithFullWidth(), kit.WithLeadingIcon(kit.IconSearch), kit.WithAriaLabel("筛选策略名称"), kit.WithPlaceholder("搜索组或节点"))
			ui.Column().Style(fill).Children(func() {
				list := ui.List(rows, func(name string) string { return name }, func(name string, r ui.ListRow) {
					ui.Row().Style(row, style.Height(36), style.PaddingX(10), style.Radius(6),
						style.When(r.Selected, style.Background(kit.Tokens.AccentSoft))).Children(func() {
						ui.Text(targetLabel(name)).Style(kit.TextBody, line, flex).TooltipTruncated()
						ui.Show(r.Selected, func() { kit.Icon(kit.IconCheck, 14, kit.Tokens.AccentFg) })
					})
				}).RowHeight(36).Select(choice).RowLabel(targetLabel).OnActivate(apply)
				list.Style(fill).Label("可选策略")
				list.Children(func() { ui.Text("没有符合条件的策略").Style(kit.TextMuted, style.Padding(12)) })
				if i := slices.Index(all, selected.Peek()); i >= 0 {
					list.ScrollTo(i, style.Center)
				}
			})
			ui.Row().Style(row, style.Justify(style.End)).Children(func() {
				button("取消", "rules-picker-cancel", kit.ButtonSecondary, func() { open.Set(false) })
				button("使用策略", "rules-picker-apply", kit.ButtonPrimary, func() { apply(choice.Peek()) },
					kit.WithDisabled(func() bool { return !slices.Contains(rows.Get(), choice.Get()) }))
			})
		})
	}, kit.WithModalTitle("搜索策略"), kit.WithModalStyle(style.Height(460), style.MaxHeight(style.Fill), style.Gap(10)))
}
