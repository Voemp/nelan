package proxies

import (
	"context"
	"fmt"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/profile"
	"nelan/internal/ui/kit"
)

// This state outlives Page so that opening the expanded editor and coming back
// restores the inspection, including each list's own search and scroll state.
type dependencyBrowser struct {
	doc           *profile.Document
	entry         profile.Location
	index         *ui.Signal[*dependencyIndex]
	query, filter *ui.Signal[string]
	step          *ui.Signal[*dependencyStep]
	scroll        *ui.ScrollState
	jump          *ui.Signal[bool]
}

type dependencyStep struct {
	id         int
	tab, query *ui.Signal[string]
	scroll     *ui.ScrollState
	prev       *dependencyStep
}

func newDependencyBrowser(d *profile.Document, entry profile.Location) *dependencyBrowser {
	return &dependencyBrowser{
		doc: d, entry: entry, index: ui.NewSignal[*dependencyIndex](nil),
		query: ui.NewSignal(""), filter: ui.NewSignal(allDependencies),
		step: ui.NewSignal[*dependencyStep](nil), scroll: ui.NewScrollState(), jump: ui.NewSignal(false),
	}
}

func (p *page) openDependencies(loc profile.Location) {
	p.dependencies.Set(newDependencyBrowser(p.order.Peek().document, loc))
}

func (p *page) dependencyPage(b *dependencyBrowser) {
	ui.Row().Style(line, s.PaddingY(12)).Children(func() {
		small("返回代理", func() { p.dependencies.Set(nil) })
		ui.Text("配置依赖").Style(kit.TextHeading, flex, clip)
		ui.DynamicOn(b.index.Get, func(g *dependencyIndex) {
			if g == nil || len(g.Nodes) == 0 {
				return
			}
			if g.checks == 0 {
				kit.Icon(kit.IconCheckCircle, 15, kit.Tokens.Success)
				ui.Text("未发现循环或失效引用").Style(kit.TextCaption, s.TextColor(kit.Tokens.Success))
				return
			}
			kit.Button(fmt.Sprintf("%d 处待检查", g.checks), kit.WithSize(kit.SizeSM), kit.WithIcon(kit.IconAlert),
				kit.WithStyle(s.TextColor(kit.Tokens.Warning)), kit.WithOnClick(func() {
					b.query.Set("")
					if b.filter.Peek() == checkDependencies {
						b.filter.Set(allDependencies)
					} else {
						b.filter.Set(checkDependencies)
					}
				}))
		})
	})
	if b.doc == nil {
		ui.Divider()
		p.empty()
		return
	}
	if b.index.Peek() == nil {
		// A rebuild follows a new document or an interrupted first mount.
		// Live polling and ordinary search changes never restart the job.
		c := ui.Current()
		ctx, cancel := context.WithCancel(context.Background())
		ui.OnCleanup(cancel)
		go func() {
			g := indexDependencies(ctx, b.doc)
			if g == nil || ctx.Err() != nil {
				return
			}
			c.Post(func() {
				if ctx.Err() != nil || p.dependencies.Peek() != b || p.order.Peek().version() != b.doc.Version {
					return
				}
				if b.entry.Path != "" {
					id := slices.IndexFunc(g.Nodes, func(n profile.DependencyNode) bool { return n.Location == b.entry })
					if id >= 0 {
						b.step.Set(g.newStep(id, nil, false))
						b.jump.Set(true)
					}
				}
				b.index.Set(g)
			})
		}()
	}
	ui.DynamicOn(b.index.Get, func(g *dependencyIndex) {
		if g == nil {
			ui.Row().Style(line).Children(func() {
				kit.Spinner(15, kit.Tokens.AccentFg)
				ui.Text("正在检查配置依赖…").Style(kit.TextMuted)
			})
			return
		}
		v := &dependencyView{page: p, dependencyBrowser: b, dependencyIndex: g}
		v.show()
	})
}

type dependencyView struct {
	*page
	*dependencyBrowser
	*dependencyIndex
	wide   *ui.Memo[bool]
	rows   *ui.Memo[[]int]
	active *ui.Memo[int]
}

var dependencyPane = s.Of(s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Overflow(s.Clip))

func (v *dependencyView) show() {
	b := v.dependencyBrowser
	v.wide = ui.NewMemo(func() bool { return v.size.Get().Width >= 760 })
	v.rows = ui.NewMemoFunc(func() []int { return v.dependencyIndex.rows(b.filter.Get(), b.query.Get()) }, slices.Equal)
	v.active = ui.NewMemo(func() int {
		if step := b.step.Get(); step != nil {
			return step.id
		}
		return -1
	})
	type search struct {
		query, filter string
		wide          bool
	}
	first := true
	ui.Watch(func() search { return search{b.query.Get(), b.filter.Get(), v.wide.Get()} }, func(now, prev search) {
		if !first && (now.query != prev.query || now.filter != prev.filter) {
			b.step.Set(nil)
			b.jump.Set(false)
			b.scroll.ScrollTo(0, 0)
		}
		if now.wide && b.step.Peek() == nil && len(v.rows.Peek()) > 0 {
			b.step.Set(v.newStep(v.rows.Peek()[0], nil, now.filter == checkDependencies))
		}
		first = false
	})
	ui.Row().Style(line, s.PaddingBottom(10)).Children(func() {
		kit.Select(b.filter, dependencyFilters, kit.WithAriaLabel("依赖类型"), kit.WithSelectSize(kit.SizeSM), kit.WithSelectWidth(108))
		dependencySearch(b.query, "搜索配置依赖", "名称、类型或引用字段", &v.search)
		v.restoreSearchFocus()
		ui.Text(func() string { return fmt.Sprintf("%d 项", len(v.rows.Get())) }).Style(kit.TextCaption, s.NoShrink(true))
	})
	ui.Row().Style(line, s.PaddingBottom(12)).Children(func() {
		text := fmt.Sprintf("当前 YAML · %d 条关系 · 仅检查文件声明，实际路径以连接记录为准", len(v.Links))
		ui.Text(text).Style(kit.TextCaption, flex, clip).Tooltip(text)
	})
	ui.Divider()
	ui.Show(func() bool { return len(v.rows.Get()) > 0 }, func() {
		ui.Row().Style(dependencyPane, s.Width(s.Fill)).Children(func() {
			ui.Show(func() bool { return v.wide.Get() || b.step.Get() == nil }, v.objects)
			ui.Show(v.wide.Get, func() { ui.Box().Style(s.Width(1), s.Height(s.Fill), s.Background(kit.Tokens.Border)) })
			ui.DynamicOn(b.step.Get, func(step *dependencyStep) {
				if step == nil {
					return
				}
				ui.Column().Style(dependencyPane, s.Width(0), s.Height(s.Fill)).Children(func() {
					v.detail(step)
				})
			})
		})
	}, func() {
		if len(v.Nodes) == 0 {
			kit.EmptyState(kit.IconRoutes, "没有可展示的配置依赖", "当前文件未声明代理组、节点、DNS 或规则等对象。", nil)
			return
		}
		kit.EmptyState(kit.IconSearch, "没有匹配的依赖", "请更换关键词或类型。", func() {
			small("清除依赖筛选", func() { b.query.Set(""); b.filter.Set(allDependencies) })
		})
	})
}

func dependencySearch(q *ui.Signal[string], label, placeholder string, ref *ui.Element) ui.Element {
	return ui.Box().Style(flex).Children(func() {
		editing := func() bool { return q.Get() != "" }
		kit.TextField(q, kit.WithAriaLabel(label), kit.WithInputSize(kit.SizeSM), kit.WithInputRef(ref),
			kit.WithLeadingIcon(kit.IconSearch), kit.WithPlaceholder(placeholder), kit.WithFullWidth(),
			kit.WithStyle(s.MinWidth(0), s.When(editing, s.PaddingRight(kit.ControlHeightSM))))
		ui.Show(editing, func() {
			icon(kit.IconClose, "清空"+label, func() { q.Set(""); ref.Focus() }, kit.WithStyle(s.Position(s.Absolute), s.Top(0), s.Right(0)))
		})
	})
}

func dependencyID(id int) int { return id }

func (v *dependencyView) objects() {
	b := v.dependencyBrowser
	ui.Column().Style(s.MinHeight(0), s.MinWidth(0), s.Height(s.Fill),
		s.Width(func() float32 { return min(420, v.size.Get().Width*0.39) }),
		s.When(func() bool { return !v.wide.Get() }, s.Width(s.Fill))).Children(func() {
		list := ui.List(v.rows, dependencyID, func(id int, _ ui.ListRow) {
			n, row := v.Nodes[id], v.items[id]
			chosen := func() bool { return v.active.Get() == id }
			label := row.kind + " " + n.Name
			ui.ButtonBase().Style(action, s.Width(s.Fill), s.Height(62), s.PaddingX(18), s.Radius(0),
				s.Hover(s.Background(kit.Tokens.SidebarHoverBg)), s.When(chosen, s.Background(kit.Tokens.AccentSoft))).
				Label("查看" + label).Checked(chosen).OnClick(func() {
				b.step.Set(v.newStep(id, nil, b.filter.Peek() == checkDependencies))
			}).Children(func() {
				ui.Column().Style(flex, s.Gap(4)).Children(func() {
					ui.Text(n.Name).Style(kit.TextSection, clip, s.Width(s.Fill), s.When(chosen, s.TextColor(kit.Tokens.AccentFg))).Tooltip(label)
					meta := row.kind
					if n.Type != "" {
						meta += " · " + n.Type
					}
					meta += fmt.Sprintf("   %d 依赖 · %d 被引用", len(n.Out), len(n.In))
					ui.Text(meta).Style(kit.TextCaption, clip, s.Width(s.Fill)).Tooltip(meta)
				})
				if len(row.issues) > 0 {
					kit.Icon(kit.IconAlert, 15, kit.Tokens.Warning).Tooltip(problem(v.Links[row.issues[0]]))
				}
				kit.Icon(kit.IconChevronDown, 14, kit.Tokens.TextMuted).Style(s.Rotate(-90))
			})
		}).RowHeight(62).RowStyle(s.Of(s.Padding(0), s.Radius(0))).Style(dependencyPane, s.Width(s.Fill), s.Padding(0)).Label("依赖对象列表")
		list.Element.Key("dependency-objects").TrackScroll(b.scroll)
		ui.Watch(func() int {
			if !b.jump.Get() {
				return -1
			}
			return slices.Index(v.rows.Get(), v.active.Get())
		}, func(i, _ int) {
			if i >= 0 {
				list.ScrollTo(i, s.Center)
			}
			b.jump.Set(false)
		})
	})
}
