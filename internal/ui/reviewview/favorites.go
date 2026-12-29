package reviewview

import (
	"context"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"nelan/internal/client"
	"nelan/internal/policy"
	"nelan/internal/ui/kit"
)

type forecast struct {
	items         []finding
	highlight     *finding
	summary, note string
}

// Forecasts refer to the previous approved document and the entire candidate,
// even when the on-disk diff has another base. Do not read the live core,
// resolve addresses, assume a runtime group choice, or persist a prediction.
func compareFavorites(ctx context.Context, dir string, r *client.Review) forecast {
	if dir == "" {
		return forecast{note: "缺少收藏目录，无法核对目标。"}
	}
	favs, err := policy.LoadFavorites(dir)
	if err != nil {
		return forecast{summary: "收藏目标待核对", note: "收藏文件读取失败，未覆盖原文件。"}
	}
	if len(favs) == 0 {
		return forecast{note: "尚无收藏目标。可在规则页收藏目标并指定期望策略。"}
	}
	next, err := policy.Parse(r.Next.Raw)
	if err != nil {
		return forecast{summary: "收藏目标待核对", note: "无法推演候选规则，请在本机核对条件。"}
	}
	first := r.Before == nil
	before := next
	if !first && r.Before.Version != r.Next.Version {
		before, err = policy.Parse(r.Before.Raw)
		if err != nil {
			return forecast{summary: "收藏目标待核对", note: "无法推演原配置，不能判断策略是否变化。"}
		}
	}
	out := forecast{items: make([]finding, 0, len(favs))}
	changed, pending := 0, 0
	for i := 0; i < len(favs); i += 16 {
		if ctx.Err() != nil {
			return forecast{}
		}
		for _, impact := range policy.Compare(before, next, favs[i:min(i+16, len(favs))]) {
			if impact.Uncertain {
				pending++
			} else if impact.Changed {
				changed++
			}
			item := favoriteItem(impact, first)
			if out.highlight == nil && (impact.Changed || impact.PathChanged) {
				out.highlight = &item
			}
			out.items = append(out.items, item)
		}
	}
	out.summary = fmt.Sprintf("收藏 %d 个目标  ·  预计 %d 个更换策略，%d 个待验证", len(favs), changed, pending)
	if first {
		out.summary = fmt.Sprintf("首次配置  ·  推演 %d 个收藏目标，%d 个待验证", len(favs), pending)
	}
	return out
}

func favoriteItem(v policy.Impact, first bool) finding {
	q := v.Favorite.Query
	item := finding{title: strings.TrimSpace(publicText(q.Address(), "目标已遮蔽") + "  " + q.Network), tone: kit.ToneNeutral}
	previous := prediction(v.Before)
	switch {
	case first:
		item.badge, previous = "首次推演", "无原配置"
	case v.Uncertain:
		item.badge, item.tone = "待验证", kit.ToneWarning
	case v.Changed:
		item.badge, item.tone = "策略变化", kit.ToneAccent
	case v.PathChanged:
		item.badge, item.tone = "路径变化", kit.ToneAccent
	case v.RuleChanged:
		item.badge = "命中变化"
	default:
		item.badge = "策略相同"
	}
	if v.After.Certain && v.After.Matched {
		item.line = v.After.Rule.Line
	}
	state := "待验证"
	switch v.State {
	case policy.Satisfied:
		state = "符合期望"
	case policy.Different:
		state = "与期望不同"
		item.tone = kit.ToneWarning
	}
	item.detail = fmt.Sprintf("%s  →  %s\n期望 %s  ·  %s", previous, prediction(v.After), publicText(v.Favorite.Expected, "•••"), state)
	return item
}

func prediction(r policy.Result) string {
	if !r.Certain {
		// Some policy reasons embed names of private rule providers. Never
		// echo them or a speculative candidate as the selected strategy.
		why := r.Reason
		switch {
		case strings.Contains(why, "缺少规则集 "):
			why = "缺少规则集的运行时内容"
		case strings.Contains(why, "需确认策略组 "):
			why = "缺少策略组的当前选择"
		case strings.Contains(why, "找不到策略定义 "):
			why = "缺少策略定义"
		case strings.Contains(why, "需要内核判断 "):
			why = "需由内核判断条件"
		}
		return "待验证（" + publicText(why, "条件不足") + "）"
	}
	label := publicText(r.Target, "•••")
	if len(r.Path) > 1 {
		for _, step := range r.Path[1:min(5, len(r.Path))] {
			label += " › " + publicText(step, "•••")
		}
		if len(r.Path) > 5 {
			label += " › …"
		}
	}
	label = clipped(label, 160)
	if r.Matched {
		label += fmt.Sprintf("（第 %d 条）", r.Rule.Index+1)
	}
	return label
}

func (v *view) favoritesList() {
	f := v.forecast
	if len(f.items) == 0 {
		empty("暂无比对结果", f.note)
		return
	}
	ui.Text("按同一组收藏条件推演新连接。实际节点、网络可达性仍需验证。").Style(kit.TextMuted)
	v.findings(f.items, "收藏目标影响预测")
}
