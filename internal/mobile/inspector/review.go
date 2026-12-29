package inspector

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/policy"
	"nelan/internal/profile"
	"nelan/internal/ui/kit"
)

// A change is bound to a single ruleView and its document. No candidate,
// including an automatically suggested exchange, is applied here.
type change struct {
	request
	source   string
	from, to int
	swap     bool
	saved    []policy.Favorite
}

type comparison struct {
	raw           []byte
	before, after string
	impacts       []policy.Impact
	warning       string
}

func (v *ruleView) swapButton(d *prediction) {
	button("生成最小修正", "rules-swap", kit.ButtonSoftAccent, func() {
		if v.result.Peek() == d && d.Swap != nil {
			v.beginChange(d.Swap.First, d.Swap.Second, true)
		}
	}, kit.WithDisabled(func() bool { return v.fav.busy.Get() || v.opts.Preview == nil }), kit.WithFullWidth())
}

func (v *ruleView) beginChange(from, to int, swap bool) {
	if v.opts.Preview == nil || v.fav.busy.Peek() || from < 0 || from >= len(v.p.Rules) || to < 0 || to >= len(v.p.Rules) {
		return
	}
	k := request{choices: maps.Clone(ui.Untrack(v.opts.Choices))}
	if d := v.result.Peek(); d != nil {
		if swap && !maps.Equal(k.choices, d.choices) {
			return
		}
		k.query, k.expected = d.query, d.expected
	} else if swap {
		return
	}
	source := fmt.Sprintf("移动第 %d 条规则到第 %d 条", from+1, to+1)
	if swap {
		source = fmt.Sprintf("最小修正 · 对调第 %d、%d 条规则", from+1, to+1)
	}
	v.edit.Set(&change{k, source, from, to, swap, slices.Clone(v.fav.items.Peek())})
}

func compare(ctx context.Context, p *policy.Policy, c *change) *comparison {
	out := &comparison{}
	var err error
	if c.swap {
		out.raw, err = p.Swap(c.from, c.to)
	} else {
		out.raw, err = p.Move(c.from, c.to)
	}
	if err != nil {
		out.warning = "无法安全调整这段 YAML，请在编辑器中核对原文。"
		return out
	}
	if ctx.Err() != nil {
		return nil
	}
	after, err := policy.Parse(out.raw)
	if err != nil {
		out.warning = "候选无法推演，已保留原配置。"
		return out
	}
	if _, err := profile.Parse(out.raw); err != nil {
		out.warning = "候选校验未通过，已保留原配置。"
		return out
	}
	if c.query.Address() != "" {
		old := p.MatchWith(c.query, c.choices)
		next := after.MatchWith(c.query, c.choices)
		out.before, out.after = forecastText(old), forecastText(next)
		if c.swap && next.Expectation(c.expected) != policy.Satisfied {
			out.warning = "无法确认对调后符合预期，请重新推演。"
			return out
		}
	}
	// Evaluate favorites individually to honor navigation cancellation on
	// large documents instead of continuing to compare an obsolete proposal.
	for i := range c.saved {
		if ctx.Err() != nil {
			return nil
		}
		out.impacts = append(out.impacts, policy.CompareWith(p, after, c.saved[i:i+1], c.choices)[0])
	}
	return out
}

func (v *ruleView) review(c *change) {
	showList := ui.NewSignal(false)
	closeReview := func() { v.edit.Set(nil) }
	result := ui.NewAsync[struct{}](nil, func(ctx context.Context, _ struct{}) (*comparison, error) {
		return compare(ctx, v.p, c), nil
	})
	ui.Row().Style(row).Children(func() {
		button("返回", "review-back", kit.ButtonGhost, func() {
			if showList.Peek() {
				showList.Set(false)
				return
			}
			closeReview()
		})
		ui.Text("候选影响").Style(kit.TextTitle, flex)
	})
	ui.Loading(func() { ui.Text("正在比较规则与收藏…").Style(note) }, func() {
		ui.DynamicOn(result.Get, func(out *comparison) {
			if out == nil {
				return
			}
			if out.warning != "" {
				notice(out.warning)
				return
			}
			stale := func() bool {
				d := v.opts.Current()
				return d == nil || d.Version != v.doc.Version || !maps.Equal(c.choices, v.opts.Choices()) || !slices.Equal(c.saved, v.fav.items.Get())
			}
			ui.Show(stale, func() {
				notice("配置、选路或收藏已变化，请返回重新生成候选。")
			}, func() {
				ui.Show(showList, func() {
					impactList(out.impacts)
				}, func() {
					scroll("review-summary", func() {
						ui.Text(c.source).Style(heading)
						ui.Text(fmt.Sprintf("基于 %s  ·  第 %d、%d 行", shortVersion(v.doc.Version), v.p.Rules[c.from].Line, v.p.Rules[c.to].Line)).Style(note)
						if out.before != "" {
							field("推演目标", func() string { return c.query.Address() })
							field("当前路径", func() string { return out.before })
							field("候选路径", func() string { return out.after })
						}
						ui.Divider()
						switch {
						case v.fav.failed.Peek():
							ui.Text("收藏无法读取，本次未比较收藏影响。").Style(note)
						case len(out.impacts) > 0:
							changed, pending := 0, 0
							for _, impact := range out.impacts {
								if impact.Uncertain {
									pending++
								} else if impact.Changed || impact.PathChanged {
									changed++
								}
							}
							ui.Text(fmt.Sprintf("%d 个收藏中，%d 个预计改变路径，%d 个待验证。", len(out.impacts), changed, pending)).Style(body)
							button("查看收藏对照", "review-impacts", kit.ButtonSoftAccent, func() { showList.Set(true) })
						default:
							ui.Text("暂无可对照的收藏目标。").Style(note)
						}
						ui.Text("仅比较分流，不发起访问。预览后仍需确认才会应用。").Style(note)
					})
					button("预览修正", "review-preview", kit.ButtonPrimary, func() {
						if v.edit.Peek() != c || ui.Untrack(stale) {
							return
						}
						closeReview()
						v.opts.Preview(c.source, bytes.Clone(out.raw))
					}, kit.WithFullWidth())
				})
			})
		})
	})
}

func impactList(items []policy.Impact) {
	ui.List(items, func(i policy.Impact) policy.Query { return i.Favorite.Query }, func(i policy.Impact, _ ui.ListRow) {
		ui.Column().Style(s.Width(s.Fill), s.Gap(4), s.PaddingX(6), s.Height(76), s.Justify(s.Center)).Children(func() {
			q := i.Favorite.Query
			ui.Text(join(q.Address(), q.Network, q.Process)).Style(kit.TextSection, line, s.Width(s.Fill))
			ui.Text("当前  "+forecastText(i.Before)).Style(note, line)
			ui.Text("候选  "+forecastText(i.After)+"  ·  预期 "+i.Favorite.Expected).Style(note, line, s.TextColor(kit.Tokens.AccentFg))
		})
	}).RowHeight(76).RowStyle(s.Padding(0)).Style(fill, s.Padding(0)).Label("收藏前后推演")
}
