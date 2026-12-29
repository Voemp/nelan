package reviewview

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/profile"
	"nelan/internal/ui/kit"
)

// HistoryOptions takes the immutable, newest-first result of Manager.History.
// Preview receives the full version, never a display prefix or a list index.
type HistoryOptions struct {
	Items   []profile.Revision
	Current string
	Back    func()
	Preview func(version string)
}

func savedAt(r profile.Revision) string {
	if r.SavedAt.IsZero() {
		return "时间未知"
	}
	return r.SavedAt.Local().Format("2006-01-02  15:04:05")
}

// History offers previews only. A snapshot on disk does not establish that
// the core ever loaded it or that its external dependencies are available.
func History(o HistoryOptions) {
	root := ui.Column().Style(fill, s.Gap(12), s.Overflow(s.Clip)).Key("history-page").Label("配置版本历史")
	width := root.Size()
	compact := ui.NewMemo(func() bool { return width.Get().Width < 560 })
	root.Children(func() {
		ui.Row().Style(row).Children(func() {
			if o.Back != nil {
				button("返回", "history-back", kit.ButtonSecondary, o.Back)
			}
			ui.Text("版本历史").Style(kit.TextTitle, line, flex)
			if o.Current != "" {
				ui.Text("当前  "+shortVersion(o.Current)).Style(kit.TextMuted, figures, s.TextColor(kit.Tokens.AccentFg))
			}
		})
		ui.Text("这里记录被替换的磁盘配置，可能未经内核验证。回退前会重新比较并校验 YAML，外部资源不随版本恢复。").
			Style(kit.TextMuted, s.NoShrink(true))
		if len(o.Items) == 0 {
			empty("暂无历史版本", "替换有效的配置文件后，可以在这里预览之前的版本。")
			return
		}
		ui.Row().Style(row, s.Background(kit.Tokens.SubCardBg), s.Padding(7, 12), s.Radius(6)).Children(func() {
			ui.Text(fmt.Sprintf("共 %d 个版本", len(o.Items))).Style(caption, flex)
			ui.Text("按保存时间排列 · 最新在前").Style(caption)
		})
		preview := func(r profile.Revision) {
			if o.Preview != nil && r.Version != "" && r.Version != o.Current {
				o.Preview(r.Version)
			}
		}
		ui.List(o.Items, func(r profile.Revision) string { return r.Version }, func(r profile.Revision, state ui.ListRow) {
			ui.Row().Style(row, s.Height(64), s.PaddingX(12), s.Gap(12),
				s.Background(kit.Tokens.CardBg), s.Hover(s.Background(kit.Tokens.SubCardHover)),
				s.When(state.Selected, s.Background(kit.Tokens.AccentSoft))).Children(func() {
				kit.Icon(kit.IconLogs, 18, kit.Tokens.AccentFg)
				ui.Box().Style(flex, s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(24),
					s.When(compact, s.Direction(s.Vertical), s.Align(s.Start), s.Gap(3))).Children(func() {
					ui.Text(savedAt(r)).Style(kit.TextBody, figures)
					ui.Text(shortVersion(r.Version)).Style(kit.TextMuted, figures).Tooltip(clipped(r.Version, 64))
				})
				switch {
				case r.Version == "":
					kit.Badge("版本未知", kit.ToneWarning)
				case r.Version == o.Current:
					kit.Badge("当前版本", kit.ToneAccent)
				default:
					button("预览回退", "history-preview-"+r.Version, kit.ButtonSoftAccent, func() { preview(r) },
						kit.WithAriaLabel("预览回退 "+shortVersion(r.Version)), kit.WithDisabled(o.Preview == nil))
				}
			})
		}).RowHeight(64).Select(ui.NewSignal("none")).RowLabel(func(r profile.Revision) string {
			return savedAt(r) + "，版本 " + shortVersion(r.Version)
		}).OnActivate(preview).Style(fill).Key("history-list").Label("已保存的配置版本")
	})
}
