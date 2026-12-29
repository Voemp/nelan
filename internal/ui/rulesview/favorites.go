package rulesview

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/policy"
	"nelan/internal/ui/kit"
)

func (v *view) saveFavorite() {
	q, err := v.form.read()
	if err != nil {
		v.notice.Set(err.Error())
		return
	}
	f := policy.Favorite{Query: q, Expected: v.form.expected.Peek()}
	next, err := policy.WithFavorite(v.favs.Peek(), f)
	if err != nil {
		v.notice.Set(err.Error())
		return
	}
	v.form.applied.Set(q)
	v.persist(next, "已收藏 "+q.Address()+" → "+f.Expected)
}

func (v *view) forget(q policy.Query) {
	items := v.favs.Peek()
	for i, f := range items {
		if f.Query == q {
			v.persist(slices.Delete(slices.Clone(items), i, i+1), "已移除收藏目标")
			return
		}
	}
}

func (v *view) persist(next []policy.Favorite, message string) {
	if v.favoriteErr != nil {
		return
	}
	dir := v.opts.Dir
	apply := func() {
		v.favs.Set(next)
		v.impacts.Set(nil)
		v.notice.Set(message)
	}
	if dir == "" {
		v.memory = next
		message += " · 仅本次页面有效"
		apply()
		return
	}
	v.work(func() (func(), error) { return apply, policy.SaveFavorites(dir, next) })
}

func impactSummary(items []policy.Impact) string {
	changed, unknown := 0, 0
	for _, v := range items {
		if v.Uncertain {
			unknown++
		} else if v.Changed {
			changed++
		}
	}
	return fmt.Sprintf("候选影响  ·  %d 个收藏目标中，%d 个预计更换策略，%d 个待验证。可在收藏中查看", len(items), changed, unknown)
}

type favoriteRow struct {
	f      policy.Favorite
	detail string
	state  policy.Expectation
}

func favoriteRows(results []policy.Impact, preview bool) []favoriteRow {
	rows := make([]favoriteRow, 0, len(results))
	for _, r := range results {
		label := func(v policy.Result) string {
			if !v.Certain {
				return "待验证"
			}
			if !v.Matched {
				return v.Target
			}
			return fmt.Sprintf("%s（第 %d 条）", v.Target, v.Rule.Index+1)
		}
		detail := "当前 " + label(r.Before)
		if preview {
			detail += "  →  候选 " + label(r.After)
		}
		rows = append(rows, favoriteRow{r.Favorite, detail, r.State})
	}
	return rows
}

func (v *view) favoriteTable() {
	if v.favoriteErr != nil {
		ui.Text("收藏读取失败，原文件已保留。请检查后重新读取。").Style(kit.TextMuted, style.TextColor(kit.Tokens.Warning))
		return
	}
	type input struct {
		favs    []policy.Favorite
		impacts []policy.Impact
	}
	items := ui.NewAsyncFunc(func() input { return input{v.favs.Get(), v.impacts.Get()} }, func(_ context.Context, in input) ([]favoriteRow, error) {
		if len(in.impacts) > 0 {
			return favoriteRows(in.impacts, true), nil
		}
		return favoriteRows(policy.CompareWith(v.p, v.p, in.favs, v.choices), false), nil
	}, nil)
	ui.Column().Style(fill, style.Gap(6)).Children(func() {
		ui.Text(func() string {
			if v := v.impacts.Get(); len(v) > 0 {
				return impactSummary(v)
			}
			return "按相同的目标、协议和附加条件对照期望。选择“推演”可载入已收藏的条件。"
		}).Style(kit.TextMuted)
		filtered := ui.NewMemoFunc(func() []favoriteRow {
			q := strings.ToLower(strings.TrimSpace(v.search.Get()))
			all := items.Get()
			if q == "" {
				return all
			}
			var out []favoriteRow
			for _, row := range all {
				f := row.f
				if strings.Contains(strings.ToLower(f.Query.Address()+" "+f.Query.Network+" "+f.Query.Process+" "+f.Expected+" "+row.detail), q) {
					out = append(out, row)
				}
			}
			return out
		}, slices.Equal[[]favoriteRow])
		list := ui.List(filtered, func(item favoriteRow) policy.Query { return item.f.Query }, func(item favoriteRow, _ ui.ListRow) {
			f := item.f
			ui.Row().Style(row, style.Height(58), style.PaddingX(8)).Children(func() {
				ui.Column().Style(flex, style.Gap(3)).Children(func() {
					ui.Text(strings.TrimSpace(f.Query.Address()+"  "+f.Query.Network+"  "+f.Query.Process)+"  ·  期望 "+f.Expected).Style(kit.TextSection, line)
					ui.Text(item.detail).Style(caption)
				})
				switch item.state {
				case policy.Satisfied:
					ui.Text("符合期望").Style(caption, style.TextColor(kit.Tokens.Success))
				case policy.Different:
					ui.Text("与期望不同").Style(caption, style.TextColor(kit.Tokens.Warning))
				default:
					ui.Text("待验证").Style(caption)
				}
				button("推演", "rules-use-"+f.Query.Address(), kit.ButtonSoftAccent, func() {
					v.form.use(f.Query)
					v.form.expected.Set(f.Expected)
					v.run()
				})
				kit.IconButton(kit.IconTrash, "移除收藏 "+f.Query.Address(), kit.WithSize(kit.SizeSM),
					kit.WithDisabled(v.busy), kit.WithOnClick(func() { v.forget(f.Query) }))
			})
		}).RowHeight(58)
		list.Style(fill).Key("rules-favorites").Label("收藏目标与期望")
		list.Children(func() {
			ui.Text(func() string {
				if len(v.favs.Get()) == 0 {
					return "输入目标并选择期望策略，再点击“收藏目标”"
				}
				return "未找到匹配的收藏目标"
			}).Style(kit.TextMuted, style.Padding(16))
		})
	})
}
