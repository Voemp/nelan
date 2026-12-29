package reviewview

import (
	"context"
	"fmt"
	"slices"
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/client"
	"nelan/internal/ui/kit"
)

// Options binds one immutable Review. Remount Page when a new review arrives.
// Busy may read a host signal. Actions run on the UI thread. Partial requests
// another preview, never an apply. Locate addresses a one-based line in Next.
type Options struct {
	Review            *client.Review
	Dir               string
	Busy              func() bool
	Cancel            func()
	Apply             func()
	Partial           func(ids []int)
	Locate            func(line int)
	RemoveControllers func()
	Edit              func()
}

type view struct {
	Options
	size      ui.Reader[ui.Size]
	all       *ui.Signal[bool]
	marks     *ui.Set[int]
	cursor    *ui.Signal[diffRow]
	scroll    *ui.ScrollState
	positions map[string]*ui.ScrollState
	*report
}

// Page is a preview only. No file writes, port probes, or core operations are
// performed here. The host must recheck the live and disk versions on apply.
func Page(o Options) {
	root := ui.Column().Style(fill, s.Gap(10), s.Overflow(s.Clip)).Key("review-page").Label("配置审阅")
	v := &view{Options: o, size: root.Size(), marks: ui.NewSet[int](), all: ui.NewSignal(false),
		cursor: ui.NewSignal(diffRow{-1, -1}), scroll: ui.NewScrollState(), positions: make(map[string]*ui.ScrollState)}
	root.Children(func() {
		if !consistent(o.Review) {
			empty("无法确认预览版本", "缺少配置或差异与版本不一致，请返回后重新预览。")
			v.cancel()
			return
		}
		v.header()
		// The source is immutable for this mount. MyGo cancels the job on
		// cleanup and posts only a live owner's result to the UI thread.
		data := ui.NewAsync[struct{}](nil, func(ctx context.Context, _ struct{}) (*report, error) {
			d := prepare(ctx, o.Review)
			if ctx.Err() == nil && d != nil {
				d.forecast = compareFavorites(ctx, o.Dir, o.Review)
				// Each immutable list can contain repeated findings. Assign
				// keys off the UI thread once, before handing it to the view.
				for _, entries := range [][]finding{d.order, d.checks, d.forecast.items} {
					for i := range entries {
						entries[i].id = i + 1
					}
				}
			}
			return d, nil
		})
		ui.Loading(func() {
			empty("正在整理差异…", "原配置保持不变。")
			v.cancel()
		}, func() {
			ui.DynamicOn(data.Get, func(d *report) {
				v.report = d
				v.body()
				ui.Divider()
				v.footer()
			})
		})
	})
}

func consistent(r *client.Review) bool {
	if r == nil || r.Next == nil || r.File == nil || r.Diff == nil || r.Next.Version == "" ||
		r.Diff.Version != r.Next.Version || r.File.Version != r.Next.Version {
		return false
	}
	base := client.Version(r.Before)
	if !r.External && base != r.File.BaseVersion {
		return false
	}
	// An externally modified file can itself be the candidate. In that
	// case the displayed diff uses the previous approved snapshot.
	return r.Diff.BaseVersion == r.File.BaseVersion ||
		r.External && r.Diff.BaseVersion == base && r.File.BaseVersion == r.File.Version
}

func (v *view) busy() bool { return v.Busy != nil && v.Busy() }

func (v *view) cancel() {
	button("取消", "review-cancel", kit.ButtonSecondary, v.Cancel,
		kit.WithDisabled(func() bool { return v.busy() || v.Cancel == nil }))
}

func (v *view) header() {
	r := v.Review
	ui.Row().Style(row).Children(func() {
		ui.Text("配置审阅").Style(kit.TextTitle, s.NoShrink(true))
		source := publicText(r.Source, "来源未知")
		ui.Text("来源  "+source).Style(kit.TextBody, flex, line).TooltipTruncated()
		if len(r.Blockers) > 0 {
			kit.Badge(fmt.Sprintf("%d 项阻断", len(r.Blockers)), kit.ToneDanger)
		} else if len(r.Warnings) > 0 {
			kit.Badge(fmt.Sprintf("%d 条提醒", len(r.Warnings)), kit.ToneWarning)
		} else {
			kit.Badge("待确认", kit.ToneAccent)
		}
		if v.Edit != nil {
			button("编辑", "review-edit", kit.ButtonSecondary, v.Edit, kit.WithDisabled(v.busy), kit.WithIcon(kit.IconEdit))
		}
	})
	start := "原版本 " + shortVersion(r.Diff.BaseVersion)
	if r.Diff.BaseVersion == "" {
		start = "无原配置"
	}
	if r.External {
		start = fmt.Sprintf("上次启用 %s  ·  磁盘 %s", shortVersion(client.Version(r.Before)), shortVersion(r.File.BaseVersion))
	}
	ui.Text(start+"  →  候选 "+shortVersion(r.Next.Version)).Style(kit.TextMuted, s.FontFeatures("tnum"), s.NoShrink(true))
}

func (v *view) body() {
	if v.forecast.summary != "" {
		ui.Text(v.forecast.summary).Style(kit.TextMuted, s.NoShrink(true), s.TextColor(kit.Tokens.AccentFg))
	}
	narrow := ui.NewMemo(func() bool { return v.size.Get().Width < 820 })
	ui.Show(narrow, func() {
		v.inspector(true)
	}, func() {
		ui.Row().Style(fill, s.Align(s.Stretch), s.Gap(12)).Children(func() {
			ui.Column().Style(flex, s.Width(0), s.MinHeight(0), s.Gap(8)).Children(v.diff)
			ui.Box().Style(s.Width(1), s.Background(kit.Tokens.Border))
			ui.Column().Style(s.Width(func() float32 { return min(450, v.size.Get().Width*0.41) }),
				s.NoShrink(true), s.MinHeight(0), s.Gap(8)).Children(func() { v.inspector(false) })
		})
	})
}

func (v *view) inspector(compact bool) {
	first := "checks"
	if compact && len(v.Review.Blockers) == 0 {
		first = "diff"
	}
	tab := ui.NewSignal(first)
	kit.Tabs(tab, func() []kit.TabItem {
		var tabs []kit.TabItem
		if compact {
			tabs = append(tabs, kit.TabItem{ID: "diff", Label: "差异", Badge: strconv.Itoa(len(v.Review.Diff.Hunks))})
		}
		return append(tabs, kit.TabItem{ID: "checks", Label: "影响与预检"},
			kit.TabItem{ID: "order", Label: "顺序与引用"}, kit.TabItem{ID: "favorites", Label: "收藏目标"})
	}, kit.WithTabSize(kit.SizeSM), kit.WithAriaLabel("审阅详情"))
	ui.DynamicOn(tab.Get, func(name string) {
		switch name {
		case "diff":
			v.diff()
		case "checks":
			v.checksList()
		case "order":
			v.findings(v.order, "配置顺序与引用关系")
		case "favorites":
			v.favoritesList()
		}
	})
}

func (v *view) canPick() bool {
	return v.Partial != nil && len(v.Review.Diff.Hunks) > 1
}

func (v *view) partial() bool {
	n := v.selectedCount()
	return v.canPick() && n > 0 && n < len(v.Review.Diff.Hunks)
}

// A check mark is an exception to the current bulk choice. Selecting every
// hunk does not have to allocate or notify one signal per offscreen item.
func (v *view) selectedCount() int {
	if v.all.Get() {
		return len(v.Review.Diff.Hunks) - v.marks.Len()
	}
	return v.marks.Len()
}

func (v *view) selectedIDs() []int {
	if !v.all.Peek() {
		ids := v.marks.PeekKeys()
		slices.Sort(ids)
		return ids
	}
	hunks := v.Review.Diff.Hunks
	ids := make([]int, 0, len(hunks)-v.marks.PeekLen())
	for _, h := range hunks {
		if !v.marks.PeekHas(h.ID) {
			ids = append(ids, h.ID)
		}
	}
	return ids
}

func (v *view) footer() {
	ui.Row().Style(row).Children(func() {
		v.cancel()
		ui.Text(func() string {
			if v.busy() {
				return "正在处理，请稍候…"
			}
			if v.partial() {
				return fmt.Sprintf("已选 %d 项。当前影响按全部变更推演，请重新预览。", v.selectedCount())
			}
			if len(v.Review.Blockers) != 0 {
				return "请先处理阻断项。"
			}
			return "确认后校验并应用。失败时尝试恢复原文件和运行状态。"
		}).Style(kit.TextCaption, flex, s.MaxLines(3)).TooltipTruncated()
		ui.Show(v.partial, func() {
			button("预览所选", "review-partial", kit.ButtonPrimary, func() {
				ids := v.selectedIDs()
				if !v.busy() && len(ids) > 0 && len(ids) < len(v.Review.Diff.Hunks) {
					v.Partial(ids)
				}
			}, kit.WithDisabled(v.busy))
		}, func() {
			label := "确认应用全部"
			if v.Review.Source == "回退配置" {
				label = "确认回退"
			} else if len(v.Review.Diff.Hunks) == 0 {
				label = "确认重新加载"
			}
			button(label, "review-apply", kit.ButtonPrimary, v.Apply, kit.WithDisabled(func() bool {
				return v.busy() || v.Apply == nil || len(v.Review.Blockers) > 0
			}))
		})
	})
}
