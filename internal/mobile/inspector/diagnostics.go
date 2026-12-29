package inspector

import (
	"cmp"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/diagnosis"
	"nelan/internal/policy"
	"nelan/internal/profile"
	"nelan/internal/traffic"
	"nelan/internal/ui/kit"
)

// Diagnosis reads a single selected record or helps the user reason about
// a symptom. It never enumerates apps, samples sockets or runs a probe.
func (m *Model) Diagnosis() {
	page("inspector-diagnostics", "诊断", func() {
		current := m.selectedRecord()
		picking := ui.NewSignal(false)
		query := ui.NewSignal("")
		position := ui.NewScrollState()
		ui.Show(m.manual, m.symptoms, func() {
			ui.DynamicOn(func() string {
				if picking.Get() {
					return ""
				}
				return current.Get().ID
			}, func(id string) {
				if id == "" {
					ui.Row().Style(row).Children(func() {
						ui.Text("选择记录").Style(kit.TextTitle, flex)
						button("应用连不上", "diagnose-missing", kit.ButtonSoftAccent, func() { m.manual.Set(true) })
					})
					ui.Text(m.scope).Style(note, s.MaxLines(2))
					search(query, "diagnose-search", "搜索应用、目标或出口")
					ui.Show(func() bool { return !picking.Get() && m.selected.Get() != "" }, func() {
						ui.Text("原记录已移出，请重新选择。").Style(note)
					})
					results := ui.NewMemoFunc(func() []traffic.Record {
						return m.filtered(traffic.Filter{Search: query.Get()})
					}, nil)
					ui.Show(func() bool { return len(results.Get()) == 0 }, func() {
						empty(kit.IconAnalysis, "暂无可分析的连接", "仅使用本应用已有记录，可从“应用连不上”开始人工核对。")
					}, func() {
						trafficList(results, m.selected, position, func(id string) { m.selectRecord(id); picking.Set(false) })
					})
					return
				}
				m.diagnose(current, func() { picking.Set(true) })
			})
		})
	})
}

func (m *Model) scope() string {
	version := "版本未知"
	if d := m.opts.Current(); d != nil {
		version = shortVersion(d.Version)
	}
	return join(cmp.Or(m.opts.Scope(), "接管范围未提供"), "当前配置 "+version)
}

func (m *Model) diagnose(current *ui.Memo[traffic.Record], back func()) {
	fav := m.openFavorites()
	q := ui.NewMemo(func() policy.Query { q, _ := recordQuery(current.Get()); return q })
	override := ui.NewSignal[*string](nil)
	expected := ui.NewMemo(func() string {
		if o := override.Get(); o != nil {
			return *o
		}
		return fav.expected(q.Get())
	})
	report := ui.NewMemoFunc(func() diagnosis.Report { return reportFor(current.Get(), expected.Get()) }, nil)
	feedback := ui.NewSignal("")
	render := func(v *ruleView, problem string) {
		ui.Row().Style(row).Children(func() {
			button("另选记录", "diagnose-back", kit.ButtonGhost, back)
			ui.Box().Style(flex)
			button("原连接", "diagnose-source", kit.ButtonSecondary, func() { m.Inspect(current.Peek().ID) }, kit.WithDisabled(m.opts.Navigate == nil))
			button("规则推演", "diagnose-rules", kit.ButtonSoftAccent, func() {
				m.explain(current.Peek(), expected.Peek())
			}, kit.WithDisabled(func() bool { return q.Get().Address() == "" || v == nil || m.opts.Navigate == nil }))
		})
		scroll("diagnose-record", func() {
			ui.Text(func() string { return cmp.Or(current.Get().Target(), "目标未记录") }).Style(heading, s.BreakAll(true))
			ui.Text(func() string {
				r := current.Get()
				return join(string(r.State), cmp.Or(r.App, "应用未记录"), strings.ToUpper(r.Network), r.Entry, r.Device)
			}).Style(note)
			ui.Text(func() string {
				src := report.Get().Source
				return join(src.Kind, clock(src.At), "当时配置 "+shortVersion(src.Version))
			}).Style(note)
			field("历史命中", func() string { return report.Get().Route.Rule })
			field("当时出口链", func() string { return report.Get().Route.Path })
			ui.Show(func() bool { return current.Get().DialPolicy != "" }, func() {
				field("拨号尝试", func() string { return current.Get().DialPolicy })
			})
			field("分流判断", func() string { return join(expected.Get(), report.Get().Route.Verdict) })
			field("目标响应", func() string { return report.Get().Reachability })
			ui.Show(func() bool { return report.Get().FirstFailure != "" }, func() {
				ui.Text(func() string { return "首个失败  ·  " + report.Get().FirstFailure }).Style(body, s.TextColor(kit.Tokens.Danger))
			})
			ui.Divider()
			ui.Text("当前推演").Style(kit.TextSection)
			ui.Text(m.scope).Style(note)
			if v == nil {
				notice(problem + "，保留历史证据。")
			} else {
				v.expectationPicker(expected.Get)
				fav.saveButton(q.Get, expected.Get)
				ui.DynamicOn(v.result.Get, func(d *prediction) {
					if d == nil {
						ui.Text("当前缺少有效的推演条件。").Style(note)
						return
					}
					notice("仅模拟  ·  " + forecastText(d.Result))
					ui.Text(d.Result.Reason).Style(body)
					if d.State != policy.Unspecified {
						ui.Text(d.Reason).Style(note)
					}
					if d.Swap != nil {
						v.swapButton(d)
					}
				})
			}
			fav.status()
			ui.Divider()
			field("记录标识", func() string { return report.Get().Source.ID })
			findings(report.Get)
			originalOperation(feedback)
		})
	}
	m.withPolicy(func(d *profile.Document, p *policy.Policy) {
		v := m.newRuleView(d, p, fav)
		v.workspace(q.Get, expected.Get, func(target string) { override.Set(&target) }, func() { render(v, "") })
	}, func(reason string) { render(nil, reason) })
}

func (m *Model) symptoms() {
	choose := ui.NewSignal(false)
	ui.Show(choose, func() {
		picker("现象", func() []string {
			return []string{
				diagnosis.Missing, diagnosis.DNS, diagnosis.Timeout, diagnosis.Loopback, diagnosis.Accelerator, diagnosis.Remote,
			}
		}, m.symptom.Peek(), "", func(s string) { m.symptom.Set(s); choose.Set(false) }, func() { choose.Set(false) })
	}, func() {
		ui.Row().Style(row).Children(func() {
			button("返回记录", "symptoms-back", kit.ButtonGhost, func() { m.manual.Set(false) })
			ui.Text("应用连不上").Style(kit.TextTitle, flex)
		})
		scroll("diagnose-symptoms", func() {
			ui.Text(m.scope).Style(body)
			notice("这里只读取本应用已有的配置和连接记录，不读取手机进程或系统丢包事件，不发起网络访问。")
			touchRow("symptom-picker", "选择现象", 48, func() bool { return m.symptom.Get() != "" }, func() { choose.Set(true) }, func() {
				ui.Text("现象").Style(kit.TextSection)
				ui.Text(m.symptom).Style(kit.TextBody, line, flex, s.TextAlign(s.End))
				chevron()
			})
			ui.DynamicOn(m.symptom.Get, func(symptom string) {
				// The choice is a user report. A zero observation prevents it
				// from becoming a fabricated phone process or socket event.
				report := diagnosis.AnalyzeApplication(diagnosis.Scope{}, symptom, diagnosis.Observation{})
				findings(func() diagnosis.Report { return report })
				originalOperation(ui.NewSignal(""))
			})
		})
	})
}

func findings(get func() diagnosis.Report) {
	ui.Text("证据与缺口").Style(kit.TextTitle)
	field("最后确认", func() string { return get().LastConfirmed })
	for _, item := range []struct {
		title  string
		values func(diagnosis.Report) []string
	}{
		{"确定事实", func(r diagnosis.Report) []string { return r.Facts }},
		{"可能原因", func(r diagnosis.Report) []string { return r.Hypotheses }},
		{"尚不能确定", func(r diagnosis.Report) []string { return r.Unknowns }},
		{"下一步", func(r diagnosis.Report) []string { return r.Next }},
	} {
		ui.Show(func() bool { return len(item.values(get())) > 0 }, func() {
			ui.Text(item.title).Style(kit.TextSection)
			ui.Text(func() string { return strings.Join(item.values(get()), "\n") }).Style(body)
		})
	}
	ui.Divider()
	ui.Text("单变量对照").Style(kit.TextSection)
	ui.Text(func() string { return get().Experiment }).Style(body)
}

func originalOperation(feedback *ui.Signal[string]) {
	ui.Text("原应用结果由你核实。反馈仅在本页显示，不会产生新连接记录。").Style(note)
	ui.Row().Style(row, s.Wrap(true)).Children(func() {
		for _, label := range []string{"原操作成功", "仍然失败"} {
			button(label, "feedback-"+label, kit.ButtonSecondary, func() { feedback.Set(label) })
		}
		ui.Show(func() bool { return feedback.Get() != "" }, func() {
			button("清除", "feedback-clear", kit.ButtonGhost, func() { feedback.Set("") })
		})
	})
	ui.Show(func() bool { return feedback.Get() != "" }, func() {
		ui.Text(func() string { return "用户反馈  ·  " + feedback.Get() }).Style(note)
	})
}
