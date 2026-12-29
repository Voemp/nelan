package topology

import (
	"cmp"
	"fmt"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/ui/kit"
)

func (c *canvas) toolbar() {
	t := kit.Tokens
	ui.Row().Style(style.Align(style.Center), style.NoShrink(true), style.Gap(6)).Children(func() {
		kit.Tabs(c.View, func() []kit.TabItem {
			return []kit.TabItem{
				{ID: ViewSimple, Label: "简图"}, {ID: ViewDetail, Label: "详图"},
				{ID: ViewProtocol, Label: "协议"}, {ID: ViewReturn, Label: "回程"},
			}
		}, kit.WithTabSize(kit.SizeSM), kit.WithAriaLabel("拓扑视图"))
		context := func() string { return c.current.Get().context(c.View.Get()) }
		ui.Text(context).Style(kit.TextCaption, style.MinWidth(0), style.Grow(1),
			style.PaddingLeft(4), style.SingleLine(true), style.When(func() bool {
				return c.current.Get().Historical || c.current.Get().Predicted
			}, style.TextColor(t.Warning))).Tooltip(context)
		ui.Row().Style(style.Align(style.Center), style.NoShrink(true)).Children(func() {
			kit.IconButton(nil, "缩小", kit.WithSize(kit.SizeSM), kit.WithOnClick(func() { c.zoomCenter(1 / 1.2) })).
				Tooltip("缩小").Draw(func(p *ui.Painter, r ui.Rect) {
				m := r.Center()
				p.Line(m.X-5, m.Y, m.X+5, m.Y, 1.5, t.TextSecondary)
			})
			kit.Button(func() string { return fmt.Sprintf("%.0f%%", c.camera.Get().scale*100) },
				kit.WithSize(kit.SizeSM), kit.WithVariant(kit.ButtonGhost), kit.WithStyle(style.Width(52), style.Padding(0)),
				kit.WithOnClick(c.reset), kit.WithAriaLabel("重置视图")).Tooltip("还原缩放和节点位置")
			kit.IconButton(kit.IconPlus, "放大", kit.WithSize(kit.SizeSM), kit.WithOnClick(func() { c.zoomCenter(1.2) })).Tooltip("放大")
			kit.IconButton(nil, "适应画布", kit.WithSize(kit.SizeSM), kit.WithOnClick(c.fit)).Tooltip("适应画布，保留节点位置").
				Draw(func(p *ui.Painter, r ui.Rect) {
					m := r.Center()
					for _, x := range []float32{-1, 1} {
						for _, y := range []float32{-1, 1} {
							p.Line(m.X+6*x, m.Y+3*y, m.X+6*x, m.Y+6*y, 1.5, t.TextSecondary)
							p.Line(m.X+3*x, m.Y+6*y, m.X+6*x, m.Y+6*y, 1.5, t.TextSecondary)
						}
					}
					circle(p, m.X, m.Y, 1.5, t.TextSecondary)
				})
			if c.OnExpand != nil {
				label := "展开画布"
				if c.Expanded {
					label = "收起画布"
				}
				kit.IconButton(nil, label, kit.WithSize(kit.SizeSM), kit.WithOnClick(c.OnExpand)).Tooltip(label).
					Draw(func(p *ui.Painter, r ui.Rect) {
						m := r.Center()
						inner, outer := float32(2), float32(6)
						if c.Expanded {
							inner, outer = outer, inner
						}
						for _, s := range []float32{-1, 1} {
							var arrow ui.Path
							arrow.MoveTo(m.X+inner*s, m.Y-inner*s).LineTo(m.X+outer*s, m.Y-outer*s)
							arrow.MoveTo(m.X+inner*s, m.Y-outer*s).LineTo(m.X+outer*s, m.Y-outer*s).LineTo(m.X+outer*s, m.Y-inner*s)
							p.StrokePath(&arrow, 1.5, t.TextSecondary)
						}
					})
			}
		})
	})
}

type crumb struct{ field, label string }

func (p Path) trail(view string) []crumb {
	if view == ViewReturn {
		last := "暂无回程证据"
		if !p.Predicted {
			switch {
			case p.Delivered != "":
				last = "最后确认 · 应用接收"
			case p.Forwarded != "":
				last = "最后确认 · 转交"
			case p.Received != "" || p.FirstByte != "":
				last = "最后确认 · 分流端接收"
			}
		}
		return []crumb{{"return", last}}
	}
	items := []crumb{{"app", cmp.Or(p.App, p.Device)}, {"rule", p.Rule}, {"group", p.Group}, {"node", p.exit()}, {"target", p.Host}}
	result := items[:0]
	for _, it := range items {
		if it.label != "" {
			result = append(result, it)
		}
	}
	return result
}

func (c *canvas) footer() {
	t := kit.Tokens
	ui.Show(func() bool { return c.current.Get().ID != "" }, func() {
		ui.Row().Style(style.Height(kit.ControlHeight(kit.SizeSM)), style.Align(style.Center), style.NoShrink(true), style.Gap(5)).Children(func() {
			ui.Box().Style(style.Size(6), style.Radius(3), style.NoShrink(true), style.Background(t.Accent),
				style.When(func() bool { return c.current.Get().Historical || c.current.Get().Predicted }, style.Background(t.TextMuted)),
				style.When(func() bool { return c.current.Get().Failure != "" }, style.Background(t.Danger)))
			ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Align(style.Center), style.Overflow(style.Scroll)).
				ScrollbarAxes(true, false).Scrollbars(false).Children(func() {
				items := func() []crumb { return c.current.Get().trail(c.View.Get()) }
				ui.For(items, func(v crumb) string { return v.field }, func(it crumb) {
					ui.Show(func() bool { list := items(); return len(list) > 0 && list[0].field != it.field }, func() {
						ui.Text("›").Style(style.FontSize(15), style.TextColor(t.TextMuted), style.NoShrink(true))
					})
					ui.ButtonBase().Label("定位"+it.label).Tooltip(it.label).Style(style.NoShrink(true),
						style.MaxWidth(162), style.Height(kit.ControlHeight(kit.SizeSM)), style.Padding(0, 6), style.Radius(7),
						style.TextColor(t.TextSecondary), style.Cursor(style.CursorPointer),
						style.Hover(style.Background(t.ControlHover), style.TextColor(t.AccentFg))).
						OnClick(func() { c.locate(c.current.Peek().ID, it.field) }).
						Children(func() { ui.Text(it.label).Style(style.FontSize(12), style.SingleLine(true)) })
				})
			})
			ui.Show(func() bool { return c.current.Get().Failure != "" }, func() {
				err := func() string { return c.current.Get().Failure }
				if c.OnDiagnose == nil {
					ui.Text(err).Style(kit.TextCaption, style.TextColor(t.Danger), style.MaxWidth(146), style.SingleLine(true)).Tooltip(err)
					return
				}
				kit.Button("分析故障", kit.WithSize(kit.SizeSM), kit.WithVariant(kit.ButtonGhost), kit.WithIcon(kit.IconAlert),
					kit.WithStyle(style.TextColor(t.Danger), style.Padding(0, 6)),
					kit.WithOnClick(func() { c.OnDiagnose(c.current.Peek().ID) })).Tooltip(err)
			})
			if c.OnDetails != nil {
				kit.Button("连接详情", kit.WithSize(kit.SizeSM), kit.WithVariant(kit.ButtonGhost), kit.WithIcon(kit.IconExternalLink),
					kit.WithStyle(style.TextColor(t.AccentFg), style.Padding(0, 6)),
					kit.WithOnClick(func() { c.OnDetails(c.current.Peek().ID) }))
			}
		})
	})
}
