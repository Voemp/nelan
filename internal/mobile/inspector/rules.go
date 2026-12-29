package inspector

import (
	"context"
	"fmt"
	"maps"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/policy"
	"nelan/internal/profile"
	"nelan/internal/ui/kit"
)

type ruleState struct {
	section, search, target, network *ui.Signal[string]
	scroll                           *ui.ScrollState
	withoutFavorite                  *ui.Signal[bool]
}

func newRuleState() ruleState {
	return ruleState{
		section: ui.NewSignal("规则表"), search: ui.NewSignal(""), target: ui.NewSignal(""),
		network: ui.NewSignal("TCP"), scroll: ui.NewScrollState(), withoutFavorite: ui.NewSignal(false),
	}
}

func (m *Model) useQuery(q policy.Query, id, expected string) {
	m.query.Set(q)
	m.historyID.Set(id)
	m.expected.Set(expected)
	m.rules.withoutFavorite.Set(false)
	m.rules.target.Set(q.Address())
	network := q.Network
	if network == "" {
		network = "未知"
	}
	m.rules.network.Set(network)
	m.rules.section.Set("推演")
	m.rules.search.Set("")
}

func (m *Model) draft() (policy.Query, error) {
	network := m.rules.network.Get()
	if network == "未知" {
		network = ""
	}
	target := m.rules.target.Get()
	q := m.query.Get()
	// Keep the original metadata only for the very same request. Never
	// apply an old DNS answer or process identity to a newly typed host.
	if q.Address() != "" && target == q.Address() && q.Network == network {
		return q, nil
	}
	return policy.NewQuery(target, network)
}

type ruleView struct {
	*Model
	doc     *profile.Document
	p       *policy.Policy
	fav     *favorites
	detail  *ui.Signal[int]
	edit    *ui.Signal[*change]
	picking *ui.Signal[bool]
	message *ui.Signal[string]
	result  *ui.Memo[*prediction]
}

type request struct {
	query    policy.Query
	expected string
	choices  map[string]string
}

func sameRequest(a, b request) bool {
	return a.query == b.query && a.expected == b.expected && maps.Equal(a.choices, b.choices)
}

type prediction struct {
	request
	policy.Diagnosis
}

func predict(p *policy.Policy, input func() request) *ui.Memo[*prediction] {
	key := ui.NewMemoFunc(input, sameRequest)
	worker := ui.NewAsyncFunc(key.Get, func(ctx context.Context, k request) (*prediction, error) {
		if ctx.Err() != nil || k.query.Address() == "" {
			return nil, nil
		}
		return &prediction{k, p.DiagnoseWith(k.query, k.expected, k.choices)}, nil
	}, sameRequest)
	return ui.NewMemo(func() *prediction {
		value := worker.Get()
		// Async retains a previous value during refresh. Do not offer a
		// correction for conditions or choices that are no longer current.
		if value == nil || !sameRequest(value.request, key.Get()) {
			return nil
		}
		return value
	})
}

func (m *Model) withPolicy(ready func(*profile.Document, *policy.Policy), unavailable func(string)) {
	ui.DynamicOn(func() string {
		if d := m.opts.Current(); d != nil {
			return d.Version
		}
		return ""
	}, func(version string) {
		d := ui.Untrack(m.opts.Current)
		if d == nil || version == "" {
			unavailable("尚无生效配置")
			return
		}
		// Document.Raw is an immutable snapshot, including its comments.
		parsed := ui.NewAsync[struct{}](nil, func(ctx context.Context, _ struct{}) (*policy.Policy, error) {
			if ctx.Err() != nil {
				return nil, nil
			}
			p, _ := policy.Parse(d.Raw)
			return p, nil
		})
		ui.Loading(func() { ui.Text("正在读取规则…").Style(note) }, func() {
			ui.DynamicOn(parsed.Get, func(p *policy.Policy) {
				if p == nil {
					unavailable("此配置暂时无法安全推演")
					return
				}
				ready(d, p)
			})
		})
	})
}

// Rules mounts the current file order, offline simulator and local favorites.
func (m *Model) Rules() {
	page("inspector-rules", "规则", func() {
		fav := m.openFavorites()
		m.withPolicy(func(d *profile.Document, p *policy.Policy) {
			v := m.newRuleView(d, p, fav)
			v.workspace(func() policy.Query {
				q, _ := v.draft()
				if q != v.query.Get() {
					q = policy.Query{}
				}
				return q
			}, v.expectation, func(target string) {
				v.expected.Set(target)
				v.rules.withoutFavorite.Set(target == "")
			}, v.content)
		}, func(reason string) {
			empty(kit.IconRules, reason, "需要可读取的本机配置才能按顺序推演。连接页仍保留已有记录。")
		})
	})
}

func (m *Model) newRuleView(d *profile.Document, p *policy.Policy, fav *favorites) *ruleView {
	return &ruleView{Model: m, doc: d, p: p, fav: fav, detail: ui.NewSignal(-1), edit: ui.NewSignal[*change](nil), picking: ui.NewSignal(false), message: ui.NewSignal("")}
}

// Diagnosis and Rules use the same calculation, picker and review. Each
// full-height mode is a sibling, so the lists never inherit a scroll view.
func (v *ruleView) workspace(query func() policy.Query, expected func() string, choose func(string), content func()) {
	v.result = predict(v.p, func() request {
		return request{query(), expected(), maps.Clone(v.opts.Choices())}
	})
	ui.DynamicOn(v.edit.Get, func(c *change) {
		if c != nil {
			v.review(c)
			return
		}
		ui.Show(v.picking, func() {
			picker("预期出口", func() []string { return append([]string{""}, v.p.Targets()...) }, ui.Untrack(expected), "未指定", func(target string) {
				choose(target)
				v.picking.Set(false)
			}, func() { v.picking.Set(false) })
		}, content)
	})
}

func (v *ruleView) expectationPicker(expected func() string) {
	touchRow("rules-expected", "选择预期出口", 44, func() bool { return expected() != "" }, func() { v.picking.Set(true) }, func() {
		ui.Text("预期出口").Style(kit.TextSection)
		ui.Text(func() string {
			if expected() == "" {
				return "未指定"
			}
			return expected()
		}).Style(kit.TextBody, line, flex, s.TextAlign(s.End))
		chevron()
	})
}

func (v *ruleView) content() {
	tabs(v.rules.section, "规则页面", "规则表", "推演", "收藏")
	ui.DynamicOn(v.rules.section.Get, func(tab string) {
		switch tab {
		case "推演":
			v.form()
		case "收藏":
			v.favoriteList()
		default:
			ui.DynamicOn(v.detail.Get, func(i int) {
				if i < 0 || i >= len(v.p.Rules) {
					v.table()
					return
				}
				v.ruleDetail(i)
			})
		}
	})
}

func (v *ruleView) expectation() string {
	if name := v.expected.Get(); name != "" || v.rules.withoutFavorite.Get() {
		return name
	}
	q, _ := v.draft()
	return v.fav.expected(q)
}

func (v *ruleView) run() {
	q, err := v.draft()
	if err != nil {
		v.message.Set(err.Error())
		return
	}
	if q != v.query.Peek() {
		v.historyID.Set("")
	}
	v.rules.target.Set(q.Address())
	v.query.Set(q)
	v.message.Set("")
	v.rules.search.Set("")
	v.detail.Set(-1)
}

func (v *ruleView) form() {
	scroll("rule-form", func() {
		ui.Text("目标与端口").Style(kit.TextSection)
		kit.TextField(v.rules.target, kit.WithFullWidth(), kit.WithInputSize(kit.SizeLG), kit.WithAriaLabel("推演目标"), kit.WithKey("rules-query"),
			kit.WithPlaceholder("域名或 IP，可带端口"), kit.WithOnSubmit(v.run))
		tabs(v.rules.network, "传输协议", "TCP", "UDP", "未知")
		v.expectationPicker(v.expectation)
		ui.Row().Style(row).Children(func() {
			button("规则推演", "rules-run", kit.ButtonPrimary, v.run, kit.WithStyle(flex))
			v.fav.saveButton(func() policy.Query { q, _ := v.draft(); return q }, v.expectation)
		})
		ui.Show(func() bool { return v.message.Get() != "" }, func() { ui.Text(v.message).Style(note, s.TextColor(kit.Tokens.Danger)) })
		v.fav.status()
		v.history()
		ui.DynamicOn(v.result.Get, func(d *prediction) {
			if d == nil {
				ui.Text(func() string {
					if v.query.Get().Address() != "" {
						return "条件变化后，请重新推演。"
					}
					return "按当前文件顺序判断，不发起网络请求。空白条件保留为未知。"
				}).Style(note)
				return
			}
			ui.Text("当前推演  ·  " + shortVersion(v.doc.Version)).Style(kit.TextTitle)
			notice(forecastText(d.Result))
			ui.Text(d.Result.Reason).Style(body)
			if d.Result.Certain {
				ui.Text(d.Reason).Style(note)
			}
			if len(d.Shadowed) > 0 {
				x := d.Shadowed[0]
				ui.Text(fmt.Sprintf("第 %d 行也符合，因顺序靠后被遮挡。共 %d 条非兜底规则被遮挡。", x.Line, len(d.Shadowed))).Style(note)
			}
			if d.Swap != nil {
				v.swapButton(d)
			}
			ui.Row().Style(row, s.Wrap(true)).Children(func() {
				if i := firstRelevant(d.Result); i >= 0 {
					button("查看匹配依据", "rules-basis", kit.ButtonSoftAccent, func() { v.detail.Set(i); v.rules.section.Set("规则表") })
				}
				if d.Result.Matched && v.opts.Locate != nil {
					button(fmt.Sprintf("定位第 %d 行", d.Result.Rule.Line), "rules-locate-match", kit.ButtonGhost, func() { v.locate(v.doc.Version, d.Result.Rule.Line) })
				}
			})
			ui.Text("本次仅推演分流，无法验证目标响应。").Style(note)
		})
	})
}

func forecastText(r policy.Result) string {
	if !r.Certain {
		if r.Candidate != nil {
			return fmt.Sprintf("待验证  ·  候选第 %d 行 → %s", r.Candidate.Line, r.Candidate.Target)
		}
		return "出口待验证"
	}
	if len(r.Path) > 0 {
		return strings.Join(r.Path, " → ")
	}
	return r.Target
}

func firstRelevant(r policy.Result) int {
	if r.Matched {
		return r.Rule.Index
	}
	for _, step := range r.Trace {
		if step.Status == policy.Unknown {
			return step.Index
		}
	}
	return -1
}
