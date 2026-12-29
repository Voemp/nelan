package topology

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/ui/kit"
)

// Sample is a pair of rates in bytes per second. At may be omitted for
// consecutive one-second samples. A measured zero is a valid observation.
type Sample struct {
	At       time.Time
	Down, Up float64
}

const seconds = 60

type rateWindow struct {
	samples [seconds]Sample
	present [seconds]bool
	peak    float64
}

func ratesWindow(samples []Sample) (w rateWindow) {
	if len(samples) == 0 {
		return w
	}
	end := samples[len(samples)-1].At
	for i := len(samples) - 1; i >= 0; i-- {
		s := samples[i]
		age := len(samples) - 1 - i
		if !end.IsZero() && !s.At.IsZero() {
			age = int(end.Sub(s.At).Round(time.Second) / time.Second)
		}
		if age >= seconds {
			break
		}
		if age < 0 || !(s.Down >= 0 && s.Up >= 0) || math.IsInf(s.Down, 1) || math.IsInf(s.Up, 1) {
			continue
		}
		j := seconds - 1 - age
		if !w.present[j] {
			w.samples[j], w.present[j] = s, true
			w.peak = max(w.peak, s.Down, s.Up)
		}
	}
	return w
}

func rateText(n float64) string {
	if n < 1024 {
		return fmt.Sprintf("%.0f B/s", n)
	}
	unit := "B/s"
	for _, next := range []string{"KB/s", "MB/s", "GB/s", "TB/s"} {
		unit = next
		n /= 1024
		if n < 1024 {
			break
		}
	}
	return fmt.Sprintf("%.2f %s", n, unit)
}

func (w *rateWindow) reading(i int) string {
	if i < 0 {
		i = seconds - 1
	}
	s := w.samples[i]
	when := "当前"
	if !s.At.IsZero() {
		when = s.At.Format("15:04:05")
	} else if i != seconds-1 {
		when = fmt.Sprintf("%d 秒前", seconds-1-i)
	}
	if !w.present[i] {
		return when + "  ·  未采样"
	}
	return when + "    ↓ " + rateText(s.Down) + "    ↑ " + rateText(s.Up)
}

const ratesLabel = "最近 60 秒上下行速率"

// Rates fills its bounded parent with the last minute of samples, oldest
// first. The series is right-aligned to the latest observation. Missing
// seconds are left blank rather than interpolated into measured traffic.
func Rates(samples func() []Sample) ui.Element {
	window := ui.NewMemo(func() rateWindow {
		if samples == nil {
			return rateWindow{}
		}
		return ratesWindow(samples())
	})
	cursor := ui.NewSignal(-1)
	el := ui.Box().BaseStyle(style.Grow(1), style.MinHeight(0), style.MinWidth(0),
		style.Cursor(style.CursorCrosshair)).Focusable().Role(ui.RoleImage).Label(ratesLabel)
	el.Description(func() string {
		w := window.Get()
		return w.reading(cursor.Get())
	})
	el.OnPointerMove(func(x, _ float32) {
		width := max(1, el.LayoutBounds().W-6)
		cursor.Set(min(seconds-1, max(0, int(math.Round(float64((x-3)/width*(seconds-1)))))))
	})
	clearCursor := func(in bool) {
		if !in {
			cursor.Set(-1)
		}
	}
	el.OnHover(clearCursor).OnFocus(clearCursor).OnKey(func(k ui.KeyEvent) bool {
		if k.Mods != 0 {
			return false
		}
		i := cursor.Peek()
		if i < 0 {
			i = seconds - 1
		}
		switch k.Key {
		case ui.KeyHome:
			cursor.Set(0)
		case ui.KeyEnd:
			cursor.Set(seconds - 1)
		case ui.KeyLeft:
			cursor.Set(max(0, i-1))
		case ui.KeyRight:
			cursor.Set(min(seconds-1, i+1))
		case ui.KeyEscape:
			if cursor.Peek() < 0 {
				return false
			}
			cursor.Set(-1)
		default:
			return false
		}
		return true
	})
	el.Draw(func(p *ui.Painter, r ui.Rect) {
		if r.W <= 6 || r.H <= 8 {
			return
		}
		w := window.Peek()
		p.Clip(r, 0, func() { w.paint(p, r, cursor.Peek()) })
	})
	ui.Effect(func() {
		window.Get()
		cursor.Get()
		el.Repaint()
	})
	return el
}

func (w *rateWindow) paint(p *ui.Painter, r ui.Rect, cursor int) {
	t := kit.Tokens
	if w.present == [seconds]bool{} {
		textLine(p, "暂无速率数据", r, 12, style.Regular, t.TextMuted, true)
		return
	}
	bottom := r.Y + r.H - 3
	step := (r.W - 6) / (seconds - 1)
	x := func(i int) float32 { return r.X + 3 + float32(i)*step }
	y := func(n float64) float32 { return bottom - float32(n/max(1, w.peak))*(r.H-8) }
	p.Line(r.X, bottom, r.X+r.W, bottom, 1, t.Border)
	for _, series := range []struct {
		color style.Color
		value func(Sample) float64
	}{
		{t.Accent, func(s Sample) float64 { return s.Down }},
		{t.Success, func(s Sample) float64 { return s.Up }},
	} {
		for i := 0; i < seconds; i++ {
			if !w.present[i] {
				continue
			}
			first := i
			var path ui.Path
			last := y(series.value(w.samples[i]))
			previous := last
			path.MoveTo(x(i), last)
			for i+1 < seconds && w.present[i+1] {
				i++
				next := y(series.value(w.samples[i]))
				after := next
				if i+1 < seconds && w.present[i+1] {
					after = y(series.value(w.samples[i+1]))
				}
				c0, c1 := rateControls(previous, last, next, after)
				path.CubeTo(x(i-1)+step/3, c0, x(i)-step/3, c1, x(i), next)
				previous, last = last, next
			}
			if first == i {
				circle(p, x(i), last, 2, series.color)
				continue
			}
			p.StrokePath(&path, 1.6, series.color)
			path.LineTo(x(i), bottom).LineTo(x(first), bottom).Close()
			p.FillPathGradient(&path, ui.LinearGradient{Angle: 180, From: series.color.Alpha(.23), To: series.color.Alpha(.02)})
		}
	}
	if cursor < 0 {
		return
	}
	cx := x(cursor)
	p.Line(cx, r.Y+2, cx, bottom, 1, t.TextMuted.Alpha(.65))
	if w.present[cursor] {
		s := w.samples[cursor]
		for _, point := range []struct {
			y float32
			c style.Color
		}{{y(s.Down), t.Accent}, {y(s.Up), t.Success}} {
			circle(p, cx, point.y, 3.5, t.CardBg)
			circle(p, cx, point.y, 2.4, point.c)
		}
	}
	msg := w.reading(cursor)
	st := style.Of(style.FontSize(11.5), style.FontWeight(style.Medium), style.MaxLines(1))
	layout := p.ShapeText(msg, st, max(1, r.W-18))
	if layout.Truncated && r.H >= 40 {
		msg = strings.Replace(msg, "    ↓ ", "\n↓ ", 1)
		msg = strings.Replace(msg, "    ↑ ", "  ↑ ", 1)
		layout = p.ShapeText(msg, style.Of(style.FontSize(11), style.FontWeight(style.Medium), style.MaxLines(2)), max(1, r.W-18))
	}
	width := min(r.W-2, layout.Width+16)
	left := cx + 9
	if left+width > r.X+r.W {
		left = cx - width - 9
	}
	box := ui.Rect{X: min(r.X+r.W-width-1, max(r.X+1, left)), Y: r.Y + 1, W: width, H: min(r.H-2, layout.Height+8)}
	p.Fill(box, t.ControlBg, 7)
	p.Border(box, t.BorderStrong, 1, 7)
	p.Text(layout, box.X+8, box.Y+(box.H-layout.Height)/2, t.TextPrimary)
}

// Monotone cubic interpolation of equally spaced samples. The harmonic
// mean shares a tangent at joins and flattens at peaks, so a curve never
// overshoots the two measured rates. Missing neighbors repeat the endpoint.
func rateControls(previous, start, end, next float32) (float32, float32) {
	slope := func(a, b float32) float32 {
		if a*b <= 0 {
			return 0
		}
		return 2 * a * b / (a + b)
	}
	return start + slope(start-previous, end-start)/3, end - slope(end-start, next-end)/3
}
