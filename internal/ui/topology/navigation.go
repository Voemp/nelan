package topology

import (
	"math"

	"github.com/egoist/mygo/ui"
)

// Translation is in screen DIPs relative to the center of the viewport.
type camera struct {
	x, y, scale float32
}

func (c *canvas) zoom(factor, x, y float32) {
	r := c.stage.LayoutBounds()
	old := c.camera.Peek()
	z := min(float32(3), max(float32(.35), old.scale*factor))
	ratio := z / old.scale
	x, y = x-r.W/2, y-r.H/2
	c.camera.Set(camera{x - (x-old.x)*ratio, y - (y-old.y)*ratio, z})
}

func (c *canvas) zoomCenter(factor float32) {
	r := c.stage.LayoutBounds()
	c.zoom(factor, r.W/2, r.H/2)
}

func (c *canvas) reset() {
	c.camera.Set(camera{scale: 1})
	for _, m := range c.moving {
		m.offset.Set(ui.Point{})
	}
}

// Fit preserves manual node placement. Reset also restores the initial layout.
func (c *canvas) fit() {
	d := c.graph.Peek()
	x0, y0, x1, y1 := d.width, d.height, float32(0), float32(0)
	changed := false
	for _, n := range d.nodes {
		r := n.box
		if m, ok := c.moving[n.id]; ok {
			p := m.offset.Peek()
			changed = changed || p != (ui.Point{})
			r.X, r.Y = r.X+p.X, r.Y+p.Y
		}
		x0, y0 = min(x0, r.X), min(y0, r.Y)
		x1, y1 = max(x1, r.X+r.W), max(y1, r.Y+r.H)
	}
	if !changed {
		c.camera.Set(camera{scale: 1})
		return
	}
	z := min(1, d.width/(x1-x0+20), d.height/(y1-y0+20))
	c.camera.Set(camera{(d.width - x0 - x1) * z / 2, (d.height - y0 - y1) * z / 2, z})
}

func (c *canvas) bindNavigation() {
	var press ui.Point
	var from camera
	var panning bool
	c.stage.OnPointer(func(ev ui.PointerEvent) {
		if ev.Button != 0 && ev.Kind != ui.PointerCancel {
			return
		}
		switch ev.Kind {
		case ui.PointerPress:
			panning = ev.Clicks != 2
			if !panning {
				c.reset()
				return
			}
			press, from = ev.Window, c.camera.Peek()
		case ui.PointerMove:
			if panning {
				c.camera.Set(camera{from.x + ev.Window.X - press.X, from.y + ev.Window.Y - press.Y, from.scale})
			}
		case ui.PointerRelease:
			panning = false
		case ui.PointerCancel:
			if panning {
				c.camera.Set(from)
			}
			panning = false
		}
	}).OnScroll(func(e ui.ScrollEvent) bool {
		if e.DY == 0 || c.current.Peek().ID == "" {
			return false
		}
		factor := float32(math.Exp(float64(-e.DY) / 320))
		c.zoom(min(1.4, max(.7, factor)), e.X, e.Y)
		return true
	}).OnPinch(func(e ui.Pinch) {
		if e.Scale > 0 {
			c.zoom(e.Scale, e.X, e.Y)
		}
	}).OnKey(func(k ui.KeyEvent) bool {
		if k.Mods != 0 && !(k.Key == ui.KeyEqual && k.Mods == ui.Shift) {
			return false
		}
		cam := c.camera.Peek()
		switch k.Key {
		case ui.KeyHome, ui.Key0:
			c.reset()
		case ui.KeyEqual:
			c.zoomCenter(1.2)
		case ui.KeyMinus:
			c.zoomCenter(1 / 1.2)
		case ui.KeyLeft, ui.KeyRight, ui.KeyUp, ui.KeyDown:
			switch k.Key {
			case ui.KeyLeft:
				cam.x -= 24
			case ui.KeyRight:
				cam.x += 24
			case ui.KeyUp:
				cam.y -= 24
			case ui.KeyDown:
				cam.y += 24
			}
			c.camera.Set(cam)
		default:
			return false
		}
		return true
	})
}
