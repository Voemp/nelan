package workspace

import (
	"cmp"
	"context"
	"fmt"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/client"
	"nelan/internal/diagnosis"
	"nelan/internal/policy"
	"nelan/internal/profile"
	"nelan/internal/traffic"
	"nelan/internal/ui/connections"
	"nelan/internal/ui/diagnostics"
	"nelan/internal/ui/editor"
	"nelan/internal/ui/kit"
	"nelan/internal/ui/rulesview"
	"nelan/internal/ui/topology"
)

func (v *clientView) connections(f traffic.Filter, id string) {
	v.list.Show(f, id)
	v.navigate(PageConnections)
}
func (v *clientView) showRecord(r traffic.Record) { v.connections(traffic.Filter{}, r.ID) }
func (v *clientView) index(version string) *client.Index {
	if s := v.state.Peek(); s.Index.Version == version {
		return s.Index
	}
	return v.history[version]
}
func (v *clientView) locatePath(path string, open bool) {
	if d := v.doc.Peek(); d != nil {
		if loc, ok := d.Locate(path); ok {
			v.locate(loc, open)
		}
	}
}
func (v *clientView) locateLine(line int) {
	if d := v.doc.Peek(); d != nil {
		if loc, ok := d.At(line, 0); ok {
			v.locate(loc, true)
			return
		}
	}
	kit.ToastInfo(v.c, "没有找到这行对应的配置字段")
}
func (v *clientView) locate(loc profile.Location, open bool) {
	d := v.doc.Peek()
	if d == nil {
		return
	}
	current, ok := d.Resolve(loc)
	if !ok {
		v.unresolved(loc.Version)
		return
	}
	if open && (v.w.sidebarCollapsed.Peek() || v.state.Peek().Terminal) {
		v.expandEditor(true)
	}
	// A collapsed editor has no mounted observer. Sync its baseline before
	// moving the caret, even when the expanded view will mount this frame.
	v.editor.Sync()
	dirty := ui.Untrack(v.editor.Dirty)
	first, _ := d.At(current.Line, 0)
	if dirty || first.Column < current.Column {
		// A draft may have moved the field, and a flow collection may have
		// several items on one line. Resolve the actual field in both cases.
		go func() {
			ref := editor.ReferenceAt(string(d.Raw), current.Line, current.Column)
			v.post(func() {
				if d != v.doc.Peek() {
					return
				}
				if v.editor.LocateReference(ref) {
					v.field.Set(current.Line)
				} else if dirty {
					kit.ToastInfo(v.c, "草稿中的字段已更改或不唯一，已保留当前选择")
				} else {
					v.unresolved(current.Version)
				}
			})
		}()
		return
	}
	v.editor.Locate(current.Line)
	v.field.Set(current.Line)
}
func (v *clientView) unresolved(version string) {
	if version == "" || version == client.Version(v.doc.Peek()) {
		kit.ToastInfo(v.c, "当前记录缺少唯一的配置位置，未跳转")
		return
	}
	v.ask("原配置项已删除或无法唯一定位", "这条连接使用的是另一版本。可比较当时的配置和当前文件，确认前不会改变运行状态。", "查看历史差异", func() { v.rollback(version) })
}
func (v *clientView) locateRecord(r traffic.Record, field string) {
	if r.Version == "" {
		v.unresolved("")
		return
	}
	if d := v.doc.Peek(); d != nil && d.Version == r.Version {
		if loc, ok := v.state.Peek().Index.Location(d, r, field); ok {
			v.locate(loc, true)
		} else {
			v.unresolved(r.Version)
		}
		return
	}
	var loc profile.Location
	var ok bool
	v.do("查找原始配置", func(ctx context.Context) error {
		d, err := v.Manager.ReadVersion(r.Version)
		if err != nil {
			return err
		}
		loc, ok = client.NewIndex(d).Location(d, r, field)
		return nil
	}, func() {
		if ok {
			v.locate(loc, true)
		} else {
			v.unresolved(r.Version)
		}
	})
}

func (v *clientView) fieldLocation(d *profile.Document, line int) (profile.Location, bool) {
	if d == nil {
		return profile.Location{}, false
	}
	caret, col := v.editor.Position()
	if caret != line {
		col = 0
	}
	loc, ok := d.At(line, col)
	if !ok {
		loc, ok = d.At(line, 0)
	}
	return loc, ok
}
func (v *clientView) relatedCount(line int) int {
	state := v.state.Get()
	loc, ok := v.fieldLocation(state.Document, line)
	if !ok {
		return 0
	}
	count := 0
	for _, r := range state.Traffic.Records {
		if state.Index.Related(r, loc) {
			count++
		}
	}
	return count
}
func (v *clientView) reverse(line int) {
	state := v.state.Peek()
	loc, ok := v.fieldLocation(state.Document, line)
	if !ok {
		return
	}
	v.related(state.Index, loc)
}
func (v *clientView) related(idx *client.Index, loc profile.Location) {
	v.list.Related(fmt.Sprintf("config.yaml · 第 %d 行", loc.Line), loc.Version, func(r traffic.Record) bool { return idx.Related(r, loc) })
	v.navigate(PageConnections)
}
func (v *clientView) topologyFor(r traffic.Record) {
	v.chosen.Set(r.ID)
	v.graphBack = v.w.activePage.Peek()
	v.navigate(PageTopology)
}
func (v *clientView) backFromGraph() { v.navigate(cmp.Or(v.graphBack, PageHome)) }

func (v *clientView) paths() []topology.Path {
	selected := v.chosen.Get()
	var paths []topology.Path
	for _, r := range v.records() {
		if r.State != traffic.Active && r.ID != selected {
			continue
		}
		p := topology.Path{ID: r.ID, App: r.App, Device: r.Device, Engine: "Mihomo", Entry: r.Entry, Host: cmp.Or(r.Host, r.IP),
			Port: r.Port, Network: r.Network, Rule: r.Rule, Condition: r.Payload, Group: r.Group(), Node: r.Node(),
			Version: r.Version[:min(len(r.Version), 8)], Historical: r.State != traffic.Active, Failure: r.Reason}
		if r.App != "" {
			p.SourceIcon = kit.IconApps
		} else {
			p.SourceIcon = kit.IconDevices
		}
		if !r.Time().IsZero() {
			p.Time = r.Time().Local().Format("15:04:05.000")
		}
		if !r.FirstReturn.IsZero() {
			p.FirstByte = r.FirstReturn.Local().Format("15:04:05.000") + " 首次采样"
		}
		if r.Down > 0 {
			p.Received = connections.Bytes(r.Down)
		}
		if idx := v.index(r.Version); idx != nil {
			if node, ok := idx.Nodes[r.Node()]; ok {
				p.Protocol, p.Server = node.Type, node.Server
				if node.Port != 0 {
					p.ServerPort = strconv.Itoa(node.Port)
				}
			}
			if _, ok := idx.Groups[r.DialPolicy]; ok && p.Group == "" {
				p.Group = r.DialPolicy
			}
			if g, ok := idx.Groups[p.Group]; ok && len(g.Members) > 1 {
				for _, member := range g.Members {
					if !r.Touches(member.Name) {
						p.Alternative = member.Name
						break
					}
				}
			}
		}
		paths = append(paths, p)
	}
	return paths
}
func (v *clientView) graph(expanded bool) {
	if expanded {
		ui.Row().Style(clientRow, s.Padding(10, 18)).Children(func() {
			button := "返回首页"
			if v.graphBack == PageConnections {
				button = "返回连接"
			}
			action(button, "topology-back", kit.ButtonSecondary, v.backFromGraph)
			ui.Text("连接拓扑").Style(kit.TextSection)
		})
	}
	find := func(id string) traffic.Record { r, _ := v.state.Peek().Traffic.Find(id); return r }
	topology.Canvas(topology.Options{
		Paths: v.paths, Selected: v.chosen, View: v.diagram, Expanded: expanded,
		OnDetails:  func(id string) { v.showRecord(find(id)) },
		OnDiagnose: func(id string) { v.diagnose(find(id)) },
		OnLocate: func(id, field string) {
			r := find(id)
			switch field {
			case "app", "engine", "return":
				v.showRecord(r)
			default:
				v.locateRecord(r, field)
			}
		},
		OnExpand: func() {
			if expanded {
				v.backFromGraph()
			} else {
				v.graphBack = PageHome
				v.navigate(PageTopology)
			}
		},
	})
}

func (v *clientView) diagnose(r traffic.Record) {
	v.appMode = false
	v.chosen.Set(r.ID)
	v.navigate(PageDiagnostics)
}
func (v *clientView) appProblem() {
	v.appMode = true
	v.navigate(PageDiagnostics)
}
func recordQuery(r traffic.Record) policy.Query {
	q, _ := policy.NewQuery(r.Target(), r.Network)
	q.Process, q.InType, q.SourceIP = r.App, r.Entry, r.SourceIP
	if port, err := strconv.ParseUint(r.SourcePort, 10, 16); err == nil {
		q.SourcePort = uint16(port)
	}
	return q
}

// A local application's next connection usually has a different source port.
// Keep the observed address and inbound, and never broaden an unidentified
// application's query. The rules page and forecasts still use recordQuery.
func favoriteQuery(q policy.Query) policy.Query {
	if strings.TrimSpace(q.Process) != "" {
		q.SourcePort = 0
	}
	return q
}

func (v *clientView) expected(r traffic.Record) string {
	// Favorites have no device field. Only the local sampler's observations
	// can be tied to this machine's saved preferences.
	if r.Device != "本机" {
		return ""
	}
	q := recordQuery(r)
	target := favoriteQuery(q)
	var expected string
	for _, f := range v.favorites.Get() {
		if f.Query == q {
			return f.Expected
		}
		if f.Query == target {
			expected = f.Expected
		}
	}
	return expected
}
func (v *clientView) forecast(r traffic.Record) string {
	p := v.policy.Get()
	if p == nil {
		return "尚无可推演的配置"
	}
	out := p.MatchWith(recordQuery(r), v.choices.Get())
	if !out.Certain {
		return "尚不能确定 · " + out.Reason
	}
	if len(out.Path) > 0 {
		return strings.Join(out.Path, " → ")
	}
	return out.Target
}
func (v *clientView) favorite(r traffic.Record, expected string) {
	if r.Device != "本机" {
		kit.ToastInfo(v.c, "只能从已确认的本机连接收藏预期")
		return
	}
	q := favoriteQuery(recordQuery(r))
	v.do("正在保存预期", func(context.Context) error {
		list, err := policy.LoadFavorites(v.Dir)
		if err != nil {
			return err
		}
		list, err = policy.WithFavorite(list, policy.Favorite{Query: q, Expected: expected})
		if err != nil {
			return err
		}
		return policy.SaveFavorites(v.Dir, list)
	}, func() { v.loadFavorites(); kit.ToastSuccess(v.c, "已收藏目标和预期出口") })
}
func (v *clientView) openRules(r traffic.Record, expected string) {
	h := rulesview.History{Version: r.Version, Rule: r.Match(), Target: cmp.Or(r.Group(), r.Node(), r.DialPolicy), Query: recordQuery(r)}
	if idx := v.index(r.Version); idx != nil {
		if rule, ok := idx.Match(r); ok {
			h.Rule, h.Line, h.Target = rule.Raw, rule.Line, rule.Target
		}
	}
	v.rules = rulesview.Options{Query: h.Query, Expected: expected, History: &h, FocusRule: h.Rule}
	v.navigate(PageRules)
}
func (v *clientView) resetRuleView() { v.rules = rulesview.Options{} }
func (v *clientView) diagnoseFix(r traffic.Record, expected string) {
	p := v.policy.Peek()
	if p == nil {
		v.openRules(r, expected)
		return
	}
	result := p.DiagnoseWith(recordQuery(r), expected, v.choices.Peek())
	if result.Swap == nil {
		kit.ToastInfo(v.c, result.Reason)
		v.openRules(r, expected)
		return
	}
	raw, err := p.Swap(result.Swap.First, result.Swap.Second)
	if err != nil {
		kit.ToastWarning(v.c, err.Error())
		return
	}
	v.preview("诊断修正", raw)
}
func (v *clientView) diagnostics() {
	ui.Row().Style(clientRow, s.Padding(8, 16, 0), s.Justify(s.End)).Children(func() {
		action("MCP 与诊断授权", "diagnostics-assist", kit.ButtonGhost, func() { v.navigate(PageAssist) }, kit.WithIcon(kit.IconShield))
	})
	o := diagnostics.Options{
		Records: v.records, Selected: v.chosen, AppMode: v.appMode, Status: v.scope, Version: v.version,
		Expected: v.expected, Forecast: v.forecast, OnConnection: v.showRecord, OnRules: v.openRules,
		OnPreview: v.diagnoseFix, OnFavorite: v.favorite, CheckFrom: func() string { return "本机 · Mihomo 混合入口" },
		OnVerified: func(r traffic.Record, result diagnosis.Verification) {
			v.verification.Set(verification{r.ID, client.Version(v.doc.Peek()), result})
		},
	}
	ui.DynamicOn(func() bool {
		state := v.state.Get()
		return state.Running && state.NetworkRecovery == 0 && !state.Terminal && state.Document.MixedPort != 0
	}, func(available bool) {
		opts := o
		if available {
			opts.Check = v.Manager.Check
		}
		diagnostics.Page(opts)
	})
}
func (v *clientView) rulesPage() {
	o := v.rules
	o.Dir, o.Current, o.Preview, o.Locate, o.Choices = v.Dir, v.raw, v.preview, v.locateLine, v.choices.Get
	o.Group = func(group string) { v.proxies.Reveal(group, ""); v.navigate(PageProxies) }
	o.Upstream = func() { v.incoming = nil; v.syncModule = "rules"; v.navigate(PageSync) }
	o.Connections = func(raw string) {
		state := v.state.Peek()
		if state.Document == nil {
			return
		}
		var target profile.Location
		for _, rule := range state.Document.Rules {
			if raw == rule.Raw {
				if target.Line > 0 {
					kit.ToastInfo(v.c, "相同规则出现多次，无法确定连接归属")
					return
				}
				target = rule.Location
			}
		}
		if target.Line > 0 {
			v.related(state.Index, target)
		}
	}
	rulesview.Page(o)
}
