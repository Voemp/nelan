package proxies

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/mihomo"
	"nelan/internal/profile"
	"nelan/internal/traffic"
	"nelan/internal/ui/kit"
)

// Options supplies immutable snapshots through reactive getters. All callbacks
// run on the UI thread except Delay, which must accept cancellation. Select
// requests a runtime change. Only a subsequent Live snapshot can confirm it.
type Options struct {
	Document func() *profile.Document
	Live     func() map[string]mihomo.Proxy
	Records  func() []traffic.Record
	Busy     func() bool
	Running  func() bool
	Select   func(Choice)
	// Returns the workspace's last undoable revision for the exact transition,
	// or zero after a later choice, network switch or configuration change.
	UndoRevision func(group, from, to string) uint64
	Delay        func(ctx context.Context, name, target string, group bool) (map[string]time.Duration, error)
	Locate       func(profile.Location)
	Connections  func(name string)
	Import       func()
	Preview      func(source string, raw []byte)
}

// Model is owned by the workspace. Reuse it across Page mounts to retain the
// query, folds, sort, inspected item and scroll position.
type Model struct {
	Options
	lineName, route, relay *ui.Signal[string]
	region, carrier        *ui.Signal[string]
	facts                  *ui.Signal[localFacts]
	reports                *ui.Signal[map[string]*autoReport]
	filtering              *ui.Signal[bool]
	order, data            *ui.Memo[*catalog]
	query, view            *ui.Signal[string]
	byDelay, jump          *ui.Signal[bool]
	folded                 *ui.Set[string]
	inspected              *ui.Signal[*item]
	dependencies           *ui.Signal[*dependencyBrowser]
	samples                *ui.Signal[map[string]sample]
	latest                 *ui.Signal[map[string]switchRecord]
	pending                *ui.Signal[*switchRequest]
	cancelPending          func()
	scroll                 *ui.ScrollState
	search                 ui.Element
	focusPending           bool
}

func New(o Options) *Model {
	if o.Document == nil {
		o.Document = func() *profile.Document { return nil }
	}
	if o.Live == nil {
		o.Live = func() map[string]mihomo.Proxy { return nil }
	}
	if o.Records == nil {
		o.Records = func() []traffic.Record { return nil }
	}
	if o.Running == nil {
		o.Running = func() bool { return len(o.Live()) > 0 }
	}
	if o.Busy == nil {
		o.Busy = func() bool { return false }
	}
	m := &Model{
		lineName: ui.NewSignal(""), route: ui.NewSignal(""), relay: ui.NewSignal(""), filtering: ui.NewSignal(false),
		region: ui.NewSignal(""), carrier: ui.NewSignal(""), facts: ui.NewSignalFunc(localFacts{}, maps.Equal),
		Options: o, query: ui.NewSignal(""), view: ui.NewSignal("分组"),
		byDelay: ui.NewSignal(false), jump: ui.NewSignal(false),
		folded: ui.NewSet[string](), inspected: ui.NewSignal[*item](nil), scroll: ui.NewScrollState(),
		dependencies: ui.NewSignal[*dependencyBrowser](nil),
		samples:      ui.NewSignalFunc(map[string]sample{}, nil), latest: ui.NewSignalFunc(map[string]switchRecord{}, maps.Equal),
		pending: ui.NewSignal[*switchRequest](nil),
		reports: ui.NewSignalFunc(map[string]*autoReport{}, maps.Equal),
	}
	// A document can arrive before its first controller snapshot. Stamp
	// each live sample once, so a config-only change cannot reassign it.
	type snapshot struct {
		version string
		proxies map[string]mihomo.Proxy
	}
	live := ui.NewMemo(func() *snapshot {
		if !o.Running() {
			return nil
		}
		proxies := o.Live()
		if d := ui.Untrack(o.Document); d != nil {
			return &snapshot{d.Version, proxies}
		}
		return nil
	})
	current := ui.NewMemoFunc(func() map[string]mihomo.Proxy {
		d := o.Document()
		if snap := live.Get(); snap != nil && d != nil && snap.version == d.Version {
			return snap.proxies
		}
		return nil
	}, nil)
	// Projection and row identity depend only on the file and the roster.
	// A new delay or Now value should update only the visible bindings.
	roster := ui.NewMemoFunc(func() map[string]mihomo.Proxy {
		d := o.Document()
		if d == nil {
			return nil
		}
		all := current.Get()
		out := make(map[string]mihomo.Proxy, len(d.Groups))
		for _, g := range d.Groups {
			out[g.Name] = mihomo.Proxy{All: all[g.Name].All}
		}
		return out
	}, func(a, b map[string]mihomo.Proxy) bool {
		return maps.EqualFunc(a, b, func(x, y mihomo.Proxy) bool { return slices.Equal(x.All, y.All) })
	})
	m.order = ui.NewMemo(func() *catalog { return indexDocument(o.Document(), roster.Get()) })
	m.data = ui.NewMemo(func() *catalog {
		c := *m.order.Get()
		c.live = current.Get()
		return &c
	})
	ui.Watch(m.data.Get, m.observe)
	ui.OnCleanup(m.stopPendingTimer)
	return m
}

// Retain one observation per group in this revision. A click, a missing
// snapshot or the start of a new core is not evidence of a switch.
func (m *Model) observe(c, prev *catalog) {
	if prev == nil {
		return
	}
	if c.version() != prev.version() && m.dependencies.Peek() != nil {
		// Node and edge IDs belong to exactly one document.
		m.dependencies.Set(newDependencyBrowser(c.document, profile.Location{}))
	}
	if c.version() != prev.version() && len(m.facts.Peek()) > 0 {
		m.facts.Set(localFacts{})
	}
	if c.document == nil || c.version() != prev.version() || len(c.live) == 0 {
		m.clearPending()
		if len(m.samples.Peek()) != 0 {
			m.samples.Set(map[string]sample{})
		}
		if len(m.latest.Peek()) != 0 {
			m.latest.Set(map[string]switchRecord{})
		}
		if len(m.reports.Peek()) != 0 {
			m.reports.Set(map[string]*autoReport{})
		}
		return
	}
	request := m.pending.Peek()
	if request != nil && !request.matches(c, request.from) {
		m.clearPending()
	}
	var next map[string]switchRecord
	for _, g := range c.document.Groups {
		before, now := prev.live[g.Name], c.live[g.Name]
		if rec := m.latest.Peek()[g.Name]; rec.request != nil && !rec.request.matches(c, rec.request.to) {
			if next == nil {
				next = maps.Clone(m.latest.Peek())
			}
			rec.request = nil
			next[g.Name] = rec
		}
		if before.Now == "" || now.Now == "" || before.Now == now.Now || before.Type != now.Type ||
			strings.EqualFold(g.Type, "load-balance") {
			continue
		}
		if next == nil {
			next = maps.Clone(m.latest.Peek())
		}
		rec := switchRecord{at: ui.Current().Now(), to: now.Now}
		reason := "原因未报告"
		if request != nil && request.group == g.Name && request.from == before.Now && request.matches(c, now.Now) && request.to == now.Now {
			if m.UndoRevision != nil {
				rec.revision = ui.Untrack(func() uint64 { return m.UndoRevision(request.group, request.from, request.to) })
			}
			if m.UndoRevision == nil || rec.revision != 0 || request.reason == undoReason {
				reason, rec.request = request.reason, request
			}
			if report := m.reports.Peek()[g.Name]; report != nil && report.request == request && rec.request != nil {
				confirmed := *report
				confirmed.confirmed = true
				m.saveReport(g.Name, &confirmed)
			}
		}
		candidates := strings.Join(now.All[:min(len(now.All), 6)], "、")
		if len(now.All) > 6 {
			candidates += fmt.Sprintf(" 等 %d 项", len(now.All))
		}
		rec.text = fmt.Sprintf("最近观察到切换  %s  %s → %s · %s · 当时候选  %s",
			rec.at.Local().Format("15:04:05"), before.Now, now.Now, reason, cmp.Or(candidates, "未知"))
		next[g.Name] = rec
	}
	if next != nil {
		m.latest.Set(next)
	}
}

// Focus focuses the search field, including when navigation will mount it
// later in the same UI batch.
func (m *Model) Focus() {
	m.focusPending = !m.search.Valid()
	if !m.focusPending {
		m.search.Focus()
	}
}

// Reveal may precede Page, for example when navigating from a connection.
// It reveals a matching row without switching proxies or moving the editor.
func (m *Model) Reveal(group, node string) {
	m.dependencies.Set(nil)
	m.query.Set("")
	m.resetConditions()
	if group == "" && node == "" {
		m.inspected.Set(nil)
		m.jump.Set(false)
		m.scroll.ScrollTo(0, 0)
		return
	}
	id, ok := m.data.Peek().resolve(group, node)
	if !ok {
		id = item{group: group, name: node, index: -1}
	}
	m.folded.Delete(id.group)
	m.inspected.Set(&id)
	m.jump.Set(true)
}

type page struct {
	*Model
	size      ui.Reader[ui.Size]
	counts    *ui.Memo[map[string]int]
	compact   *ui.Memo[bool]
	chosen    *ui.Memo[item]
	probe     *ui.Signal[*probePlan]
	tuning    *ui.Signal[*toleranceRequest]
	editing   *ui.Signal[*profile.Proxy]
	automatic *ui.Signal[*autoRequest]
}

var (
	line   = s.Of(s.Width(s.Fill), s.NoShrink(true), s.Align(s.Center), s.Gap(8), s.PaddingX(20))
	clip   = s.Of(s.MinWidth(0), s.SingleLine(true), s.Overflow(s.Clip))
	flex   = s.Of(s.MinWidth(0), s.Width(0), s.Grow(1))
	action = s.Of(s.Direction(s.Horizontal), s.Align(s.Center), s.Cursor(s.CursorPointer), s.Gap(6), s.Radius(7), s.Focused(s.Background(kit.Tokens.AccentSoft)))
)

// Page fills the bounded flex area supplied by the workspace.
func (m *Model) Page() {
	root := ui.Column().Key("proxies-page").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.MinWidth(0))
	p := &page{Model: m, size: root.Size(), probe: ui.NewSignal[*probePlan](nil), tuning: ui.NewSignal[*toleranceRequest](nil),
		editing: ui.NewSignal[*profile.Proxy](nil), automatic: ui.NewSignal[*autoRequest](nil)}
	p.compact = ui.NewMemo(func() bool { return m.view.Get() == "列表" })
	p.counts = ui.NewMemoFunc(func() map[string]int {
		if !m.Running() {
			return nil
		}
		records := m.Records()
		if records == nil {
			return nil
		}
		return activeCounts(records)
	}, func(a, b map[string]int) bool {
		return (a == nil) == (b == nil) && maps.Equal(a, b)
	})
	p.chosen = ui.NewMemo(func() item {
		id := m.inspected.Get()
		if id == nil {
			return item{}
		}
		c := m.order.Get()
		if c.reference(*id).Path != "" {
			return *id // preserve the particular occurrence that was clicked
		}
		resolved, ok := c.resolve(id.group, id.name)
		if !ok {
			resolved, _ = m.data.Get().resolve(id.group, id.name)
		}
		return resolved
	})
	root.Children(func() {
		ui.DynamicOn(m.dependencies.Get, func(browser *dependencyBrowser) {
			if browser != nil {
				p.dependencyPage(browser)
				return
			}
			p.toolbar()
			ui.Show(p.filtering.Get, p.filters)
			ui.Divider()
			p.list()
			ui.Show(func() bool { return m.inspected.Get() != nil }, p.details)
		})
		kit.ModalFor(p.editing, 480, p.factsDialog, kit.WithModalTitle("核实节点属性"))
		if m.Delay != nil {
			kit.ModalFor(p.probe, 500, p.probeDialog, kit.WithModalTitle("延迟测试"))
			if m.Select != nil {
				kit.ModalFor(p.automatic, 680, p.autoDialog, kit.WithModalTitle("自动选择线路"),
					kit.WithModalStyle(s.Gap(12), s.Padding(18)))
			}
		}
		if m.Preview != nil {
			kit.ModalFor(p.tuning, 480, p.toleranceDialog, kit.WithModalTitle("自动选择容差"))
		}
	})
}

// A shortcut can precede mounting or finish while the dependency index is
// being prepared. Defer focus until the requested input actually exists.
func (m *Model) restoreSearchFocus() {
	if search := m.search; m.focusPending && search.Valid() {
		ui.Current().Post(func() {
			if search.Valid() && m.focusPending {
				m.Focus()
			}
		})
	}
}

func (p *page) toolbar() {
	ui.Row().Style(line, s.PaddingY(16), s.Wrap(true), s.When(func() bool { return p.size.Get().Width < 540 }, s.Gap(4))).Children(func() {
		ui.Text("代理").Style(kit.TextHeading, s.Grow(1), s.MinWidth(48))
		editing := func() bool { return p.query.Get() != "" }
		ui.Box().Style(s.Width(func() float32 { return max(120, min(300, p.size.Get().Width-432)) })).Children(func() {
			placeholder := func() string {
				if p.size.Get().Width < 500 {
					return "搜索代理"
				}
				return "搜索策略组或节点"
			}
			kit.TextField(p.query, kit.WithKey("proxies-search"), kit.WithInputRef(&p.search),
				kit.WithAriaLabel("搜索代理"), kit.WithPlaceholder(placeholder), kit.WithLeadingIcon(kit.IconSearch),
				kit.WithInputSize(kit.SizeSM), kit.WithFullWidth(), kit.WithStyle(s.When(editing, s.PaddingRight(kit.ControlHeightSM))))
			p.restoreSearchFocus()
			ui.Show(editing, func() {
				icon(kit.IconClose, "清空搜索", func() { p.query.Set(""); p.Focus() }, kit.WithStyle(s.Position(s.Absolute), s.Right(0), s.Top(0)))
			})
		})
		icon(funnel, "筛选代理线路", func() {
			if p.filtering.Peek() {
				p.resetConditions()
			} else {
				p.filtering.Set(true)
			}
		}, kit.WithStyle(s.When(p.filtering, s.Background(kit.Tokens.AccentSoft), s.TextColor(kit.Tokens.AccentFg)))).Expanded(p.filtering)
		label := func() string {
			if p.byDelay.Get() {
				return "延迟 ↑"
			}
			return "文件顺序"
		}
		kit.Button(label, kit.WithVariant(kit.ButtonGhost), kit.WithSize(kit.SizeSM), kit.WithKey("proxies-order"),
			kit.WithOnClick(func() { p.byDelay.Set(!p.byDelay.Peek()) }),
			kit.WithStyle(s.PaddingX(7), s.When(p.byDelay, s.TextColor(kit.Tokens.AccentFg)))).Checked(p.byDelay).
			Tooltip("临时按组内延迟排序，优先显示手动测试。目标可能不同，排序不改变策略。")
		kit.Tabs(p.view, func() []kit.TabItem {
			return []kit.TabItem{{ID: "分组", Label: "分组"}, {ID: "列表", Label: "列表"}}
		}, kit.WithTabSize(kit.SizeSM))
		open := func() { p.openDependencies(profile.Location{}) }
		ui.Show(func() bool { return p.size.Get().Width >= 560 }, func() {
			kit.Button("配置依赖", kit.WithIcon(kit.IconRoutes), kit.WithSize(kit.SizeSM), kit.WithKey("proxies-dependencies"), kit.WithOnClick(open))
		}, func() {
			icon(kit.IconRoutes, "配置依赖", open, kit.WithKey("proxies-dependencies"))
		})
	})
}

func (p *page) list() {
	columns := ui.NewMemo(func() int {
		if p.compact.Get() {
			return 1
		}
		return max(1, min(3, int((p.size.Get().Width-30)/290)))
	})
	rows := ui.NewMemoFunc(func() []row {
		f := filter{conditions: p.conditions(), query: p.query.Get(), columns: columns.Get(), folded: p.folded.Has}
		if f.region != "" || f.carrier != "" {
			f.facts = p.facts.Get()
		}
		if p.byDelay.Get() {
			f.delay = p.latency
		}
		c := p.order.Get()
		if f.query != "" {
			c = p.data.Get() // a provider's reported type is searchable
		}
		return c.rows(f)
	}, slices.Equal)
	first := true
	type search struct {
		conditions
		query string
	}
	ui.Watch(func() search { return search{p.conditions(), p.query.Get()} }, func(q, prev search) {
		if !first && q != prev && !p.jump.Peek() {
			p.scroll.ScrollTo(0, 0)
		}
		first = false
	})
	ui.Box().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Show(func() bool { return len(rows.Get()) > 0 }, func() {
			list := ui.List(rows, row.key, func(r row, handle ui.ListRow) {
				if r.header() {
					p.header(r.key().group, handle)
				} else {
					p.strip(r)
				}
			}).Header(row.header).RowStyle(s.Of(s.Padding(0), s.Radius(0))).
				Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(0)).Label("代理")
			list.Element.Key("proxies-list").TrackScroll(p.scroll)
			// The width resolves after mounting, and only then is the number of
			// columns known. A normal refresh must not steal the user's scroll.
			ui.Watch(func() int {
				if !p.jump.Get() || p.size.Get().Width <= 0 {
					return -1
				}
				id := p.chosen.Get()
				if id == (item{}) {
					return -1
				}
				return slices.IndexFunc(rows.Get(), func(r row) bool { return r.contains(id) })
			}, func(i, _ int) {
				if i >= 0 {
					list.ScrollTo(i, s.Center)
					p.jump.Set(false)
				}
			})
		}, p.empty)
	})
}

func (p *page) empty() {
	ui.Show(func() bool { return len(p.data.Get().order) == 0 }, func() {
		kit.EmptyState(kit.IconGlobe, "暂无代理组或节点", "导入配置后可在这里查看策略组和节点。", func() {
			if p.Import != nil {
				kit.Button("导入配置", kit.WithOnClick(p.Import), kit.WithDisabled(p.Busy), kit.WithVariant(kit.ButtonPrimary))
			}
		})
	}, func() {
		kit.EmptyState(kit.IconSearch, "没有匹配的代理", "请更换关键词或调整线路条件。", func() {
			small("清除筛选", func() { p.query.Set(""); p.resetConditions() })
		})
	})
}

func icon(svg *ui.SVG, label string, fn func(), opts ...kit.ButtonOption) ui.Element {
	opts = append(opts, kit.WithSize(kit.SizeSM), kit.WithOnClick(fn))
	return kit.IconButton(svg, label, opts...).Tooltip(label)
}

func (p *page) group(name string) *section {
	if g := p.data.Get().groups[name]; g != nil {
		return g
	}
	return &section{} // a virtual row about to be removed
}

func (p *page) header(name string, handle ui.ListRow) {
	title := cmp.Or(name, "其他节点")
	searching := func() bool { return strings.TrimSpace(p.query.Get()) != "" || p.conditions() != (conditions{}) }
	expanded := func() bool { return searching() || !p.folded.Has(name) }
	ui.Column().Style(s.Width(s.Fill), s.Background(kit.Tokens.CardBg)).Children(func() {
		ui.Show(func() bool { return handle.Index() > 0 }, func() { ui.Divider() })
		ui.Row().Style(line, s.PaddingY(11), s.Gap(4)).Children(func() {
			ui.ButtonBase().Label("展开或收起"+title).Expanded(expanded).Disabled(searching).
				Style(action, s.MinWidth(0), s.Height(32), s.MaxWidth(func() float32 { return max(80, min(260, p.size.Get().Width*0.31)) })).
				OnClick(func() { p.folded.Toggle(name) }).Children(func() {
				kit.Icon(kit.IconChevronDown, 15, kit.Tokens.TextMuted).Style(s.When(func() bool { return !expanded() }, s.Rotate(-90)))
				ui.Text(title).Style(kit.TextSection, clip).Tooltip(title)
				ui.Text(func() string { return fmt.Sprint(len(p.group(name).items)) }).Style(kit.TextCaption)
			})
			if name == "" {
				return
			}
			id := item{group: name}
			ui.ButtonBase().Style(action, s.Height(32), s.PaddingX(5), s.MinWidth(0), s.Hover(s.Background(kit.Tokens.SidebarHoverBg))).
				Tooltip(func() string { return policy(p.group(name).Type) + " · 查看选路依据" }).
				Label("查看" + name + "策略").OnClick(func() { p.inspect(id) }).Children(func() {
				ui.Text(func() string { return p.group(name).Type }).Style(kit.TextCaption, clip)
			})
			current := func() string { return p.data.Get().live[name].Now }
			ui.ButtonBase().Style(action, flex, s.Height(32)).Label("定位" + name + "当前节点").
				Disabled(func() bool { return current() == "" }).OnClick(func() {
				if n := p.data.Peek().live[name].Now; n != "" {
					p.Reveal(name, n)
				}
			}).Children(func() {
				ui.Text(func() string {
					if n := current(); n != "" {
						return "当前 · " + n
					}
					if !p.Running() {
						return "内核未运行"
					}
					if members := p.data.Get().live[name].All; members == nil {
						return "等待内核成员"
					} else if len(members) == 0 {
						return "暂无运行时成员"
					}
					return "未报告选择"
				}).Style(kit.TextCaption, clip, s.Grow(1), s.When(func() bool { return current() != "" }, s.TextColor(kit.Tokens.AccentFg))).Tooltip(current)
			})
			p.connections(name)
			p.autoAction(name, true)
			p.undoAction(name, true)
			if p.Delay != nil {
				ui.DynamicOn(func() bool { return p.data.Get().usesOwnTarget(name) }, func(currentOnly bool) {
					scope := "整组延迟"
					if currentOnly {
						scope = "当前线路延迟"
					}
					icon(gauge, "测试"+name+scope, func() { p.begin(name, !currentOnly) },
						kit.WithDisabled(func() bool { return p.Busy() || len(p.data.Get().live[name].All) == 0 }))
				})
			}
			if p.Locate != nil {
				p.definitionLink(kit.IconLogs, "定位"+name+"组定义", name)
			}
		})
	})
}

func (p *page) connections(name string) {
	label := func() string {
		if p.counts.Get() == nil {
			return "活跃连接未知"
		}
		return fmt.Sprintf("%d 条活跃连接", p.counts.Get()[name])
	}
	if p.Connections == nil {
		ui.Text(label).Style(kit.TextCaption)
		return
	}
	kit.Button(label, kit.WithAriaLabel("查看"+name+"活跃连接"), kit.WithSize(kit.SizeSM), kit.WithVariant(kit.ButtonGhost),
		kit.WithStyle(s.PaddingX(6)), kit.WithOnClick(func() { p.Connections(name) }))
}

func (p *page) locate(loc profile.Location) {
	if p.Locate != nil && loc.Path != "" {
		p.Locate(loc)
	}
}

func (p *page) definitionLink(svg *ui.SVG, label, name string) {
	icon(svg, label, func() { p.locate(p.order.Peek().definition(name)) }).Tooltip(func() string {
		loc := p.order.Get().definition(name)
		return label + " · " + fieldHint(loc.Path, loc.Line)
	})
}
