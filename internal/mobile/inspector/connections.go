package inspector

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/traffic"
	"nelan/internal/ui/kit"
)

type connectionState struct {
	search, state, tab *ui.Signal[string]
	detail             *ui.Signal[bool]
	filter             *ui.Signal[traffic.Filter]
	scroll             *ui.ScrollState
}

func newConnectionState() connectionState {
	return connectionState{
		search: ui.NewSignal(""), state: ui.NewSignal("全部"), tab: ui.NewSignal("路径"),
		filter: ui.NewSignal(traffic.Filter{}), detail: ui.NewSignal(false), scroll: ui.NewScrollState(),
	}
}

func (c connectionState) criteria() traffic.Filter {
	f := c.filter.Get()
	f.Search = c.search.Get()
	if state := c.state.Get(); state != "全部" {
		f.State = traffic.State(state)
	}
	return f
}

// The host supplies immutable snapshots. A counter update need not copy
// every Record twice just to update the few rows in view.
func (m *Model) filtered(f traffic.Filter) []traffic.Record {
	if f == (traffic.Filter{}) {
		return m.opts.Records()
	}
	return f.Records(m.opts.Records())
}

// Connections mounts the traffic browser or the selected record's detail.
func (m *Model) Connections() {
	page("inspector-connections", "连接", func() {
		ui.Show(m.connections.detail, m.connectionDetail, m.connectionList)
	})
}

func (m *Model) connectionList() {
	c := m.connections
	more := ui.NewSignal(false)
	ui.Show(more, func() { m.filters(func() { more.Set(false) }) }, func() {
		results := ui.NewMemoFunc(func() []traffic.Record {
			return m.filtered(c.criteria())
		}, nil)
		ui.Row().Style(row).Children(func() {
			ui.Box().Style(flex).Children(func() { search(c.search, "connections-search", "应用、目标、IP 或出口") })
			button(func() string {
				if c.filter.Get() != (traffic.Filter{}) {
					return "已筛选"
				}
				return "筛选"
			}, "connections-filter", kit.ButtonSoftAccent, func() { more.Set(true) })
		})
		tabs(c.state, "连接状态", "全部", string(traffic.Active), string(traffic.Ended), string(traffic.Failed))
		ui.Row().Style(row).Children(func() {
			ui.Text(func() string {
				list := results.Get()
				var down, up int64
				for _, r := range list {
					down += r.Down
					up += r.Up
				}
				return fmt.Sprintf("%d 条  ↓ %s  ↑ %s", len(list), amount(down), amount(up))
			}).Style(kit.TextCaption, line, flex)
			button("应用连不上", "connections-missing", kit.ButtonGhost, func() {
				m.manual.Set(true)
				m.navigate("diagnostics")
			}, kit.WithDisabled(m.opts.Navigate == nil))
		})
		ui.Show(func() bool { return len(results.Get()) == 0 }, func() {
			ui.Show(func() bool { return len(m.opts.Records()) == 0 }, func() {
				empty(kit.IconActivity, "暂无连接记录", "这里只显示应用已有的内核记录。没有记录时也能排查应用。")
			}, func() {
				empty(kit.IconSearch, "没有匹配的连接", "请调整搜索词或筛选条件。")
			})
		}, func() {
			trafficList(results, m.selected, c.scroll, m.selectRecord)
		})
	})
}

// Only the ordered ID list changes list membership. Updating byte counters
// does not recreate rows or move the user's scroll position.
func trafficList(results *ui.Memo[[]traffic.Record], selected *ui.Signal[string], position *ui.ScrollState, choose func(string)) {
	index := ui.NewMemoFunc(func() map[string]*traffic.Record {
		rows := results.Get()
		byID := make(map[string]*traffic.Record, len(rows))
		for i := range rows {
			byID[rows[i].ID] = &rows[i]
		}
		return byID
	}, nil)
	ids := ui.NewMemoFunc(func() []string {
		ids := make([]string, 0, len(results.Get()))
		for _, r := range results.Get() {
			if r.ID != "" {
				ids = append(ids, r.ID)
			}
		}
		return ids
	}, slices.Equal[[]string])
	const height = 78
	list := ui.List(ids, func(id string) string { return id }, func(id string, _ ui.ListRow) {
		get := func() traffic.Record {
			if r := index.Get()[id]; r != nil {
				return *r
			}
			return traffic.Record{}
		}
		title := func() string { return cmp.Or(get().Target(), "目标未记录") }
		touchRow("connection-"+id, func() string { return "查看连接 " + join(title(), get().App, string(get().State)) }, height, func() bool { return selected.Get() == id }, func() { choose(id) }, func() {
			kit.Icon(kit.IconDevices, 20, kit.Tokens.AccentFg)
			ui.Column().Style(flex, s.Gap(3)).Children(func() {
				ui.Text(title).Style(kit.TextSection, line, s.Width(s.Fill))
				ui.Text(func() string {
					r := get()
					return join(cmp.Or(r.App, "应用未记录"), strings.ToUpper(r.Network), r.Entry)
				}).Style(kit.TextCaption, line, s.Width(s.Fill))
				ui.Text(func() string {
					r := get()
					if r.Node() != "" {
						return "出口  " + r.Node()
					}
					if r.DialPolicy != "" {
						return "尝试  " + r.DialPolicy
					}
					return "出口未记录"
				}).Style(kit.TextCaption, line, s.Width(s.Fill), s.TextColor(kit.Tokens.TextSecondary))
			})
			ui.Column().Style(s.Align(s.End), s.Gap(4), s.NoShrink(true)).Children(func() {
				ui.Text(func() string { return string(get().State) }).Style(kit.TextMuted,
					s.When(func() bool { return get().State == traffic.Active }, s.TextColor(kit.Tokens.Success)),
					s.When(func() bool { return get().State == traffic.Failed }, s.TextColor(kit.Tokens.Danger)))
				ui.Text(func() string {
					if at := get().Time(); !at.IsZero() {
						return at.Local().Format("15:04:05")
					}
					return "—"
				}).Style(kit.TextCaption, s.FontFeatures("tnum"))
			})
			chevron()
		})
	}).RowHeight(height).RowStyle(s.Of(s.Padding(0), s.Radius(0))).Style(fill, s.Padding(0)).
		Select(ui.NewSignal("")).OnActivate(choose).RowLabel(func(id string) string {
		if r := index.Peek()[id]; r != nil {
			return r.Target()
		}
		return ""
	}).Label("连接列表")
	list.Element.Key("connections-list").TrackScroll(position)
}

func (m *Model) filters(back func()) {
	c := m.connections
	f := c.filter.Peek()
	device, entry := ui.NewSignal(f.Device), ui.NewSignal(f.Entry)
	network := ui.NewSignal(cmp.Or(f.Network, "不限"))
	order := ui.NewSignal(f.Order)
	ascending := ui.NewSignal(f.Ascending)
	picking := ui.NewSignal("")
	ui.DynamicOn(picking.Get, func(kind string) {
		if kind != "" {
			dest := device
			if kind == "入口" {
				dest = entry
			}
			picker(kind, func() []string {
				names := []string{""}
				seen := map[string]bool{"": true}
				for _, r := range m.opts.Records() {
					v := r.Device
					if kind == "入口" {
						v = r.Entry
					}
					if !seen[v] {
						seen[v] = true
						names = append(names, v)
					}
				}
				return names
			}, dest.Peek(), "不限"+kind, func(name string) { dest.Set(name); picking.Set("") }, func() { picking.Set("") })
			return
		}
		ui.Row().Style(row).Children(func() {
			button("取消", "filter-cancel", kit.ButtonGhost, back)
			ui.Text("筛选与排序").Style(kit.TextTitle, flex, s.TextAlign(s.Center))
			button("完成", "filter-apply", kit.ButtonPrimary, func() {
				v := traffic.Filter{Device: device.Peek(), Entry: entry.Peek(), Order: order.Peek(), Ascending: ascending.Peek()}
				if network.Peek() != "不限" {
					v.Network = network.Peek()
				}
				c.filter.Set(v)
				c.scroll.ScrollTo(0, 0)
				back()
			})
		})
		scroll("filter-fields", func() {
			ui.Text("传输协议").Style(kit.TextSection)
			tabs(network, "筛选传输协议", "不限", "TCP", "UDP")
			for _, item := range []struct {
				name  string
				value *ui.Signal[string]
			}{{"设备", device}, {"入口", entry}} {
				touchRow("filter-"+item.name, "选择"+item.name, 46, func() bool { return item.value.Get() != "" }, func() { picking.Set(item.name) }, func() {
					ui.Text(item.name).Style(kit.TextSection)
					ui.Text(func() string { return cmp.Or(item.value.Get(), "不限") }).Style(kit.TextMuted, flex, line, s.TextAlign(s.End))
					chevron()
				})
			}
			ui.Row().Style(row).Children(func() {
				kit.Select(order, []string{"", "app", "host", "node", "down", "up"}, kit.WithSelectSize(kit.SizeLG),
					kit.WithSelectWidth(140), kit.WithAriaLabel("排序依据"), kit.WithSelectFormat(func(v string) (string, string) {
						return map[string]string{"": "记录顺序", "app": "应用", "host": "目标", "node": "出口", "down": "下载量", "up": "上传量"}[v], ""
					}))
				button(func() string {
					if ascending.Get() {
						return "升序 ↑"
					}
					return "降序 ↓"
				}, "filter-direction", kit.ButtonSecondary, func() { ascending.Set(!ascending.Peek()) })
			})
			button("重置所有筛选", "filter-reset", kit.ButtonGhost, func() {
				c.search.Set("")
				c.state.Set("全部")
				c.filter.Set(traffic.Filter{})
				c.scroll.ScrollTo(0, 0)
				back()
			}, kit.WithFullWidth())
		})
	})
}
