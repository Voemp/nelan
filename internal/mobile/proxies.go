package mobile

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/profile"
	"nelan/internal/ui/kit"
)

// Non-group sections cannot collide with user-defined names.
const (
	routeClosed      = "closed"
	routeDefinitions = "definitions"
)

type proxyPage struct {
	query *ui.Signal[string]
	last  *ui.Signal[change]
	group *ui.Signal[string]
}

func newProxyPage() proxyPage {
	return proxyPage{ui.NewSignal(""), ui.NewSignal(change{}), ui.NewSignal("")}
}

type routeRow struct {
	key, name, detail, section string
	line                       int
	header, selected, expanded bool
	action                     change
}

// The saved document orders the groups, while availability and selection
// come only from the current service. Temporary filtering never sorts YAML.
func routes(d *profile.Document, st *state, query, expanded string) []routeRow {
	if d == nil {
		return nil
	}
	q := strings.ToLower(strings.TrimSpace(query))
	match := func(text string) bool { return strings.Contains(strings.ToLower(text), q) }
	meta := make(map[string]routeRow, len(d.Proxies)+len(d.Groups))
	for _, p := range d.Proxies {
		meta[p.Name] = routeRow{name: p.Name, detail: p.Type, line: p.Line}
	}
	for _, g := range d.Groups {
		meta[g.Name] = routeRow{name: g.Name, detail: "代理组 · " + g.Type, line: g.Line}
	}
	live := make(map[string]group)
	if st.Known && st.Live.Running && !st.Live.transitioning() && st.Live.Revision == d.Version && st.Index.Pending == nil {
		for _, g := range st.Live.Groups {
			live[g.Name] = g
		}
	}
	var rows []routeRow
	if expanded == "" {
		expanded = routeDefinitions
		if len(d.Groups) > 0 {
			expanded = "group:" + d.Groups[0].Name
		}
	}
	for i, g := range d.Groups {
		cur, active := live[g.Name]
		prefix := "g" + strconv.Itoa(i)
		section := "group:" + g.Name
		header := routeRow{key: prefix, header: true, section: section, name: g.Name, line: g.Line, expanded: q != "" || expanded == section}
		manual := active && strings.EqualFold(cur.Type, "select")
		mode := "待核实"
		if st.Known && !st.Live.Running && !st.Live.transitioning() {
			mode = "未运行"
		}
		if active {
			mode = "自动"
			if manual {
				mode = "手动"
				if st.Live.SelectionID == "" {
					mode = "手动 · 只读"
				}
			}
		}
		header.detail = fmt.Sprintf("%s · %s · %d 项", mode, g.Type, len(g.Members))
		if active {
			header.detail += " · " + cmp.Or(cur.Now, "选择待核实")
		}
		full := match(g.Name)
		var members []routeRow
		if header.expanded {
			var allowed map[string]bool
			if manual && cur.Now != "" && st.Live.SelectionID != "" {
				allowed = make(map[string]bool, len(cur.All))
				for _, name := range cur.All {
					allowed[name] = true
				}
			}
			for j, m := range g.Members {
				if !full && !match(m.Name) && !match(meta[m.Name].detail) {
					continue
				}
				r := meta[m.Name]
				r.name, r.key = m.Name, prefix+"-"+strconv.Itoa(j)
				if r.line == 0 {
					r.line = m.Line
				}
				r.selected = active && cur.Now == m.Name
				if !r.selected && allowed[cur.Now] && allowed[m.Name] {
					r.action = change{base: d.Version, selectionID: st.Live.SelectionID, group: g.Name, from: cur.Now, to: m.Name}
				}
				r.detail = cmp.Or(r.detail, "内置出口")
				if r.selected {
					r.detail += " · 当前"
				}
				members = append(members, r)
			}
		}
		if !full && len(members) == 0 {
			continue
		}
		rows = append(rows, header)
		rows = append(rows, members...)
	}
	// List definitions even when they are not referenced by any group.
	if len(d.Proxies) > 0 {
		open := expanded == routeDefinitions || q != ""
		var found []routeRow
		for i, p := range d.Proxies {
			if open && (match(p.Name) || match(p.Type)) {
				r := meta[p.Name]
				r.key = "p" + strconv.Itoa(i)
				found = append(found, r)
			}
		}
		if q == "" || len(found) > 0 {
			rows = append(rows, routeRow{header: true, key: routeDefinitions, section: routeDefinitions, name: "节点定义", detail: fmt.Sprintf("按文件顺序 · %d 项", len(d.Proxies)), expanded: open})
			rows = append(rows, found...)
		}
	}
	return rows
}

func (v *phoneView) proxyList() {
	p := &v.proxies
	ui.Column().Style(fill, s.Padding(8, 12), s.Gap(10), s.Background(kit.Tokens.CardBg)).Children(func() {
		kit.TextField(p.query, kit.WithKey("proxy-query"), kit.WithAriaLabel("搜索代理"), kit.WithLeadingIcon(kit.IconSearch), kit.WithPlaceholder("搜索代理组、节点或协议"), kit.WithFullWidth(), kit.WithInputSize(kit.SizeLG))
		ui.Show(func() bool {
			return p.last.Get().current(v.st.Get())
		}, func() {
			ui.Row().Style(row).Children(func() {
				ui.Text(func() string { a := p.last.Get(); return a.group + " 已切换到 " + a.from }).Style(kit.TextBody, flex, line)
				button("撤销", "proxy-undo", kit.ButtonSoftAccent, func() { v.choose(p.last.Peek(), true) }, kit.WithDisabled(v.working))
			})
		})
		ui.DynamicOn(v.doc.Get, func(d *profile.Document) {
			if d == nil {
				ui.Text("还没有配置。可从订阅导入，或使用已有 YAML。").Style(subtle)
				button("导入 YAML", "proxy-import", kit.ButtonSecondary, v.pick, kit.WithFullWidth())
				return
			}
			rows := ui.NewMemoFunc(func() []routeRow { return routes(d, v.st.Get(), p.query.Get(), p.group.Get()) }, slices.Equal[[]routeRow])
			ui.Show(func() bool { return len(rows.Get()) == 0 }, func() { ui.Text("没有符合条件的代理").Style(subtle) })
			ui.List(rows.Get, func(r routeRow) string { return r.key }, func(r routeRow, _ ui.ListRow) {
				act := r.name
				if r.action.to != "" {
					act = "切换到 " + r.name
				}
				ui.Row().Style(row, s.Gap(2)).Children(func() {
					ui.ButtonBase().Label(act).Key("proxy-"+r.key).Disabled(v.working).OnClick(func() {
						switch {
						case r.header:
							p.query.Set("")
							if r.expanded {
								p.group.Set(routeClosed)
							} else {
								p.group.Set(r.section)
							}
						case r.action.to != "":
							v.choose(r.action, false)
						default:
							v.locate(r.line)
						}
					}).Style(flex, s.Direction(s.Horizontal), s.Height(62), s.Radius(10), s.Padding(6, 10), s.Align(s.Center), s.Gap(8),
						s.When(r.header, s.Background(kit.Tokens.SubCardBg)), s.When(r.selected, s.Background(kit.Tokens.AccentSoft)),
						s.Pressed(s.Background(kit.Tokens.ControlPressed))).Children(func() {
						if r.header {
							kit.Icon(kit.IconChevronDown, 18, kit.Tokens.TextSecondary).Style(s.When(!r.expanded, s.Rotate(-90)))
						} else if r.selected {
							kit.Icon(kit.IconCheck, 18, kit.Tokens.AccentFg)
						} else {
							kit.Icon(kit.IconServer, 18, kit.Tokens.TextMuted)
						}
						ui.Column().Style(flex, s.Gap(3)).Children(func() {
							ui.Text(r.name).Style(kit.TextSection, s.Width(s.Fill), line)
							ui.Text(r.detail).Style(kit.TextCaption, s.Width(s.Fill), line)
						})
					})
					if r.line > 0 {
						icon(kit.IconCode, "定位 "+r.name, func() { v.locate(r.line) })
					}
				})
			}).Label("按配置顺序排列的代理").Style(fill)
		})
	})
}

func (v *phoneView) choose(a change, undo bool) {
	var inverse change
	v.run("正在核实代理选择", func(ctx context.Context) error {
		var err error
		inverse, err = v.m.selectNode(ctx, a)
		return err
	}, func() {
		if undo {
			v.proxies.last.Set(change{})
			v.say("已恢复原选择", false)
		} else {
			v.proxies.last.Set(inverse)
		}
	})
}
