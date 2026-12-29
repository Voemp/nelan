package editor

import (
	"fmt"
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	code "github.com/egoist/mygo/ui/editor"

	"nelan/internal/ui/kit"
)

func stroke(path string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" width="24" height="24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="` + path + `"/></svg>`))
}

var (
	expandIcon  = stroke("M15 3h6v6m0-6-7 7M9 21H3v-6m0 6 7-7")
	restoreIcon = stroke("M21 9h-6V3m0 6 6-6M3 15h6v6m0-6-6 6")
	linkIcon    = stroke("M10 13a5 5 0 0 0 7.5.5l3-3a5 5 0 0 0-7-7l-1.8 1.8M14 11a5 5 0 0 0-7.5-.5l-3 3a5 5 0 0 0 7 7l1.8-1.8")
	bookIcon    = stroke("M12 6Q7 3 2 5v14q5-2 10 1 5-3 10-1V5q-5-2-10 1v14")
	foldIcon    = stroke("M6 9l6-6 6 6M6 15l6 6 6-6")
	undoIcon    = stroke("M3 10h11a6 6 0 0 1 0 12M9 4l-6 6 6 6")
	redoIcon    = stroke("M21 10H10a6 6 0 0 0 0 12M15 4l6 6-6 6")
	toolbar     = s.Of(s.Width(s.Fill), s.NoShrink(true), s.Align(s.Center), s.Gap(2), s.Padding(2, 4))
	oneLine     = s.Of(s.SingleLine(true), s.MaxLines(1), s.MinWidth(0), s.Overflow(s.Clip))
)

// Compact fills a bounded sidebar slot up to 245 DIPs high.
func (m *Model) Compact() { m.mount(false) }

// Expanded fills the flexible content area supplied by the host.
func (m *Model) Expanded() { m.mount(true) }

func (m *Model) mount(expanded bool) {
	m.expanded = expanded
	st := m.state
	bg := kit.Tokens.SubCardBg
	st.Font.Size, st.LineHeight = 11.5, 1.65
	st.NoStickyScroll, st.KeepFoldMarkers = true, false
	name := "yaml-compact"
	if expanded {
		bg = kit.Tokens.CardBg
		st.Font.Size, st.LineHeight = 13, 1.6
		st.NoStickyScroll, st.KeepFoldMarkers = false, true
		name = "yaml-expanded"
	}
	st.Theme = &code.Theme{
		Background: bg, Text: kit.Tokens.TextPrimary,
		LineNumber: kit.Tokens.TextMuted, ActiveLineNumber: kit.Tokens.AccentFg,
		ActiveLine: kit.Tokens.AccentSoft, ActiveLineGutter: kit.Tokens.AccentSoft,
		Added: kit.Tokens.Success, Modified: kit.Tokens.Warning, Deleted: kit.Tokens.Danger,
	}
	st.Theme.Tokens[code.TokenProperty] = code.TokenStyle{Color: kit.Tokens.AccentFg, Bold: true}
	st.Theme.Tokens[code.TokenNumber] = code.TokenStyle{Color: kit.Tokens.Warning}
	st.Theme.Tokens[code.TokenComment] = code.TokenStyle{Color: kit.Tokens.TextMuted}
	st.Theme.Tokens[code.TokenOperator] = code.TokenStyle{Color: kit.Tokens.TextMuted}
	st.Theme.Tokens[code.TokenString] = code.TokenStyle{Color: kit.Tokens.Success}
	st.Theme.Tokens[code.TokenVariable] = code.TokenStyle{Color: kit.Tokens.Success}
	st.RenderFindBar, st.RenderGoToLine = m.findBar, goToLineBar

	panel := ui.Column().Key(name).Style(
		s.Width(s.Fill), s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Overflow(s.Clip),
		s.Radius(12), s.BorderWidth(1), s.BorderColor(kit.Tokens.Border), s.Background(bg),
	)
	if !expanded {
		panel.Style(s.MaxHeight(245))
	}
	size := panel.Size()
	panel.Children(func() {
		m.header(expanded)
		divider()
		hover := ui.NewSignal(-1)
		st.OnInput = func(e code.InputEvent) bool {
			if e.Kind == code.InputPointerMove && e.Button < 0 {
				if off, ok := st.OffsetAt(ui.Point{X: e.X, Y: e.Y}); ok {
					hover.Set(off)
					return false
				}
			}
			hover.Set(-1)
			// The native editor handles Cmd+F before window shortcuts.
			if !expanded && e.Kind == code.InputKeyDown && e.Mods == ui.Cmd && e.Key == ui.KeyF {
				m.Find()
				return true
			}
			return false
		}
		m.view = code.View(st).Key("yaml-document").Style(
			s.Width(s.Fill), s.Grow(1), s.MinWidth(0), s.MinHeight(0),
		)
		if expanded && !m.opts.Phone {
			m.view.Focus()
		}
		m.observe()
		m.watchChanges()
		// A remount keeps the old viewport's scroll offset. Once the new
		// viewport is measured, reveal the caret without changing selections.
		ui.Watch(m.view.Size().Get, func(size, _ ui.Size) {
			if size.Height > 0 {
				if r, ok := st.Rect(st.Cursor()); ok && (r.Y < 0 || r.Y+r.H > size.Height) {
					st.Run(code.ScrollCursorCenter)
				}
			}
		})
		m.hover(hover, expanded)
		footer := func() {
			divider()
			m.footer(expanded)
		}
		if expanded {
			footer()
		} else {
			// The smallest desktop window has room for the toolbar and
			// two source lines. Keep the caret visible and put the rest
			// of the actions in the section menu or expanded view.
			ui.Show(func() bool { return size.Get().Height >= 118 }, footer)
		}
	})
}

func divider() {
	ui.Box().Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(kit.Tokens.Border))
}

func tool(icon *ui.SVG, title string, click func()) ui.Element {
	return kit.IconButton(icon, title, kit.WithSize(kit.SizeSM), kit.WithOnClick(click)).Tooltip(title)
}

func (m *Model) header(expanded bool) {
	bar := ui.Row().Style(toolbar)
	label, size := "config.yaml", kit.SizeSM
	if m.opts.Phone {
		label, size = "区段", kit.SizeLG
	} else if expanded {
		bar.Style(s.Padding(6, 10))
	}
	bar.Children(func() {
		kit.Button(label, kit.WithIcon(kit.IconCode), kit.WithVariant(kit.ButtonGhost),
			kit.WithAriaLabel("跳转到配置区段"), kit.WithKey("yaml-sections"),
			kit.WithSize(size), kit.WithStyle(s.Padding(0, 5), s.Gap(4)),
		).PopoverMenuButton(m.sections).Tooltip("跳转到配置区段").Children(func() {
			kit.Icon(kit.IconChevronDown, 12, kit.Tokens.TextMuted)
		})
		ui.Show(m.Dirty, func() {
			ui.Text("草稿").Style(kit.TextCaption, s.TextColor(kit.Tokens.Warning), oneLine)
		})
		ui.Box().Style(s.Grow(1), s.MinWidth(0))
		if expanded {
			action := tool
			if m.opts.Phone {
				action = func(icon *ui.SVG, title string, click func()) ui.Element {
					return kit.IconButton(icon, title, kit.WithSize(kit.SizeLG), kit.WithOnClick(click))
				}
			}
			action(undoIcon, "撤销", m.Undo).Disabled(func() bool {
				m.state.Version()
				return !m.state.Buffer.CanUndo()
			})
			action(redoIcon, "重做", m.Redo).Disabled(func() bool {
				m.state.Version()
				return !m.state.Buffer.CanRedo()
			})
			action(kit.IconSearch, "查找配置", m.Find).Key("yaml-find")
			action(foldIcon, "折叠或展开全部区段", m.toggleFolds).Key("yaml-fold")
			if m.opts.Export != nil && !m.opts.Phone {
				tool(kit.IconDownload, "导出 YAML", m.Export).Key("yaml-export").Disabled(m.state.Composing)
			}
		}
		if m.opts.Expand != nil {
			icon, label := expandIcon, "放大编辑器"
			if expanded {
				icon, label = restoreIcon, "返回工作区"
			}
			tool(icon, label, func() { m.opts.Expand(!expanded) }).Key("yaml-expand")
		}
	})
}

func (m *Model) sections(menu *ui.Menu) {
	d := m.outline()
	if d != nil {
		for _, p := range d.sections {
			label := p.path
			if label == "?" {
				label = "未收录的区段"
			}
			menu.Item(label).Trailing("L" + strconv.Itoa(p.line)).OnClick(func() {
				m.goToPoint(p)
			})
		}
		if len(d.sections) != 0 {
			menu.Separator()
		}
	}
	menu.Item("转到行…").OnClick(func() { m.state.Run(code.GoToLine) })
	menu.Item("查找配置").OnClick(m.Find)
	menu.Item("折叠或展开全部区段").OnClick(m.toggleFolds)
	if !m.expanded && m.opts.Preview != nil && m.state.Buffer.Modified() {
		menu.Item("预览更改").OnClick(m.Preview)
	}
	if m.opts.Export != nil {
		menu.Item("导出 YAML").OnClick(m.Export).Disabled(m.state.Composing())
	}
}

func (m *Model) toggleFolds() {
	if len(m.state.Folded()) > 0 {
		m.state.Run(code.UnfoldAll)
	} else {
		m.state.Run(code.FoldAll)
	}
}

func (m *Model) footer(expanded bool) {
	a := ui.NewMemo(func() annotation { return m.describe(m.state.Cursor()) })
	if m.opts.Phone {
		ui.Row().Style(toolbar).Children(func() {
			m.explainButton(a, true)
			ui.Box().Style(s.Grow(1), s.MinWidth(0))
			ui.Text(func() string { return fmt.Sprintf("L%d", a.Get().line) }).Style(kit.TextCaption, s.NoShrink(true))
			m.actions(false)
		})
		return
	}
	if expanded {
		ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(8, 14), s.Gap(4)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(10)).Children(func() {
				ui.Text(func() string { return a.Get().path }).Style(kit.TextCaption, oneLine, s.Grow(1))
				ui.Text(func() string {
					n := a.Get()
					return fmt.Sprintf("第 %d 行 · 第 %d 列", n.line, n.col)
				}).Style(kit.TextCaption, s.NoShrink(true))
			})
			ui.Text(func() string { return a.Get().summary }).Style(kit.TextBody, s.MaxLines(2))
		})
	}
	bar := ui.Row().Style(toolbar)
	if expanded {
		bar.Style(s.Padding(2, 8, 8, 8))
	}
	bar.Children(func() {
		m.explainButton(a, expanded)
		if !expanded {
			ui.Show(m.Dirty, func() {
				m.actions(false)
			}, func() { m.relatedButton(a, false) })
			return
		}
		m.relatedButton(a, true)
		ui.Box().Style(s.Grow(1), s.MinWidth(0))
		m.actions(true)
	})
}

func (m *Model) actions(expanded bool) {
	disabled := func() bool { return !m.Dirty() || m.state.Composing() }
	size := kit.SizeSM
	if m.opts.Phone {
		size = kit.SizeLG
	}
	kit.IconButton(kit.IconTrash, "放弃草稿", kit.WithSize(size), kit.WithDisabled(disabled),
		kit.WithKey("yaml-discard")).Tooltip("放弃草稿").PopoverMenuButton(func(menu *ui.Menu) {
		menu.Item("确认放弃草稿").Danger().OnClick(m.Discard)
		menu.Item("取消")
	})
	if m.opts.Preview != nil {
		label := "预览"
		if expanded {
			label = "预览更改"
		}
		kit.Button(label, kit.WithSize(size), kit.WithVariant(kit.ButtonPrimary), kit.WithKey("yaml-preview"),
			kit.WithDisabled(disabled), kit.WithStyle(s.Padding(0, 9)), kit.WithOnClick(m.Preview))
	}
}

func (m *Model) relatedButton(a *ui.Memo[annotation], expanded bool) {
	if m.opts.Related == nil {
		return
	}
	n := ui.NewMemo(func() int {
		at := a.Get()
		if m.Dirty() || !at.info.Known || at.problem {
			return 0
		}
		return max(0, m.opts.Related(at.line))
	})
	kit.Button(func() string {
		if expanded {
			return fmt.Sprintf("关联连接 · %d", n.Get())
		}
		return strconv.Itoa(n.Get())
	}, kit.WithIcon(linkIcon), kit.WithKey("yaml-related"), kit.WithVariant(kit.ButtonGhost),
		kit.WithAriaLabel(func() string { return fmt.Sprintf("查看 %d 条关联连接", n.Get()) }),
		kit.WithSize(kit.SizeSM), kit.WithStyle(s.Padding(0, 6), s.TextColor(kit.Tokens.AccentFg)),
		kit.WithDisabled(func() bool { return n.Get() == 0 || m.opts.Reverse == nil }),
		kit.WithOnClick(func() {
			if n.Peek() > 0 && m.opts.Reverse != nil && !m.state.Buffer.Modified() {
				m.opts.Reverse(a.Peek().line)
			}
		}),
	).Tooltip(func() string {
		if m.Dirty() {
			return "草稿尚未应用，无法反查当前连接。"
		}
		return fmt.Sprintf("查看 %d 条关联连接", n.Get())
	})
}
