package topology

import (
	"slices"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/ui/kit"
)

type motion struct {
	offset, shown *ui.Signal[ui.Point]
}

type canvas struct {
	Options
	paths   *ui.Memo[[]Path]
	current *ui.Memo[Path]
	graph   *ui.Memo[diagram]
	camera  *ui.Signal[camera]
	stage   ui.Element
	// Each mounted button owns its signals. The index itself is not a
	// signal and is touched only on the UI thread, including cleanup.
	moving map[nodeID]motion
}

const stageLabel = "连接拓扑画布"

// Canvas mounts a bounded flex column, including its own view selector,
// zoom controls and evidence links. The caller provides the surrounding
// page or expanded presentation and keeps Selected and View across mounts.
func Canvas(o Options) ui.Element {
	if o.Selected == nil {
		o.Selected = ui.NewSignal("")
	}
	if o.View == nil {
		o.View = ui.NewSignal(ViewSimple)
	}
	c := &canvas{Options: o, camera: ui.NewSignal(camera{scale: 1}), moving: make(map[nodeID]motion)}
	c.paths = ui.NewMemoFunc(func() []Path {
		if o.Paths == nil {
			return nil
		}
		return o.Paths()
	}, slices.Equal[[]Path])
	c.current = ui.NewMemo(func() Path { return selectedPath(c.paths.Get(), o.Selected.Get()) })
	root := ui.Column().BaseStyle(style.Grow(1), style.MinHeight(0), style.MinWidth(0), style.Gap(4))
	root.Children(func() {
		c.toolbar(root.Size())
		c.viewport()
		c.footer()
	})
	if o.Expanded && o.OnExpand != nil {
		root.OnKey(func(k ui.KeyEvent) bool {
			if k.Mods != 0 || k.Key != ui.KeyEscape {
				return false
			}
			o.OnExpand()
			return true
		})
	}
	return root
}

func (c *canvas) viewport() {
	c.stage = ui.Box().BaseStyle(style.Grow(1), style.MinHeight(0), style.MinWidth(0),
		style.Overflow(style.Clip), style.Radius(10), style.Background(kit.Tokens.SubCardBg),
		style.Cursor(style.CursorGrab), style.Pressed(style.Cursor(style.CursorGrabbing))).
		Focusable().Role(ui.RoleGroup).Label(stageLabel).
		Description("拖动节点调整位置，拖动空白平移，滚轮缩放，双击空白复位。可用方向键平移。")
	size := c.stage.Size()
	c.graph = ui.NewMemoFunc(func() diagram {
		return layout(c.paths.Get(), c.current.Get(), c.View.Get(), size.Get())
	}, func(a, b diagram) bool {
		return a.view == b.view && a.width == b.width && a.height == b.height &&
			slices.Equal(a.nodes, b.nodes) && slices.Equal(a.wires, b.wires)
	})
	c.bindNavigation()
	c.stage.Draw(drawGrid).Children(func() {
		world := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.NoShrink(true),
			style.X(func() float32 { return c.camera.Get().x }),
			style.Y(func() float32 { return c.camera.Get().y }),
			style.Scale(func() float32 { return c.camera.Get().scale }))
		world.Draw(func(p *ui.Painter, r ui.Rect) {
			d := c.graph.Peek()
			for _, edge := range d.wires {
				a, b := d.nodes[edge.from], d.nodes[edge.to]
				drawWire(p, r, c.anchor(a), c.anchor(b), edge.tone)
			}
		})
		ui.Effect(func() {
			c.graph.Get()
			world.Repaint()
		})
		world.Children(func() {
			ui.For(func() []nodeID {
				nodes := c.graph.Get().nodes
				ids := make([]nodeID, len(nodes))
				for i := range nodes {
					ids[i] = nodes[i].id
				}
				return ids
			}, func(id nodeID) nodeID { return id }, func(id nodeID) { c.mountNode(id, world) })
		})
		ui.Show(func() bool { return c.current.Get().ID == "" }, func() {
			ui.Box().Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Bottom(0), style.Right(0),
				style.Align(style.Center), style.Justify(style.Center)).Children(func() {
				ui.Text(func() string {
					if c.Selected.Get() != "" {
						return "所选连接已不在记录中"
					}
					return "暂无连接记录"
				}).Style(kit.TextMuted)
			})
		})
	})
	// Preserve the camera while selecting another live branch, but never
	// open a historical snapshot in a panned/zoomed live viewport.
	type scope struct{ view, engine, executor, version, isolatedID string }
	ui.Watch(func() scope {
		p := c.current.Get()
		s := scope{view: c.View.Get(), engine: p.Engine, executor: p.Executor, version: p.Version}
		if !p.live() {
			s.isolatedID = p.ID
		}
		return s
	}, func(s, _ scope) {
		switch s.view {
		case ViewDetail, ViewProtocol, ViewReturn, ViewSimple:
			c.reset()
		default:
			c.View.Set(ViewSimple)
		}
	})
}

func (c *canvas) mountNode(id nodeID, world ui.Element) {
	item := ui.NewMemo(func() node {
		for _, n := range c.graph.Get().nodes {
			if n.id == id {
				return n
			}
		}
		return node{}
	})
	m := motion{ui.NewSignal(ui.Point{}), ui.NewSignal(ui.Point{})}
	c.moving[id] = m
	ui.OnCleanup(func() { delete(c.moving, id) })
	b := ui.ButtonBase().Style(style.Position(style.Absolute), style.Cursor(style.CursorPointer),
		style.Pressed(style.Cursor(style.CursorGrabbing)), style.Dynamic(func() style.Attr {
			n := item.Get()
			r := n.box
			return style.Of(style.Left(r.X), style.Top(r.Y), style.Width(r.W), style.Height(r.H), nodeStyle(n))
		})).
		Label(func() string { return item.Get().title }).
		Description(func() string { return item.Get().description() }).
		Tooltip(func() string { return item.Get().tooltip(c.current.Get()) }).
		Draggable(m.offset, ui.DraggableOptions{Shown: m.shown, Animation: ui.Animation{Duration: 150 * time.Millisecond}}).
		OnClick(func() { c.activate(item.Peek()) })
	b.Draw(func(p *ui.Painter, r ui.Rect) { drawNode(p, r, item.Peek()) })
	ui.Effect(func() {
		item.Get()
		b.Repaint()
	})
	ui.Effect(func() {
		m.shown.Get()
		world.Repaint()
	})
}

func (c *canvas) activate(n node) {
	if n.id.path == "" {
		return
	}
	if n.id.path != c.current.Peek().ID {
		c.selectPath(n.id.path)
		return
	}
	if c.Selected.Peek() == "" {
		c.selectPath(n.id.path)
	}
	if n.tone == fault && c.OnDiagnose != nil {
		c.OnDiagnose(n.id.path)
		return
	}
	if n.id.role == "transport" {
		c.View.Set(ViewProtocol)
	}
	c.locate(n.id.path, n.field)
}

func (c *canvas) selectPath(id string) {
	if id == "" || c.Selected.Peek() == id {
		return
	}
	c.Selected.Set(id)
	if c.OnSelect != nil {
		c.OnSelect(id)
	}
}

func (c *canvas) locate(id, field string) {
	if c.OnLocate != nil {
		c.OnLocate(id, field)
	} else if c.OnDetails != nil {
		c.OnDetails(id)
	}
}

// The links use the displayed drag position, including the animated return
// after cancellation. The containing element transforms links and buttons
// together, so the hit targets, text and ports share one coordinate system.
func (c *canvas) anchor(n node) ui.Rect {
	r := n.box
	if n.hub() {
		center := r.Center()
		r = centered(center.X, center.Y-9, 46, 46)
	}
	if m, ok := c.moving[n.id]; ok {
		p := m.shown.Peek()
		r.X += p.X
		r.Y += p.Y
	}
	return r
}
