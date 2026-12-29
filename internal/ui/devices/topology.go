package devices

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/device"
	"nelan/internal/ui/kit"
)

func lineIcon(body string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round">` + body + `</svg>`))
}

var (
	iconDevices = lineIcon(`<rect x="13" y="8" width="8" height="14" rx="2"/><path d="M17 19h.01M9 16H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h13a2 2 0 0 1 2 2M9 16v4H6"/>`)
	monitor     = lineIcon(`<rect x="2" y="3" width="20" height="14" rx="2"/><path d="M12 17v4M8 21h8"/>`)
	laptop      = lineIcon(`<rect x="4" y="4" width="16" height="12" rx="2"/><path d="M4 16l-2 4h20l-2-4"/>`)
	phone       = lineIcon(`<rect x="5" y="2" width="14" height="20" rx="2.5"/><path d="M11 18h2"/>`)
)

func iconFor(n device.Node) *ui.SVG {
	switch strings.ToLower(n.OS) {
	case "android", "ios", "ipados":
		return phone
	case "linux", "freebsd", "openbsd", "synology":
		return kit.IconServer
	case "macos", "darwin":
		return laptop
	default:
		return monitor
	}
}

// topology is rebuilt by DynamicOn only when the displayed path changes.
// Its painters close over immutable values and never read a live signal.
func topology(v diagram) {
	padding := float32(20)
	if v.narrow {
		padding = 10
	}
	ui.Column().Key("devices-map").Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(14),
		s.Background(kit.Tokens.SubCardBg), s.BorderWidth(1), s.BorderColor(kit.Tokens.Border),
		s.Radius(12), s.Padding(18, padding)).
		Draw(func(p *ui.Painter, r ui.Rect) {
			for x := float32(10); x < r.W-8; x += 18 {
				for y := float32(10); y < r.H-8; y += 18 {
					p.Fill(ui.Rect{X: r.X + x, Y: r.Y + y, W: 1.5, H: 1.5}, kit.Tokens.BorderStrong, 1)
				}
			}
		}).Children(func() {
		ui.Row().Style(row, s.Justify(s.Center), s.Gap(6)).Children(func() {
			endpoint(v.from, v.left, v.narrow)
			link(v)
			if v.direct {
				outcome(kit.IconGlobe, "互联网", v.internet, true)
				return
			}
			endpoint(v.to, v.right, v.narrow)
			if !v.narrow {
				fork(v)
				ui.Column().Style(s.Gap(20), s.MinWidth(124), s.NoShrink(true)).Children(func() {
					outcome(kit.IconGlobe, "互联网", v.internet, v.public)
					outcome(kit.IconShield, "安全接入", v.access, v.secure)
				})
			}
		})
		if v.narrow && !v.direct {
			ui.Row().Style(row, s.Justify(s.SpaceAround), s.Wrap(true)).Children(func() {
				outcome(kit.IconGlobe, "互联网", v.internet, v.public)
				outcome(kit.IconShield, "安全接入", v.access, v.secure)
			})
		}
	})
}

func endpoint(n device.Node, caption string, narrow bool) {
	width, iconSize := float32(20), float32(38)
	if narrow {
		width, iconSize = 30, 30
	}
	color := kit.Tokens.AccentFg
	if !n.Online {
		color = kit.Tokens.TextMuted
	}
	ui.Column().Style(s.Width(s.Percent(width)), s.MaxWidth(190), s.Align(s.Center), s.Gap(5)).Children(func() {
		kit.Icon(iconFor(n), iconSize, color)
		ui.Text(nodeName(n)).Style(kit.TextSection, s.MaxWidth(s.Fill), oneLine)
		ui.Text(caption).Style(kit.TextCaption, s.MaxWidth(s.Fill), oneLine)
	})
}

func outcome(icon *ui.SVG, title, caption string, active bool) {
	tone := kit.ToneNeutral
	if active {
		tone = kit.ToneAccent
	}
	ui.Row().Style(s.Align(s.Center), s.Gap(9), s.MinWidth(0)).Children(func() {
		kit.IconTile(icon, tone, 36)
		ui.Column().Style(s.Gap(4), s.MinWidth(0)).Children(func() {
			ui.Text(title).Style(kit.TextSection, oneLine)
			ui.Text(caption).Style(kit.TextCaption, oneLine)
		})
	})
}

func link(v diagram) {
	color, text := kit.Tokens.BorderStrong, kit.Tokens.TextMuted
	if v.active {
		color, text = kit.Tokens.Accent, kit.Tokens.AccentFg
	} else if v.paused {
		color, text = kit.Tokens.Warning, kit.Tokens.Warning
	}
	ui.Column().Style(fill, s.MaxWidth(230), s.Align(s.Center), s.Gap(3)).Children(func() {
		ui.Text(v.link).Style(kit.TextCaption, s.TextColor(text), s.MaxWidth(s.Fill), oneLine)
		ui.Box().Style(s.Width(s.Fill), s.Height(16)).Draw(func(p *ui.Painter, r ui.Rect) {
			if r.W < 16 {
				return
			}
			y, right := r.Y+r.H/2, r.X+r.W-2
			line := new(ui.Path).MoveTo(r.X+1, y).LineTo(right, y)
			if !v.active {
				line.Dash(0, 4, 4)
			}
			p.StrokePath(line, 1.5, color)
			if v.paused {
				x := r.X + r.W/2
				p.Fill(ui.Rect{X: x - 7, Y: y - 7, W: 14, H: 14}, kit.Tokens.SubCardBg, 7)
				p.Border(ui.Rect{X: x - 7, Y: y - 7, W: 14, H: 14}, color, 1.4, 7)
				for _, dx := range []float32{-2, 2} {
					p.Line(x+dx, y-3, x+dx, y+3, 1.5, color)
				}
			} else {
				arrow(p, right, y, color)
			}
		})
		ui.Text(v.detail).Style(kit.TextCaption, s.TextColor(text), s.MaxWidth(s.Fill), oneLine)
	})
}

func fork(v diagram) {
	ui.Box().Style(fill, s.Height(102), s.MaxWidth(190)).Draw(func(p *ui.Painter, r ui.Rect) {
		if r.W < 10 {
			return
		}
		mid, x := r.Y+r.H/2, r.X
		for i, live := range []bool{v.public, v.secure} {
			y, right := mid-31+float32(i*62), x+r.W-3
			path := new(ui.Path).MoveTo(x, mid).LineTo(x+r.W*0.16, mid).
				CubeTo(x+r.W*0.56, mid, x+r.W*0.44, y, x+r.W*0.78, y).LineTo(right, y)
			color := kit.Tokens.Accent
			if !live {
				path.Dash(0, 4, 4)
				color = kit.Tokens.BorderStrong
			}
			p.StrokePath(path, 1.5, color)
			arrow(p, right, y, color)
		}
	})
}

func arrow(p *ui.Painter, x, y float32, color s.Color) {
	p.StrokePath(new(ui.Path).MoveTo(x-5, y-4).LineTo(x, y).LineTo(x-5, y+4), 1.5, color)
}
