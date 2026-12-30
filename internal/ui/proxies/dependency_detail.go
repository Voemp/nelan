package proxies

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/profile"
	"nelan/internal/ui/kit"
)

func (g *dependencyIndex) newStep(id int, prev *dependencyStep, problems bool) *dependencyStep {
	n := g.Nodes[id]
	tab := "依赖"
	if problems && len(g.items[id].issues) > 0 {
		tab = checkDependencies
	} else if len(n.Out) == 0 && len(n.In) > 0 {
		tab = "被引用"
	}
	return &dependencyStep{id: id, prev: prev, tab: ui.NewSignal(tab), query: ui.NewSignal(""), scroll: ui.NewScrollState()}
}

func (v *dependencyView) goTo(step *dependencyStep) {
	b := v.dependencyBrowser
	b.step.Set(step)
	// On narrow windows the object list is unmounted. Its retained scroll
	// position should survive traversing any number of reference links.
	b.jump.Set(step != nil && v.wide.Peek())
}

func (v *dependencyView) detail(step *dependencyStep) {
	n, item := v.Nodes[step.id], v.items[step.id]
	ui.Row().Style(line, s.PaddingTop(14), s.Gap(6)).Children(func() {
		if step.prev != nil {
			small("上一级", func() { v.goTo(step.prev) }).Tooltip("返回 " + v.Nodes[step.prev.id].Name)
		}
		ui.Show(func() bool { return !v.wide.Get() }, func() {
			small("返回列表", func() { v.goTo(nil) })
		})
		ui.Text(n.Name).Style(kit.TextTitle, flex, clip).Tooltip(n.Name)
		if v.Locate != nil && n.Path != "" {
			kit.Button("定位定义", kit.WithSize(kit.SizeSM), kit.WithIcon(kit.IconCode), kit.WithOnClick(func() { v.locate(n.Location) })).
				Tooltip("定位" + item.kind + "定义 · " + dependencyLine(n.Location))
		}
	})
	ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(5), s.Padding(6, 20, 12)).Children(func() {
		meta := item.kind
		if n.Type != "" {
			meta += " · " + n.Type
		}
		if n.Line > 0 {
			meta += " · " + dependencyLine(n.Location)
		}
		ui.Text(meta).Style(kit.TextCaption, clip, s.Width(s.Fill)).Tooltip(meta)
		description := v.description(step.id)
		ui.Text(description).Style(kit.TextBody, s.Width(s.Fill), s.MaxLines(2), s.BreakAll(true)).Tooltip(description)
	})
	tabs := []kit.TabItem{
		{ID: "依赖", Label: "依赖", Badge: strconv.Itoa(len(n.Out))},
		{ID: "被引用", Label: "被引用", Badge: strconv.Itoa(len(n.In))},
	}
	if len(item.issues) > 0 {
		tabs = append(tabs, kit.TabItem{ID: checkDependencies, Label: checkDependencies, Badge: strconv.Itoa(len(item.issues))})
	}
	ui.Row().Style(line, s.PaddingBottom(10), s.Wrap(true)).Children(func() {
		kit.Tabs(step.tab, func() []kit.TabItem { return tabs }, kit.WithTabSize(kit.SizeSM))
		if max(len(n.In), len(n.Out)) > 5 {
			var search ui.Element
			dependencySearch(step.query, "搜索引用", "搜索引用", &search).Style(s.MinWidth(130))
		}
	})
	ui.Divider()
	edges := ui.NewMemoFunc(func() []int {
		tab := step.tab.Get()
		ids := n.Out
		switch tab {
		case "被引用":
			ids = n.In
		case checkDependencies:
			ids = item.issues
		}
		q := strings.ToLower(strings.TrimSpace(step.query.Get()))
		if q == "" {
			return ids
		}
		var result []int
		for _, id := range ids {
			if v.matchEdge(id, tab == "被引用", q) {
				result = append(result, id)
			}
		}
		return result
	}, slices.Equal)
	first := true
	ui.Watch(func() [2]string { return [2]string{step.tab.Get(), step.query.Get()} }, func(_, _ [2]string) {
		if !first {
			step.scroll.ScrollTo(0, 0)
		}
		first = false
	})
	ui.Show(func() bool { return len(edges.Get()) > 0 }, func() {
		// The same link can occur on both sides of a self reference. Include
		// direction in the view identity, never a name as a row key.
		ui.DynamicOn(func() bool { return step.tab.Get() == "被引用" }, func(reverse bool) {
			list := ui.List(edges, dependencyID, func(id int, _ ui.ListRow) {
				v.reference(step, v.Links[id], reverse)
			}).RowStyle(s.Of(s.Padding(0), s.Radius(0))).Style(dependencyPane, s.Width(s.Fill), s.Padding(0)).Label("配置引用列表")
			list.Element.Key("dependency-links").TrackScroll(step.scroll)
		})
	}, func() {
		ui.Row().Style(line, s.PaddingY(18)).Children(func() {
			ui.Text(func() string {
				if strings.TrimSpace(step.query.Get()) != "" {
					return "没有匹配的引用"
				}
				if step.tab.Get() == "被引用" {
					return "没有其他已识别的声明引用此项"
				}
				return "没有更多已识别的依赖"
			}).Style(kit.TextMuted)
		})
	})
}

func (v *dependencyView) reference(step *dependencyStep, r profile.DependencyLink, reverse bool) {
	to := r.To
	relation := v.relation(r)
	if reverse {
		to = r.From
	}
	name := "由内核确定"
	if to >= 0 {
		name = v.Nodes[to].Name
	} else if r.Problem != "" {
		name = "未解析"
	}
	title := relation + "  →  " + name
	if reverse {
		title = name + "  →  " + relation
	}
	hint := dependencyLine(r.Location) + " · " + r.Field
	if to >= 0 {
		hint += " · " + v.items[to].kind
	}
	issue := problem(r)
	ui.Column().Style(s.Width(s.Fill)).Children(func() {
		ui.Row().Style(line, s.PaddingX(12), s.PaddingY(4), s.Gap(4)).Children(func() {
			body := func() {
				ui.Column().Style(flex, s.Gap(4)).Children(func() {
					ui.Text(title).Style(kit.TextSection, clip, s.Width(s.Fill)).Tooltip(title)
					ui.Text(hint).Style(kit.TextCaption, clip, s.Width(s.Fill)).Tooltip(hint)
					if issue != "" {
						ui.Text(issue).Style(kit.TextCaption, s.Width(s.Fill), s.TextColor(kit.Tokens.Warning)).Tooltip(issue)
					}
				})
			}
			if to >= 0 && to != step.id {
				ui.ButtonBase().Label("追踪"+relation+" · "+name).Style(action, flex, s.Padding(8), s.Hover(s.Background(kit.Tokens.SidebarHoverBg))).
					OnClick(func() { v.goTo(v.newStep(to, step, false)) }).Children(func() {
					body()
					kit.Icon(kit.IconChevronDown, 14, kit.Tokens.AccentFg).Style(s.Rotate(-90))
				})
			} else {
				ui.Row().Style(flex, s.Padding(8)).Children(body)
			}
			if v.Locate != nil && r.Path != "" {
				icon(kit.IconCode, "定位"+relation+" · "+name, func() { v.locate(r.Location) }).
					Tooltip(fmt.Sprintf("定位引用 · 第 %d 行，第 %d 列", r.Line, r.Column))
			}
		})
		ui.Divider()
	})
}
