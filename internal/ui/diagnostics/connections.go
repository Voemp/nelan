package diagnostics

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"nelan/internal/diagnosis"
	"nelan/internal/traffic"
	"nelan/internal/ui/kit"
)

func connections(o Options, candidateName *ui.Signal[string], openApps func()) {
	picking := ui.NewSignal(candidateName.Peek() != "")
	current := ui.NewMemoFunc(func() traffic.Record {
		id := o.Selected.Get()
		if id != "" {
			r, _ := (traffic.Snapshot{Records: o.Records()}).Find(id)
			return r
		}
		return traffic.Record{}
	}, nil)
	ui.DynamicOn(func() string {
		if picking.Get() {
			return ""
		}
		return current.Get().ID
	}, func(id string) {
		if id == "" {
			chooseConnection(o, candidateName, openApps, func(id string) {
				candidateName.Set("")
				o.Selected.Set(id)
				picking.Set(false)
			})
			return
		}
		// A new selected ID gets a new draft, confirmation and cancellation
		// scope. Ordinary controller counter updates leave the view in place.
		scrollBody(func() {
			connection(o, current, func() { picking.Set(true) })
		})
	})
}

func chooseConnection(o Options, candidateName *ui.Signal[string], openApps func(), choose func(string)) {
	query := ui.NewSignal("")
	selected := ui.NewSignal("")
	filtered := ui.NewMemoFunc(func() []traffic.Record {
		// Filter.Records returns a fresh slice. A similar name is a search
		// aid only. Never attach a candidate to the observed application.
		rows := (traffic.Filter{Search: query.Get()}).Records(o.Records())
		if name := candidateName.Get(); name != "" {
			rows = slices.DeleteFunc(rows, func(r traffic.Record) bool {
				base := r.App[strings.LastIndexAny(r.App, "/\\")+1:]
				return !strings.EqualFold(base, name)
			})
		}
		return rows
	}, nil)
	index := ui.NewMemoFunc(func() map[string]traffic.Record {
		byID := make(map[string]traffic.Record, len(filtered.Get()))
		for _, r := range filtered.Get() {
			byID[r.ID] = r
		}
		return byID
	}, nil)
	ids := ui.NewMemoFunc(func() []string {
		items := make([]string, 0, len(filtered.Get()))
		for _, r := range filtered.Get() {
			if r.ID != "" {
				items = append(items, r.ID)
			}
		}
		return items
	}, slices.Equal)
	ui.Column().Style(bounded).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(14, 20), s.Gap(8), s.NoShrink(true)).Children(func() {
			ui.Text("选择一条连接").Style(kit.TextTitle)
			ui.Show(func() bool { return candidateName.Get() != "" }, func() {
				ui.Row().Style(line).Children(func() {
					ui.Text(func() string {
						return candidateName.Get() + " 的同名候选。请核对设备、目标和时间，名称相同不能证明属于同一实例。"
					}).Style(kit.TextMuted, s.Grow(1), s.MinWidth(0))
					button("查看全部", "diagnostics-unfilter", kit.ButtonSecondary, func() { candidateName.Set("") })
				})
			})
			searchBox(query, "搜索应用、目标或出口", "diagnostics-record-search")
		})
		ui.Show(func() bool { return len(ids.Get()) == 0 }, func() {
			kit.EmptyState(kit.IconSearch, "没有匹配的连接", "可以调整搜索，或从原应用开始检查本机接管范围。", func() {
				button("从本机应用排查", "diagnostics-apps", kit.ButtonSoftAccent, openApps)
			})
		}, func() {
			ui.List(ids, func(id string) string { return id }, func(id string, row ui.ListRow) {
				get := func() traffic.Record { return index.Get()[id] }
				pickerRow(func() string { return recordTitle(get()) }, func() string {
					r := get()
					return fmt.Sprintf("%s    %s    %s    %s", r.State, stamp(r.Time()), cmp.Or(r.Device, "设备未知"), r.Node())
				}, "diagnostics-record-"+id, row, func() { choose(id) })
			}).RowHeight(54).RowStyle(s.Of(s.Padding(0), s.Radius(0))).Style(bounded).Select(selected).
				RowLabel(func(id string) string { return recordTitle(index.Peek()[id]) }).
				OnActivate(choose).Label("可诊断的连接")
		})
	})
}

func recordTitle(r traffic.Record) string {
	return cmp.Or(r.App, "应用未知") + "  →  " + cmp.Or(r.Target(), "目标未知")
}

func provenance(src diagnosis.Source) string {
	return strings.Join([]string{cmp.Or(src.Device, "设备未知"), stamp(src.At), "配置 " + cmp.Or(src.Version, "版本未知"), src.ID}, "  ·  ")
}

func path(route diagnosis.Route) string {
	return cmp.Or(route.Rule, "规则未知") + "  →  " + cmp.Or(route.Path, "出口未知")
}

func connection(o Options, current *ui.Memo[traffic.Record], pick func()) {
	draft := ui.NewSignal("")
	expected := ui.NewMemo(func() string {
		if v := strings.TrimSpace(draft.Get()); v != "" {
			return v
		}
		if o.Expected != nil {
			return o.Expected(current.Get())
		}
		return ""
	})
	report := ui.NewMemoFunc(func() diagnosis.Report {
		return diagnosis.Analyze(current.Get(), expected.Get())
	}, nil)
	ui.Row().Style(line).Children(func() {
		ui.Text(func() string { return recordTitle(current.Get()) }).Style(kit.TextTitle, s.Grow(1), s.MinWidth(0))
		button("另选连接", "diagnostics-pick", kit.ButtonSecondary, pick)
		if o.OnConnection != nil {
			button("查看原连接", "diagnostics-source", kit.ButtonGhost, func() { o.OnConnection(current.Peek()) })
		}
	})
	ui.Text(func() string {
		r := current.Get()
		return "内核记录  ·  " + provenance(report.Get().Source) + "  ·  " + strings.ToUpper(r.Network) + "  " + cmp.Or(r.Entry, "入口未知") + "  " + string(r.State)
	}).Style(kit.TextCaption, s.Width(s.Fill))
	field("实际命中", func() string { return path(report.Get().Route) })
	field("用户预期", func() string {
		v := report.Get().Route
		if v.Expected == "" {
			return v.Verdict
		}
		return v.Expected + "  ·  " + v.Verdict
	})
	field("目标响应", func() string {
		text := report.Get().Reachability
		if first := current.Get().FirstReturn; !first.IsZero() {
			text += "  ·  首次采样到回传 " + stamp(first)
		}
		return text
	})
	if o.Forecast != nil {
		field("当前推演", func() string {
			return "仅模拟  ·  " + cmp.Or(o.Forecast(current.Get()), "缺少可推演的条件")
		})
	}
	ui.Row().Style(line).Children(func() {
		ui.Box().Style(s.Grow(1), s.MinWidth(176)).Children(func() {
			kit.TextField(draft, kit.WithPlaceholder("临时指定预期组或出口"), kit.WithAriaLabel("临时预期"),
				kit.WithKey("diagnostics-expected"), kit.WithInputSize(kit.SizeSM), kit.WithFullWidth())
		})
		for _, action := range []struct {
			name, key        string
			run              func(traffic.Record, string)
			needsExpectation bool
		}{
			{"查看规则", "rules", o.OnRules, false},
			{"收藏预期", "favorite", o.OnFavorite, true},
			{"预览修正", "preview", o.OnPreview, true},
		} {
			if action.run != nil {
				button(action.name, "diagnostics-"+action.key, kit.ButtonSecondary, func() {
					action.run(current.Peek(), expected.Peek())
				}, kit.WithDisabled(func() bool { return action.needsExpectation && expected.Get() == "" }))
			}
		}
	})
	checkPanel(o, current, expected)
	findings(report.Get)
	originalOperation(report.Get)
}
