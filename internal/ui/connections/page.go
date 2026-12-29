// Package connections renders a live list without rebuilding visible rows on
// each traffic sample. The workspace owns Model across page transitions.
package connections

import (
	"cmp"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"nelan/internal/traffic"
	"nelan/internal/ui/kit"
)

type Options struct {
	Records                        func() []traffic.Record
	Selected                       *ui.Signal[string]
	Topology, Diagnose, Disconnect func(traffic.Record)
	Locate                         func(traffic.Record, string)
	AppProblem, Clear              func()
	Export                         func([]traffic.Record)
}

type Model struct {
	Options
	search, state, network, device, entry, tab, order *ui.Signal[string]
	ascending, more                                   *ui.Signal[bool]
	reference                                         *ui.Signal[traffic.Filter]
	related                                           *ui.Signal[*relation]
	scroll                                            *ui.ScrollState
	searchEl                                          ui.Element
}

type relation struct {
	title string
	match func(traffic.Record) bool
}

func New(o Options) *Model {
	return &Model{Options: o, search: ui.NewSignal(""), state: ui.NewSignal("全部"), network: ui.NewSignal(""), entry: ui.NewSignal(""), device: ui.NewSignal(""), tab: ui.NewSignal("分流"), order: ui.NewSignal("time"), ascending: ui.NewSignal(false), more: ui.NewSignal(false), reference: ui.NewSignal(traffic.Filter{}), related: ui.NewSignal[*relation](nil), scroll: ui.NewScrollState()}
}

func (m *Model) Focus() {
	if m.searchEl.Valid() {
		m.searchEl.Focus()
	}
}
func (m *Model) Show(f traffic.Filter, id string) {
	m.related.Set(nil)
	m.search.Set(f.Search)
	m.state.Set(cmp.Or(string(f.State), "全部"))
	m.network.Set(f.Network)
	m.entry.Set(f.Entry)
	m.device.Set(f.Device)
	m.reference.Set(traffic.Filter{Rule: f.Rule, Route: f.Route, Version: f.Version})
	m.more.Set(f.Network != "" || f.Entry != "" || f.Device != "")
	m.Selected.Set(id)
	m.scroll.ScrollTo(0, 0)
}

// Related pins the predicate to the configuration version the user selected.
func (m *Model) Related(title, version string, match func(traffic.Record) bool) {
	m.Show(traffic.Filter{Version: version}, "")
	m.related.Set(&relation{title, match})
}
func (m *Model) filter() traffic.Filter {
	f := m.reference.Get()
	f.State = traffic.State(m.state.Get())
	if f.State == "全部" {
		f.State = ""
	}
	f.Search = m.search.Get()
	f.Network = m.network.Get()
	f.Device = m.device.Get()
	f.Entry = m.entry.Get()
	f.Order = m.order.Get()
	f.Ascending = m.ascending.Get()
	return f
}

func Bytes(n int64) string {
	v := float64(n)
	for _, u := range []string{"B", "KB", "MB", "GB", "TB"} {
		if v < 1024 || u == "TB" {
			if u == "B" {
				return fmt.Sprintf("%d B", n)
			}
			return fmt.Sprintf("%.2f %s", v, u)
		}
		v /= 1024
	}
	return ""
}
func tabs(selected *ui.Signal[string], labels ...string) {
	items := make([]kit.TabItem, len(labels))
	for i, label := range labels {
		items[i] = kit.TabItem{ID: label, Label: label}
	}
	kit.Tabs(selected, func() []kit.TabItem { return items }, kit.WithTabSize(kit.SizeSM))
}

var (
	line   = s.Of(s.Width(s.Fill), s.NoShrink(true), s.Align(s.Center), s.Gap(10), s.PaddingX(20))
	single = s.Of(s.MinWidth(0), s.SingleLine(true), s.NoWrap(true), s.Overflow(s.Clip))
)

func button(label, key string, run func()) ui.Element {
	return kit.Button(label, kit.WithKey(key), kit.WithVariant(kit.ButtonGhost), kit.WithSize(kit.SizeSM), kit.WithOnClick(run))
}
func (m *Model) Page() {
	filtered := ui.NewMemoFunc(func() []traffic.Record {
		all := m.filter().Records(m.Records())
		if r := m.related.Get(); r != nil {
			all = slices.DeleteFunc(all, func(row traffic.Record) bool { return !r.match(row) })
		}
		return all
	}, nil)
	index := ui.NewMemoFunc(func() map[string]traffic.Record {
		list := filtered.Get()
		byID := make(map[string]traffic.Record, len(list))
		for _, v := range list {
			byID[v.ID] = v
		}
		return byID
	}, nil)
	ids := ui.NewMemoFunc(func() []string {
		list := filtered.Get()
		ids := make([]string, len(list))
		for i, r := range list {
			ids[i] = r.ID
		}
		return ids
	}, slices.Equal)
	current := func() traffic.Record { return index.Get()[m.Selected.Get()] }
	size := ui.Current().Size()
	wide := func() bool { return size.Get().Width >= 1100 }
	ui.Row().Style(line, s.PaddingY(14)).Children(func() {
		ui.Text("连接").Style(kit.TextHeading)
		ui.Text(func() string {
			var active, failed int
			all := m.Records()
			for _, r := range all {
				if r.State == traffic.Active {
					active++
				}
				if r.State == traffic.Failed {
					failed++
				}
			}
			return fmt.Sprintf("%d 活跃   %d 已结束   %d 次拨号失败", active, len(all)-active-failed, failed)
		}).Style(kit.TextCaption, single, s.Grow(1))
		kit.Button("应用连不上", kit.WithIcon(kit.IconAlert), kit.WithKey("connections-app"), kit.WithSize(kit.SizeSM), kit.WithOnClick(m.AppProblem))
		kit.IconButton(kit.IconDownload, "导出筛选结果", kit.WithKey("connections-export"), kit.WithSize(kit.SizeSM), kit.WithDisabled(func() bool { return len(ids.Get()) == 0 }), kit.WithOnClick(func() { m.Export(filtered.Peek()) }))
	})
	ui.Divider()
	ui.Row().Style(line, s.PaddingY(10), s.Wrap(true)).Children(func() {
		ui.Box().Style(s.Grow(1), s.MinWidth(140)).Children(func() {
			kit.TextField(m.search, kit.WithKey("connections-search"), kit.WithLeadingIcon(kit.IconSearch), kit.WithPlaceholder("应用、目标、出口或 IP"), kit.WithAriaLabel("搜索连接"), kit.WithInputRef(&m.searchEl), kit.WithInputSize(kit.SizeSM), kit.WithFullWidth())
		})
		tabs(m.state, "全部", string(traffic.Active), string(traffic.Failed), string(traffic.Ended))
		button("筛选", "connections-filter", func() { m.more.Set(!m.more.Peek()) })
	})
	ui.Show(func() bool {
		return m.more.Get() || m.related.Get() != nil || m.reference.Get() != (traffic.Filter{}) || m.network.Get() != "" || m.entry.Get() != "" || m.device.Get() != ""
	}, func() {
		ui.Row().Style(line, s.PaddingBottom(8), s.Wrap(true)).Children(func() {
			m.selector("协议", m.network, func(r traffic.Record) string { return r.Network })
			m.selector("设备", m.device, func(r traffic.Record) string { return r.Device })
			m.selector("入口", m.entry, func(r traffic.Record) string { return r.Entry })
			ui.Text(func() string {
				if r := m.related.Get(); r != nil {
					return r.title
				}
				f := m.reference.Get()
				return cmp.Or(f.Route, f.Rule, f.Version)
			}).Style(kit.TextCaption, single, s.Grow(1))
			button("重置", "connections-reset", func() { m.Show(traffic.Filter{}, "") })
		})
	})
	ui.Row().Style(line, s.Height(34), s.Background(kit.Tokens.SubCardBg)).Children(func() {
		m.head("目标", "host", 0)
		m.head("进程", "app", 94)
		ui.Show(wide, func() { m.head("入口", "", 76); m.head("策略组", "", 92) })
		m.head("出口", "node", 92)
		m.head("下载量", "down", 82)
		m.head("时间", "time", 72)
		m.head("状态", "", 52)
	})
	ui.Box().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Show(func() bool { return len(ids.Get()) == 0 }, func() {
			kit.EmptyState(kit.IconSearch, "没有匹配的连接", "可以调整筛选，或从未出现记录的应用开始排查。", nil)
		})
		ui.Show(func() bool { return len(ids.Get()) != 0 }, func() {
			list := ui.List(ids, func(id string) string { return id }, func(id string, row ui.ListRow) {
				get := func() traffic.Record { return index.Get()[id] }
				ui.Row().Style(line, s.Height(48), s.When(row.Selected, s.Background(kit.Tokens.AccentSoft)), s.Hover(s.Background(kit.Tokens.SidebarHoverBg))).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Text(func() string { r := get(); return cmp.Or(r.Host, r.IP, "目标未知") }).Style(kit.TextBody, single, s.Width(s.Fill))
						ui.Text(func() string {
							r := get()
							return strings.TrimSpace(strings.ToUpper(r.Network) + "  " + r.Port + "  " + r.Device)
						}).Style(kit.TextCaption, single, s.Width(s.Fill))
					})
					cell(94, func() string { return get().App })
					ui.Show(wide, func() {
						cell(76, func() string { return get().Entry })
						cell(92, func() string { return get().Group() })
					})
					cell(92, func() string { return get().Node() })
					cell(82, func() string { return Bytes(get().Down) })
					cell(72, func() string { return clock(get().Time()) })
					ui.Text(func() string { return string(get().State) }).Style(kit.TextCaption, s.Width(52), s.When(func() bool { return get().State == traffic.Active }, s.TextColor(kit.Tokens.Success)), s.When(func() bool { return get().State == traffic.Failed }, s.TextColor(kit.Tokens.Danger)))
				})
			}).RowHeight(48).RowStyle(s.Of(s.Padding(0), s.Radius(0))).Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(0)).Select(m.Selected).RowLabel(func(id string) string { return index.Peek()[id].Target() }).OnActivate(func(id string) {
				if r, ok := index.Peek()[id]; ok {
					m.Topology(r)
				}
			}).Label("连接列表")
			list.Element.Key("connections-list").TrackScroll(m.scroll)
		})
	})
	ui.Divider()
	ui.Row().Style(line, s.Height(38)).Children(func() {
		ui.Text(func() string {
			var up, down int64
			results := filtered.Get()
			for _, r := range results {
				up += r.Up
				down += r.Down
			}
			return fmt.Sprintf("%d / %d 条     ↓ %s     ↑ %s", len(results), len(m.Records()), Bytes(down), Bytes(up))
		}).Style(kit.TextCaption, single, s.Grow(1))
		ui.Show(wide, func() { ui.Text("↑ ↓ 选择    Enter 查看拓扑").Style(kit.TextCaption) })
		button("清除历史", "connections-clear", m.Clear)
	})
	ui.Show(func() bool { return current().ID != "" }, func() { m.detail(current) })
}

func (m *Model) selector(name string, v *ui.Signal[string], field func(traffic.Record) string) {
	kit.SelectDynamic(v, func() []string {
		out := []string{""}
		for _, r := range m.Records() {
			if x := field(r); !slices.Contains(out, x) {
				out = append(out, x)
			}
		}
		return out
	}, kit.WithSelectFormat(func(x string) (string, string) { return cmp.Or(x, "全部"+name), "" }), kit.WithAriaLabel("筛选"+name), kit.WithSelectWidth(104), kit.WithSelectSize(kit.SizeSM))
}
func (m *Model) head(name, order string, width float32) {
	attr := s.Width(width)
	if width == 0 {
		attr = s.Of(s.Grow(1), s.MinWidth(0))
	}
	if order == "" {
		ui.Text(name).Style(kit.TextCaption, attr)
		return
	}
	ui.ButtonBase().Label("按"+name+"排序").Style(attr, s.Align(s.Start), s.Cursor(s.CursorPointer)).OnClick(func() {
		if m.order.Peek() == order {
			m.ascending.Set(!m.ascending.Peek())
		} else {
			m.order.Set(order)
			m.ascending.Set(order != "time" && order != "down")
		}
	}).Children(func() {
		ui.Text(func() string {
			if m.order.Get() != order {
				return name
			}
			if m.ascending.Get() {
				return name + " ↑"
			}
			return name + " ↓"
		}).Style(kit.TextCaption, s.When(func() bool { return m.order.Get() == order }, s.TextColor(kit.Tokens.AccentFg)))
	})
}
func cell(width float32, text func() string) {
	ui.Text(func() string { return cmp.Or(text(), "—") }).Style(kit.TextBody, s.FontSize(12.5), s.Width(width), single).Tooltip(text)
}
func clock(t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	return t.Local().Format("15:04:05")
}
func endpoint(host, port string) string {
	if host == "" || port == "" {
		return host
	}
	return net.JoinHostPort(host, port)
}
func (m *Model) detail(get func() traffic.Record) {
	run := func(fn func(traffic.Record)) func() {
		return func() {
			r := ui.Untrack(get)
			if r.ID != "" {
				fn(r)
			}
		}
	}
	ui.Column().Key("connection-details").Style(s.Width(s.Fill), s.Background(kit.Tokens.SubCardBg), s.PaddingY(8), s.Gap(6), s.NoShrink(true)).Children(func() {
		ui.Row().Style(line, s.Wrap(true)).Children(func() {
			ui.Text(func() string { return cmp.Or(get().Target(), "目标未知") }).Style(kit.TextSection, single, s.Grow(1))
			tabs(m.tab, "分流", "元数据", "时序")
			kit.Button("查看拓扑", kit.WithVariant(kit.ButtonSoftAccent), kit.WithSize(kit.SizeSM), kit.WithKey("connection-topology"), kit.WithOnClick(run(m.Topology)))
			button("诊断", "connection-diagnose", run(m.Diagnose))
		})
		item := func(name, field string, text func(traffic.Record) string) {
			ui.Column().Style(s.Width(0), s.Grow(1), s.Gap(3), s.MinWidth(0)).Children(func() {
				ui.Text(name).Style(kit.TextCaption, single)
				value := func() string { return cmp.Or(text(get()), "未记录") }
				if field == "" {
					ui.Text(value).Style(kit.TextBody, single, s.Width(s.Fill)).Tooltip(value)
					return
				}
				ui.ButtonBase().Label("定位"+name).Style(s.Width(s.Fill), s.Align(s.Start), s.Cursor(s.CursorPointer)).Tooltip(value).OnClick(run(func(r traffic.Record) { m.Locate(r, field) })).Children(func() {
					ui.Text(value).Style(kit.TextBody, s.TextColor(kit.Tokens.AccentFg), s.Width(s.Fill), single)
				})
			})
		}
		ui.DynamicOn(m.tab.Get, func(tab string) {
			ui.Row().Style(line, s.PaddingY(4)).Children(func() {
				switch tab {
				case "元数据":
					item("来源", "", func(r traffic.Record) string { return endpoint(r.SourceIP, r.SourcePort) })
					item("目标 IP", "", func(r traffic.Record) string { return endpoint(r.IP, r.Port) })
					item("设备 / 入口", "", func(r traffic.Record) string { return strings.TrimSpace(r.Device + "  " + r.Entry) })
					item("接收 / 发送", "", func(r traffic.Record) string { return Bytes(r.Down) + " / " + Bytes(r.Up) })
				case "时序":
					item("内核时间", "", func(r traffic.Record) string { return clock(r.Started) })
					item("首次观察", "", func(r traffic.Record) string { return clock(r.Seen) })
					item("首次观察到下行", "", func(r traffic.Record) string { return clock(r.FirstReturn) })
					item("结束或移出列表", "", func(r traffic.Record) string { return clock(r.Ended) })
				default:
					item("命中规则", "rule", func(r traffic.Record) string { return r.Match() })
					item("策略组", "group", func(r traffic.Record) string { return r.Group() })
					item("实际出口", "node", func(r traffic.Record) string { return r.Node() })
					item("配置版本", "", func(r traffic.Record) string { return short(r.Version) })
				}
			})
		})
		ui.Row().Style(line, s.Height(32)).Children(func() {
			note := func() string {
				r := get()
				if r.Reason != "" {
					return "拨号事件  ·  " + cmp.Or(r.DialPolicy, "策略未知") + "  ·  " + r.Reason + "，同一请求可能重试多次"
				}
				return "内核记录  " + r.CoreID + "   ·   " + cmp.Or(r.Device, "设备未知") + "   ·   " + r.Match()
			}
			ui.Text(note).Style(kit.TextCaption, single, s.Grow(1)).Tooltip(note)
			ui.Show(func() bool { return get().State == traffic.Active }, func() { button("断开连接", "connection-disconnect", run(m.Disconnect)) })
		})
	})
}
func short(v string) string {
	if len(v) > 12 {
		return v[:12]
	}
	return v
}
