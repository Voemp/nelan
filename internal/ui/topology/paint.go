// Package topology draws native, interactive connection paths and rate history.
package topology

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func circle(p *ui.Painter, x, y, radius float32, c style.Color) {
	p.Fill(ui.Rect{X: x - radius, Y: y - radius, W: radius * 2, H: radius * 2}, c, radius)
}

// SingleLine delegates truncation (including mixed CJK and Latin text) to the
// same font shaper used by MyGo's native labels.
func textLine(p *ui.Painter, label string, r ui.Rect, size float32, weight style.Weight, c style.Color, center bool) {
	if r.Empty() || label == "" {
		return
	}
	l := p.ShapeText(label, style.Of(style.SingleLine(true), style.FontSize(size), style.FontWeight(weight)), r.W)
	x := r.X
	if center {
		x += (r.W - l.Width) / 2
	}
	p.Text(l, x, r.Y+(r.H-l.Height)/2, c)
}
