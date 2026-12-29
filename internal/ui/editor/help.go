package editor

import (
	"fmt"
	"strings"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/fields"
	"nelan/internal/ui/kit"
)

// annotation is safe to use in tooltips and accessibility labels. No YAML
// values, parser messages, comments or user-defined names cross this boundary.
type annotation struct {
	line, col            int
	title, summary, path string
	info                 fields.Info
	problem              bool
}

func (m *Model) describe(offset int) annotation {
	b := m.state.Buffer.Snapshot()
	pos := b.Pos(offset)
	a := annotation{
		line: pos.Line + 1, col: utf8.RuneCountInString(b.Slice(b.LineStart(pos.Line), offset)) + 1,
		title: "配置文件", path: "config.yaml", summary: "将光标移到字段上查看说明。",
	}
	d := m.outline()
	if d == nil {
		a.summary = "正在定位配置字段。"
		return a
	}
	if d.problem != "" {
		a.problem = true
		a.title, a.summary = "检查草稿", d.problem
		if d.line > 0 {
			a.title = fmt.Sprintf("检查第 %d 行", d.line)
		}
		return a
	}
	p, ok := d.at(a.line, a.col)
	if !ok {
		if strings.HasPrefix(strings.TrimSpace(b.Line(pos.Line)), "#") {
			a.title, a.summary = "配置注释", "注释用于帮助阅读，内核不会把它当作配置项。"
		}
		return a
	}
	var version string
	if m.opts.CoreVersion != nil {
		version = m.opts.CoreVersion()
	}
	a.info = p.explain(version)
	a.title, a.summary = a.info.Title, a.info.Summary
	if a.info.Known {
		a.path = p.path
	}
	return a
}

func (m *Model) hover(offset *ui.Signal[int], expanded bool) {
	a := ui.NewMemo(func() annotation {
		off := offset.Get()
		if off < 0 || off > m.state.Buffer.Len() {
			return annotation{}
		}
		return m.describe(off)
	})
	if expanded {
		m.view.TooltipAtPointer()
	} else {
		m.view.TooltipPlacement(ui.Placement{Side: ui.SideRight, Align: s.Center, Offset: 10}).
			TooltipFollowsPointer(s.Vertical)
	}
	ui.TooltipBase(m.view, "将光标移到字段上查看说明", func(tip ui.Element) {
		tip.Hidden(func() bool { return a.Get().info.Title == "" })
		tip.Style(s.Width(284), s.Padding(12), s.Gap(6), s.Radius(10), s.BorderWidth(1),
			s.Background(kit.Tokens.CardBg), s.BorderColor(kit.Tokens.Border), s.Shadow(kit.CardShadow))
		ui.Text(func() string { return a.Get().title }).Style(kit.TextSection)
		ui.Text(func() string { return a.Get().summary }).Style(kit.TextBody)
		ui.Text(func() string { n := a.Get(); return fmt.Sprintf("%s · L%d", n.path, n.line) }).Style(kit.TextCaption)
	})
}

func (m *Model) explainButton(a *ui.Memo[annotation], expanded bool) {
	open := ui.NewSignal(false)
	size, width := kit.SizeSM, float32(338)
	if m.opts.Phone {
		size, width = kit.SizeLG, 284
	}
	button := kit.Button(func() string { return a.Get().title }, kit.WithIcon(bookIcon), kit.WithKey("yaml-help"),
		kit.WithAriaLabel(func() string { return "查看说明 · " + a.Get().title }),
		kit.WithSize(size), kit.WithVariant(kit.ButtonGhost),
		kit.WithStyle(s.Padding(0, 5), s.MinWidth(0), s.NoShrink(false), s.Justify(s.Start), s.Overflow(s.Clip),
			s.When(func() bool { return a.Get().problem }, s.TextColor(kit.Tokens.Danger))),
		kit.WithOnClick(func() { open.Set(!open.Peek()) }),
	)
	if !expanded {
		button.Style(s.Grow(1))
	}
	place := ui.Placement{Side: ui.SideRight, Offset: 8}
	if expanded {
		place.Side = ui.SideTop
	}
	ui.Popover(button, open, func(panel ui.Element) {
		panel.Style(s.Width(width), s.MaxHeight(440), s.Background(kit.Tokens.CardBg), s.Padding(12), s.Gap(8))
		ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
			kit.Icon(bookIcon, 16, kit.Tokens.AccentFg)
			ui.Text(func() string { return a.Get().title }).Style(kit.TextSection, oneLine, s.Grow(1))
			tool(kit.IconClose, "关闭字段说明", func() { open.Set(false) })
		})
		ui.Text(func() string {
			n := a.Get()
			return fmt.Sprintf("%s · L%d", n.path, n.line)
		}).Style(kit.TextCaption)
		ui.ScrollView().Style(s.MinHeight(0), s.MaxHeight(330), s.Width(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				ui.Text(func() string { return a.Get().summary }).Style(kit.TextBody)
				ui.DynamicOn(func() fields.Info { return a.Get().info }, func(f fields.Info) {
					if f.Title != "" {
						details(f)
					}
				})
				ui.Show(func() bool { d := m.outline(); return d != nil && d.problem != "" && d.line > 0 }, func() {
					kit.Button("定位问题", kit.WithSize(kit.SizeSM), kit.WithOnClick(func() {
						open.Set(false)
						if d := ui.Untrack(m.outline); d != nil {
							m.Locate(d.line)
						}
					}))
				})
			})
		})
	}, place)
}

func details(i fields.Info) {
	c := ui.Current()
	line := func(label, text string) {
		if text == "" {
			return
		}
		ui.Column().Style(s.Gap(2)).Children(func() {
			ui.Text(label).Style(kit.TextCaption)
			ui.Text(text).Style(kit.TextBody)
		})
	}
	line("取值", i.Values)
	line("作用范围", i.Scope)
	line("修改影响", i.Impact)
	line("示例", i.Example)
	line("验证方法", i.Verify)
	if i.Default != "" {
		line("Mihomo "+i.Version+" 默认值", i.Default)
	}
	ui.Text(i.Note).Style(kit.TextCaption)
	if i.Source != "" {
		ui.Row().Style(s.Gap(4)).Children(func() {
			source := func(label, url string) {
				kit.Button(label, kit.WithSize(kit.SizeSM), kit.WithVariant(kit.ButtonSoftAccent),
					kit.WithIcon(kit.IconExternalLink), kit.WithOnClick(func() { c.OpenURL(url) }))
			}
			source("官方文档", i.Source)
			if i.DefaultSource != "" {
				source("版本源码", i.DefaultSource)
			}
		})
	}
}
