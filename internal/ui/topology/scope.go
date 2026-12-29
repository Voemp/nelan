package topology

import (
	"cmp"
	"slices"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/ui/kit"
)

// Several connections may share the same application and exit. Keep a way
// to select an individual record without expanding an unbounded diagram.
func (c *canvas) scope() {
	context := func() string { return c.current.Get().context(c.View.Get()) }
	ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Align(style.Center)).Children(func() {
		ui.Show(func() bool {
			p, v := c.current.Get(), c.View.Get()
			if p.ID == "" {
				return slices.ContainsFunc(c.paths.Get(), func(row Path) bool { return row.live() })
			}
			return p.live() && (v == ViewSimple || v == ViewDetail)
		}, func() {
			open := ui.NewSignal(false)
			trigger := ui.ButtonBase().Label("选择实时连接").Value(context).Tooltip(context).
				Style(style.MaxWidth(style.Fill), style.MinWidth(0), style.Height(kit.ControlHeight(kit.SizeSM)),
					style.Gap(5), style.Padding(0, 6), style.Radius(7), style.Cursor(style.CursorPointer),
					style.Hover(style.Background(kit.Tokens.ControlHover))).
				OnClick(func() { open.Set(!open.Peek()) }).Children(func() {
				ui.Text(func() string { return cmp.Or(context(), "选择实时连接") }).Style(kit.TextCaption, style.MinWidth(0), style.SingleLine(true))
				kit.Icon(kit.IconChevronDown, 13, kit.Tokens.TextMuted)
			})
			ui.Popover(trigger, open, func(panel ui.Element) { c.choices(panel, open) })
		}, func() {
			ui.Text(context).Style(kit.TextCaption, style.MinWidth(0), style.PaddingLeft(4), style.SingleLine(true),
				style.When(func() bool {
					return c.current.Get().Historical || c.current.Get().Predicted
				}, style.TextColor(kit.Tokens.Warning))).Tooltip(context)
		})
	})
}

type choice struct{ id, target, detail string }

func (c *canvas) choices(panel ui.Element, open *ui.Signal[bool]) {
	t := kit.Tokens
	query := ui.NewSignal("")
	matches := ui.NewMemoFunc(func() []choice {
		q := strings.ToLower(strings.TrimSpace(query.Get()))
		list := c.paths.Get()
		var result []choice
		for i := range list {
			p := &list[i]
			if !p.live() {
				continue
			}
			target := cmp.Or(p.Host, "目标未记录")
			detail := join(cmp.Or(p.App, p.Device), p.exit(), p.Time)
			if q != "" && !strings.Contains(strings.ToLower(join(target, detail, p.ID)), q) {
				continue
			}
			result = append(result, choice{p.ID, target, detail})
		}
		return result
	}, slices.Equal[[]choice])
	const rowHeight = 42
	const chrome = 56
	size := c.stage.Size()
	panel.Style(style.Width(350), style.Height(func() float32 {
		rows := max(1, min(5, int((size.Get().Height-chrome)/rowHeight), len(matches.Get())))
		return float32(chrome + rows*rowHeight)
	}), style.Padding(8), style.Gap(6), style.Background(t.CardBg), style.Radius(12), style.BorderColor(t.Border))
	selectOne := func(v choice) {
		open.Set(false)
		c.selectPath(v.id)
	}
	kit.TextField(query, kit.WithInputSize(kit.SizeSM), kit.WithLeadingIcon(kit.IconSearch), kit.WithFullWidth(),
		kit.WithPlaceholder("搜索应用、目标或出口"), kit.WithAriaLabel("搜索实时连接"),
		kit.WithOnSubmit(func() {
			if v := matches.Peek(); len(v) > 0 {
				selectOne(v[0])
			}
		})).Focus()
	ui.Show(func() bool { return len(matches.Get()) > 0 }, func() {
		ui.List(matches, func(it choice) string { return it.id }, func(it choice, _ ui.ListRow) {
			ui.ButtonBase().Label("追踪 "+it.target).Description(join(it.detail, it.id)).
				Tooltip(join(it.target, it.detail, it.id)).
				Style(style.Width(style.Fill), style.Height(rowHeight), style.Align(style.Center), style.Justify(style.Start),
					style.Padding(0, 9), style.Gap(6), style.Radius(7), style.Cursor(style.CursorPointer),
					style.When(func() bool { return c.current.Get().ID == it.id }, style.Background(t.AccentSoft)),
					style.Hover(style.Background(t.ControlHover))).
				OnClick(func() { selectOne(it) }).Children(func() {
				ui.Column().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
					ui.Text(it.target).Style(kit.TextBody, style.SingleLine(true))
					ui.Text(it.detail).Style(kit.TextCaption, style.SingleLine(true))
				})
				ui.Show(func() bool { return c.current.Get().ID == it.id }, func() { kit.Icon(kit.IconCheck, 15, t.Accent) })
			})
		}).Label("实时连接").RowHeight(rowHeight).Style(style.Grow(1), style.MinHeight(0))
	}, func() {
		ui.Text("没有匹配的连接").Style(kit.TextMuted, style.Padding(10))
	})
}

type legendItem struct {
	color tone
	label string
}

func (c *canvas) legend() {
	items := func() []legendItem {
		p := c.current.Get()
		switch c.View.Get() {
		case ViewProtocol:
			return []legendItem{{principle, "原理"}, {reference, "配置依据"}}
		case ViewReturn:
			return []legendItem{{confirmed, "回程记录"}, {unknown, "不可见"}}
		case ViewDetail:
			if !p.Predicted {
				return []legendItem{{active, "连接记录"}, {reference, "配置依据"}, {principle, "协议示意"}}
			}
		}
		if p.Predicted {
			return []legendItem{{reference, "预期路径"}}
		}
		if p.Historical {
			return []legendItem{{active, "历史路径"}, {unknown, "不可见"}}
		}
		return []legendItem{{active, "选中路径"}, {secondary, "其他连接"}}
	}
	ui.Row().Style(style.Align(style.Center), style.NoShrink(true), style.Gap(5), style.PaddingRight(6)).Children(func() {
		ui.For(items, func(it legendItem) tone { return it.color }, func(it legendItem) {
			ui.Box().Style(style.Size(17, 10)).Draw(func(p *ui.Painter, r ui.Rect) {
				var path ui.Path
				path.MoveTo(r.X, r.Center().Y).LineTo(r.X+r.W, r.Center().Y)
				color, width := wireStyle(&path, it.color)
				p.StrokePath(&path, width, color)
			})
			ui.Text(it.label).Style(kit.TextCaption, style.PaddingRight(7), style.SingleLine(true))
		})
	})
}
