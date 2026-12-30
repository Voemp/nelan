package workspace

import (
	"cmp"
	"fmt"
	"runtime"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/device"
	"nelan/internal/fields"
	"nelan/internal/ui/kit"
)

type destination struct {
	page PageID
	name string
	icon *ui.SVG
	key  ui.Key
}

var destinations = []destination{
	{PageHome, "首页", kit.IconHome, ui.Key1},
	{PageProxies, "代理", kit.IconRoutes, ui.Key2},
	{PageConnections, "连接", kit.IconActivity, ui.Key3},
	{PageRules, "规则", kit.IconRules, ui.Key4},
	{PageSubscriptions, "订阅", kit.IconSubscriptions, ui.Key5},
	{PageDevices, "设备", kit.IconDevices, ui.Key6},
	{PageDiagnostics, "诊断", kit.IconAnalysis, ui.Key7},
}

var (
	fillPane  = s.Of(s.Grow(1), s.MinHeight(0), s.MinWidth(0), s.Width(s.Fill))
	clientRow = s.Of(s.Align(s.Center), s.Gap(8), s.NoShrink(true), s.Width(s.Fill))
	clipLabel = s.Of(s.MinWidth(0), s.SingleLine(true), s.NoWrap(true), s.Overflow(s.Clip))
	navText   = s.Of(s.FontSize(13.5), s.NoShrink(true), clipLabel)
)

func action(label, key string, variant kit.ButtonVariant, run func(), extra ...kit.ButtonOption) ui.Element {
	opts := []kit.ButtonOption{kit.WithKey(key), kit.WithVariant(variant), kit.WithSize(kit.SizeSM), kit.WithOnClick(run)}
	return kit.Button(label, append(opts, extra...)...)
}

func (v *clientView) shortcuts() {
	for _, d := range destinations {
		ui.Shortcut(ui.Cmd, d.key, func() { v.navigate(d.page) })
	}
	ui.Shortcut(ui.Cmd, ui.KeyB, v.collapse)
	ui.Shortcut(ui.Cmd, ui.KeyK, v.openSearch)
	ui.Shortcut(ui.Cmd, ui.KeyComma, func() { v.navigate(PageSettings) })
	ui.Shortcut(ui.Cmd, ui.KeyPeriod, func() { v.expandEditor(v.w.activePage.Peek() != PageEditor) })
	ui.Shortcut(ui.Cmd, ui.KeyS, v.editor.Preview)
	ui.Shortcut(ui.Cmd, ui.KeyN, func() {
		if v.enabled.Peek() && v.w.form.Peek() == nil {
			v.navigate(PageAccess)
			v.w.openNewProfileModal()
		} else {
			v.navigate(PageSubscriptions)
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyF, func() {
		switch v.w.activePage.Peek() {
		case PageConnections:
			v.list.Focus()
		case PageProxies:
			v.proxies.Focus()
		case PageEditor:
			v.editor.Find()
		case PageApps, PageOverride, PageLogs:
			v.w.focusActiveSearch()
			if !v.c.FocusTakesText() {
				// Empty access pages may have no filter to focus.
				v.openSearch()
			}
		default:
			v.openSearch()
		}
	})
	ui.Shortcut(0, ui.KeyEscape, func() {
		switch v.w.activePage.Peek() {
		case PageEditor:
			v.expandEditor(false)
		case PageTopology:
			v.backFromGraph()
		case PageReview:
			v.cancelReview()
		case PageHistory:
			v.navigate(PageEditor)
		case PageAssist:
			v.navigate(PageDiagnostics)
		case PageSync:
			v.navigate(PageRules)
		}
	})
}

func (v *clientView) collapse() {
	v.w.sidebarCollapsed.Set(!v.w.sidebarCollapsed.Peek())
	v.appearance()
}

func (v *clientView) navigate(page PageID) {
	old := v.w.activePage.Peek()
	if old == page {
		return
	}
	v.c.CloseToast(switchToastID)
	if page == PageDiagnostics || page == PageReview {
		v.loadFavorites()
	}
	if page == PageEditor {
		v.editBack = old
	}
	v.w.activePage.Set(page)
}

func (v *clientView) expandEditor(open bool) {
	if open {
		v.navigate(PageEditor)
		return
	}
	back := v.editBack
	if back == PageEditor || back == PageHistory || back == "" || back == PageReview && v.review.Peek() == nil {
		back = PageHome
	}
	v.navigate(back)
}

func (v *clientView) narrow() bool {
	width := v.viewport.Get().Width
	return width > 0 && width < 980
}
func (v *clientView) navWidth() float32 {
	if v.w.sidebarCollapsed.Get() {
		return 64
	}
	w := v.viewport.Get().Width
	if w <= 0 {
		return v.width.Get()
	}
	return min(max(202, w-630), v.width.Get())
}

func (v *clientView) sidebar() {
	w := v.w
	nav := ui.Column().Key("sidebar").Label("sidebar").Style(s.Width(v.navWidth), s.Height(s.Fill), s.NoShrink(true),
		s.Padding(0, 9, 12, 11), s.Gap(4), s.Overflow(s.Clip))
	size := nav.Size()
	rowHeight := func() float32 {
		h := size.Get().Height
		if h > 0 && h < 590 {
			return 32
		}
		if h > 0 && h < 720 {
			return 35
		}
		return 39
	}
	btn := func(title, key string, icon *ui.SVG, click func(), active func() bool) {
		e := ui.ButtonBase().Key(key).Label(title).BaseStyle(navItemBaseStyle).Style(s.Height(rowHeight)).OnClick(click)
		if active != nil {
			e.Checked(active)
		}
		e.Children(func() {
			kit.Icon(icon, 18, s.Color{}).Key(key + "-icon")
			ui.Text(title).Style(navText)
		})
		e.Tooltip(title)
	}
	nav.Children(func() {
		ui.Row().DragWindow().Style(clientRow, s.Height(func() float32 {
			if size.Get().Height < 590 {
				return 38
			}
			return 49
		}), s.Gap(0), s.Overflow(s.Clip)).Children(func() {
			ui.Box().Key("sidebar-logo").Label("sidebar-logo").Style(s.Width(44), s.Height(38), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
				ui.Image(logoBitmap).Key("sidebar-logo-image").Label("sidebar-logo-image").Style(s.Size(30), s.Radius(8), s.NoShrink(true))
			})
			ui.Icon(wordmarkSVG).Key("sidebar-wordmark").Label("nelan").Style(s.Width(80), s.Height(27), s.NoShrink(true), s.TextColor(kit.Tokens.TextPrimary))
		})
		ui.ButtonBase().Key("nav-search").Label("搜索").BaseStyle(navItemBaseStyle,
			s.Height(32), s.Background(kit.Tokens.ControlBg), s.BorderColor(kit.Tokens.Border), s.TextColor(kit.Tokens.TextMuted)).OnClick(v.openSearch).Children(func() {
			kit.Icon(kit.IconSearch, 17, s.Color{})
			ui.Text("搜索").Style(navText, s.Grow(1))
			shortcut := "Ctrl K"
			if runtime.GOOS == "darwin" {
				shortcut = "⌘ K"
			}
			ui.Text(shortcut).Style(kit.TextCaption, s.NoShrink(true), s.PaddingRight(11))
		})
		ui.Box().Style(s.Height(3), s.NoShrink(true))
		for _, d := range destinations {
			btn(d.name, "nav-"+string(d.page), d.icon, func() {
				if d.page == PageRules {
					v.resetRuleView()
				}
				if d.page == PageDiagnostics {
					v.appMode = false
				}
				v.navigate(d.page)
			}, func() bool {
				p := w.activePage.Get()
				return d.page == p || p == PageTopology && d.page == PageConnections || p == PageSync && d.page == PageRules || p == PageAssist && d.page == PageDiagnostics
			})
		}
		ui.Box().Style(s.Grow(1), s.MinHeight(0))
		ui.Show(func() bool { return !w.sidebarCollapsed.Get() }, func() {
			ui.Show(func() bool { return v.mesh.Get().Mode == device.Remote }, func() {
				ui.ButtonBase().Label("查看设备出口").OnClick(func() { v.navigate(PageDevices) }).BaseStyle(
					s.Width(s.Fill), s.Padding(12), s.Gap(6), s.Background(kit.Tokens.AccentSoft), s.Radius(10)).Children(func() {
					ui.Text("代理终端").Style(kit.TextSection)
					ui.Text(func() string { return "由 " + v.mesh.Get().Exit.Name + " 执行分流" }).Style(kit.TextMuted, clipLabel, s.Width(s.Fill))
				})
			}, func() {
				ui.Show(func() bool { return w.activePage.Get() != PageEditor && (v.doc.Get() != nil || v.editor.Dirty()) }, func() {
					ui.Column().Style(s.Width(s.Fill), s.Height(func() float32 {
						h := size.Get().Height
						return max(84, min(245, h*0.28, h-rowHeight()*9-152))
					}), s.MinHeight(74), s.Overflow(s.Clip)).Children(v.editor.Compact)
				}, func() {
					btn("配置编辑器", "nav-editor", kit.IconCode, func() { v.expandEditor(w.activePage.Peek() != PageEditor) }, func() bool { return w.activePage.Get() == PageEditor })
				})
			})
		}, func() {
			btn("配置编辑器", "nav-editor", kit.IconCode, func() { v.expandEditor(w.activePage.Peek() != PageEditor) }, func() bool { return w.activePage.Get() == PageEditor })
		})
		ui.DynamicOn(w.sidebarCollapsed.Get, func(collapsed bool) {
			if collapsed {
				btn("展开侧边栏", "sidebar-toggle", kit.IconSidebarExpand, v.collapse, nil)
			} else {
				btn("收起侧边栏", "sidebar-toggle", kit.IconSidebarCollapse, v.collapse, nil)
			}
		})
		btn("设置", "nav-settings", kit.IconSettings, func() { v.navigate(PageSettings) }, func() bool { return w.activePage.Get() == PageSettings })
	})
	var dragging bool
	var from, origin float32
	ui.Box().Key("sidebar-resize").Label("拖动调宽侧栏，双击复位").Style(s.Width(5), s.NoShrink(true), s.Height(s.Fill),
		s.Cursor(s.CursorResizeEW), s.Radius(3), s.Hover(s.Background(kit.Tokens.AccentBorder))).OnPointer(func(e ui.PointerEvent) {
		switch e.Kind {
		case ui.PointerPress:
			if e.Button != 0 || w.sidebarCollapsed.Peek() {
				return
			}
			if e.Clicks == 2 {
				v.width.Set(248)
				v.appearance()
				dragging = false
				return
			}
			dragging, from, origin = true, e.Window.X, ui.Untrack(v.navWidth)
		case ui.PointerMove:
			if dragging {
				maxWidth := max(202, min(480, ui.Untrack(v.viewport.Get).Width-630))
				v.width.Set(min(maxWidth, max(202, origin+e.Window.X-from)))
			}
		case ui.PointerRelease:
			if dragging {
				dragging = false
				v.appearance()
			}
		case ui.PointerCancel:
			if dragging {
				v.width.Set(origin)
				dragging = false
			}
		}
	})
}

func (v *clientView) openSearch() {
	v.query.Set("")
	v.search.Set(true)
}

func (v *clientView) showPeer(id string) {
	if _, ok := v.mesh.Peek().Peer(id); !ok {
		kit.ToastInfo(v.c, "设备已不在当前组网中，未切换选择")
		return
	}
	v.deviceReveal.Set(id)
	v.navigate(PageDevices)
}

type searchResult struct {
	label, where string
	run          func()
}

func (v *clientView) results() []searchResult {
	q := strings.ToLower(strings.TrimSpace(v.query.Get()))
	var hits []searchResult
	add := func(label, where string, run func()) {
		if len(hits) < 7 && strings.Contains(strings.ToLower(label+" "+where), q) {
			hits = append(hits, searchResult{label, where, run})
		}
	}
	for _, d := range destinations {
		add(d.name, "页面", func() { v.navigate(d.page) })
	}
	for _, d := range []destination{{page: PageSettings, name: "设置"}, {page: PageAccess, name: "安全接入"}, {page: PageHistory, name: "配置历史"}, {page: PageEditor, name: "配置编辑器"}, {page: PageLogs, name: "日志"}, {page: PageAssist, name: "MCP 与诊断授权"}} {
		add(d.name, "工具", func() {
			if d.page == PageHistory {
				v.showHistory()
				return
			}
			v.navigate(d.page)
		})
	}
	if q == "" {
		return hits
	}
	if d := v.doc.Get(); d != nil {
		// Resolve an exact catalog path without searching raw YAML, provider
		// names or credentials. Internal list indices are zero-based.
		if loc, ok := d.Locate(q); ok {
			if f, known := fields.Lookup(q); known && !f.Sensitive && f.Path == q {
				add(q, fmt.Sprintf("配置 · 第 %d 行", loc.Line), func() { v.locate(loc, true) })
			}
		}
		for _, g := range d.Groups {
			add(g.Name, "策略组", func() { v.proxies.Reveal(g.Name, ""); v.navigate(PageProxies) })
			if len(hits) >= 7 {
				return hits
			}
		}
		for _, p := range d.Proxies {
			add(p.Name, "代理 · "+p.Type, func() { v.proxies.Reveal("", p.Name); v.navigate(PageProxies) })
			if len(hits) >= 7 {
				return hits
			}
		}
		for _, r := range d.Rules {
			add(r.Raw, fmt.Sprintf("规则 · 第 %d 行", r.Line), func() { v.locate(r.Location, true) })
			if len(hits) >= 7 {
				return hits
			}
		}
	}
	for _, p := range v.mesh.Get().Peers {
		if p.ID == "" {
			continue
		}
		detail := p.ID
		if p.IP.IsValid() {
			detail = p.IP.String()
		}
		add(cmp.Or(p.Name, p.ID), "设备 · "+detail, func() { v.showPeer(p.ID) })
		if len(hits) >= 7 {
			return hits
		}
	}
	for _, r := range v.records() {
		if r.ID == "" {
			continue
		}
		where := "连接"
		if r.State != "" {
			where += " · " + string(r.State)
		}
		if at := r.Time(); !at.IsZero() {
			where += " · " + at.Local().Format("15:04:05.000")
		}
		add(cmp.Or(r.App, r.Device)+"  ·  "+r.Target(), where, func() { v.showRecord(r) })
		if len(hits) >= 7 {
			break
		}
	}
	return hits
}

func (v *clientView) dialogs() {
	kit.ModalFor(v.question, 460, func(q *question, panel ui.Element) {
		panel.Label(q.title).Children(func() {
			ui.Text(q.title).Style(kit.TextTitle)
			ui.Text(q.detail).Style(kit.TextBody, s.Width(s.Fill), s.TextColor(kit.Tokens.TextSecondary))
			ui.Row().Style(clientRow, s.Justify(s.End)).Children(func() {
				action("取消", "client-cancel", kit.ButtonSecondary, func() { v.question.Set(nil) })
				action(q.action, "client-confirm", kit.ButtonPrimary, func() { v.question.Set(nil); q.run() })
			})
		})
	})
	kit.Modal(v.search, 520, func(panel ui.Element) {
		panel.Label("全局搜索").Children(func() {
			// Equal labels can refer to new connection IDs or to a different
			// configuration revision. Keep the actions from the latest snapshot.
			hits := ui.NewMemoFunc(v.results, nil)
			open := func(i int) {
				list := hits.Peek()
				if i >= 0 && i < len(list) {
					v.search.Set(false)
					list[i].run()
				}
			}
			var field ui.Element
			kit.TextField(v.query, kit.WithInputRef(&field), kit.WithLeadingIcon(kit.IconSearch),
				kit.WithPlaceholder("搜索页面、代理、规则、配置字段、连接或设备"), kit.WithAriaLabel("全局搜索"), kit.WithKey("global-query"),
				kit.WithFullWidth(), kit.WithOnSubmit(func() { open(0) }))
			field.Focus()
			ui.Show(func() bool { return len(hits.Get()) == 0 }, func() { ui.Text("没有匹配项").Style(kit.TextMuted) })
			ui.Column().Style(s.Gap(3), s.Width(s.Fill)).Children(func() {
				for i := range 7 {
					ui.Show(func() bool { return i < len(hits.Get()) }, func() {
						row := func() searchResult {
							all := hits.Get()
							if i >= len(all) {
								return searchResult{}
							}
							return all[i]
						}
						ui.ButtonBase().Label(func() string { return row().label }).Key(fmt.Sprintf("result-%d", i)).
							BaseStyle(navItemBaseStyle, s.PaddingX(12), s.Height(39)).OnClick(func() { open(i) }).Children(func() {
							ui.Text(func() string { return row().label }).Style(kit.TextBody, s.Grow(1), clipLabel)
							ui.Text(func() string { return row().where }).Style(kit.TextCaption, s.NoShrink(true))
						})
					})
				}
			})
		})
	})
}
