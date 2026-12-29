package topology

import (
	"math"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/ui/kit"
)

// The protocol schematic is deliberately distinct from an observed path.
var violet = style.LightDark(style.Hex("#7E4CCD"), style.Hex("#C1A1FF"))

func (t tone) ink() style.Color {
	k := kit.Tokens
	switch t {
	case active:
		return k.Accent
	case secondary:
		return k.BorderStrong
	case principle:
		return violet
	case reference:
		return k.Info
	case unknown:
		return k.TextMuted
	case fault:
		return k.Danger
	case confirmed:
		return k.Success
	default:
		return k.TextSecondary
	}
}

func drawGrid(p *ui.Painter, r ui.Rect) {
	t := kit.Tokens
	for x := r.X + 10; x < r.X+r.W-3; x += 19 {
		for y := r.Y + 10; y < r.Y+r.H-3; y += 19 {
			circle(p, x, y, .88, t.BorderStrong.Alpha(.74))
		}
	}
	p.Border(r, t.Border, 1, 10)
}

func (n node) hub() bool {
	return n.id.view == ViewSimple && n.id.role == "engine"
}

func nodeStyle(n node) style.Attr {
	k := kit.Tokens
	if n.hub() {
		return style.Of(style.Radius(10), style.Hover(style.Background(k.AccentSoft)))
	}
	stroke := n.tone.ink()
	if n.tone == unknown || n.tone == reference {
		stroke = stroke.Alpha(.5)
	}
	return style.Of(style.Radius(9), style.Background(k.CardBg), style.BorderColor(stroke), style.BorderWidth(1),
		style.Hover(style.Background(k.ControlHover), style.BorderColor(n.tone.ink())),
		style.Pressed(style.Background(k.ControlPressed)))
}

func drawNode(p *ui.Painter, r ui.Rect, n node) {
	t := kit.Tokens
	mid := r.Center()
	ink := n.tone.ink()
	title, sub := t.TextPrimary, t.TextSecondary
	switch n.tone {
	case fault:
		title, sub = t.Danger, t.Danger
	case active:
		title = t.AccentFg
	case principle, confirmed:
		title = ink
	case secondary:
		ink = t.TextSecondary
	case unknown:
		title, sub = t.TextSecondary, t.TextMuted
	}
	if n.hub() {
		x, y := mid.X, mid.Y-9
		circle(p, x, y, 30, t.Accent.Alpha(.12))
		circle(p, x, y, 24, t.CardBg)
		p.Border(centered(x, y, 48, 48), t.AccentBorder, 1, 24)
		// Converging lines to a single policy decision.
		var forks ui.Path
		forks.MoveTo(x-8, y-6).LineTo(x, y).LineTo(x-8, y+6).MoveTo(x, y).LineTo(x+10, y)
		p.StrokePath(&forks, 1.6, ink)
		for _, pt := range []ui.Point{{X: x - 9, Y: y - 7}, {X: x - 9, Y: y + 7}, {X: x + 10, Y: y}} {
			circle(p, pt.X, pt.Y, 3.3, ink)
			circle(p, pt.X, pt.Y, 1.7, t.CardBg)
		}
		circle(p, x, y, 3.3, ink)
		textLine(p, n.title, ui.Rect{X: r.X, Y: y + 27, W: r.W, H: 18}, 13, style.Semibold, t.TextPrimary, true)
		return
	}
	x := r.X + 9
	if n.tone == fault {
		n.icon = kit.IconAlert
	}
	if n.icon != nil {
		if r.W >= 130 {
			p.Fill(centered(x+13, mid.Y, 26, 26), ink.Alpha(.1), 7)
			p.Icon(n.icon, centered(x+13, mid.Y, 16, 16), ink)
			x += 33
		} else {
			p.Icon(n.icon, centered(x+7, mid.Y, 14, 14), ink)
			x += 19
		}
	} else {
		circle(p, x+3, mid.Y, 3, ink)
		x += 11
	}
	tw := r.X + r.W - 7 - x
	if n.sub == "" {
		textLine(p, n.title, ui.Rect{X: x, Y: r.Y, W: tw, H: r.H}, 13, style.Semibold, title, false)
		return
	}
	fs := min(float32(13), max(11.5, r.H*.29))
	textLine(p, n.title, ui.Rect{X: x, Y: mid.Y - fs - 3, W: tw, H: fs + 3}, fs, style.Semibold, title, false)
	textLine(p, n.sub, ui.Rect{X: x, Y: mid.Y, W: tw, H: fs + 2}, fs-1, style.Regular, sub, false)
}

// Connect to the facing sides. If their projections overlap horizontally
// use top/bottom ports instead, including after arbitrary node dragging.
func drawWire(p *ui.Painter, r, a, b ui.Rect, t tone) {
	u, v := a.Center(), b.Center()
	dx, dy := v.X-u.X, v.Y-u.Y
	vertical := abs(dx) < (a.W+b.W)/2 && abs(dy) >= (a.H+b.H)/2
	if vertical {
		sign := float32(1)
		if dy < 0 {
			sign = -1
		}
		u.Y += sign * a.H / 2
		v.Y -= sign * b.H / 2
	} else {
		if abs(dx) < (a.W+b.W)/2 {
			return
		}
		sign := float32(1)
		if dx < 0 {
			sign = -1
		}
		u.X += sign * a.W / 2
		v.X -= sign * b.W / 2
	}
	u.X, u.Y = u.X+r.X, u.Y+r.Y
	v.X, v.Y = v.X+r.X, v.Y+r.Y
	dx, dy = v.X-u.X, v.Y-u.Y
	mx, my := (u.X+v.X)/2, (u.Y+v.Y)/2
	var line ui.Path
	line.MoveTo(u.X, u.Y)
	if vertical {
		line.CubeTo(u.X, my, v.X, my, v.X, v.Y)
		dy *= .5
	} else {
		line.CubeTo(mx, u.Y, mx, v.Y, v.X, v.Y)
		dx *= .5
	}
	ink, width := wireStyle(&line, t)
	p.StrokePath(&line, width, ink)
	if length := float32(math.Hypot(float64(dx), float64(dy))); length > 5 && t != unknown {
		// The midpoint tangent also follows a curved link after a drag.
		tx, ty := dx/length*3.5, dy/length*3.5
		var arrow ui.Path
		arrow.MoveTo(mx-tx-ty, my-ty+tx).LineTo(mx, my).LineTo(mx-tx+ty, my-ty-tx)
		p.StrokePath(&arrow, 1.5, ink)
	}
	for _, pt := range []ui.Point{u, v} {
		circle(p, pt.X, pt.Y, 3, ink)
		circle(p, pt.X, pt.Y, 1.7, kit.Tokens.CardBg)
	}
}

func wireStyle(line *ui.Path, t tone) (style.Color, float32) {
	ink := t.ink()
	switch t {
	case secondary:
		return ink, 1.35
	case reference:
		line.Dash(0, 2, 4)
		return ink.Alpha(.63), 1.25
	case principle:
		line.Dash(0, 4, 5)
	case unknown:
		line.Dash(0, 2, 5)
		return ink.Alpha(.72), 1.3
	}
	return ink, 1.9
}

func abs(n float32) float32 { return max(n, -n) }
