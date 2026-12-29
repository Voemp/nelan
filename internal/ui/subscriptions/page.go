// Package subscriptions provides the native subscription workspace. The host
// owns approval and the runtime YAML. Mount Page inside a bounded flex region.
package subscriptions

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/store"
	sub "nelan/internal/subscription"
	"nelan/internal/ui/kit"
)

type Options struct {
	Dir     string
	Secrets store.Secrets
	// Current may read signals. It is called only in the UI context.
	Current func() []byte
	// Preview is invoked on the UI thread after explicit review. Keep source
	// unchanged and call subscription.Library.Complete(source, approved) after
	// approval, or Complete(source, nil) on cancellation.
	Preview func(source string, raw []byte)
}

type screen struct {
	kind, id string
	catalog  *sub.Catalog
	review   *review
}

type review struct {
	batch    *sub.Batch
	base     []byte
	opts     sub.PlanOptions
	proposal *sub.Proposal
}

type page struct {
	options       Options
	lib           sub.Library
	c             *ui.Context
	ctx           context.Context
	screen        *ui.Signal[screen]
	busy, problem *ui.Signal[string]
	dedupe        *ui.Signal[bool]
	selected      map[string]*ui.Signal[bool]
	compact       func() bool
	height        func() float32
	cancel        context.CancelFunc
}

var (
	flex = s.Of(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.MinWidth(0))
	bar  = s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(10), s.NoShrink(true))
	line = s.Of(s.SingleLine(true), s.MinWidth(0))
	fill = s.Of(s.Grow(1), s.MinWidth(0))
)

func Page(opts Options) {
	ctx, cancel := context.WithCancel(context.Background())
	ui.OnCleanup(cancel)
	p := &page{
		options: opts, lib: sub.Library{Dir: opts.Dir, Secrets: opts.Secrets},
		c: ui.Current(), ctx: ctx, screen: ui.NewSignal(screen{}),
		busy: ui.NewSignal(""), problem: ui.NewSignal(""), dedupe: ui.NewSignal(false),
		selected: make(map[string]*ui.Signal[bool]),
	}
	root := ui.Column().Key("subscriptions").Style(flex, s.Gap(14), s.Overflow(s.Clip))
	size := root.Size()
	p.compact = func() bool { return size.Get().Width < 660 }
	p.height = func() float32 { return size.Get().Height }
	root.Children(func() {
		ui.Show(func() bool { return p.problem.Get() != "" }, func() {
			ui.Row().Style(bar, s.Background(kit.Tokens.DangerSoft), s.Padding(8, 12), s.Radius(8)).Children(func() {
				kit.Icon(kit.IconAlert, 16, kit.Tokens.Danger)
				ui.Text(p.problem).Style(kit.TextBody, fill, s.TextColor(kit.Tokens.DangerText))
				p.button("重新载入", "sub-reload", kit.ButtonGhost, p.load)
			})
		})
		ui.Show(p.working, func() {
			ui.Row().Style(bar).Children(func() {
				kit.StatusBadgeLoading(p.busy, func() kit.StatusTone { return kit.ToneAccent }, p.working)
				ui.Show(func() bool { return p.busy.Get() == fetching }, func() {
					kit.Button("取消读取", kit.WithSize(kit.SizeSM), kit.WithOnClick(func() {
						if p.cancel != nil {
							p.cancel()
						}
					}))
				})
			})
		})
		ui.DynamicOn(p.screen.Get, func(view screen) {
			switch view.kind {
			case "sources":
				p.sources(view.catalog)
			case "editor":
				p.editor(view.catalog, view.id)
			case "history":
				p.history(view.catalog)
			case "review":
				p.review(view)
			case "policy":
				p.policy(view)
			}
		})
	})
	p.c.Post(func() {
		if p.ctx.Err() == nil {
			p.load()
		}
	})
}

const fetching = "正在读取所选订阅"

func (p *page) working() bool { return p.busy.Get() != "" }

func run[T any](p *page, label string, work func(context.Context) (T, error), done func(T)) {
	if p.busy.Peek() != "" || p.ctx.Err() != nil {
		return
	}
	p.problem.Set("")
	p.busy.Set(label)
	ctx, cancel := context.WithCancel(p.ctx)
	p.cancel = cancel
	go func() {
		result, err := work(ctx)
		if p.ctx.Err() != nil {
			cancel()
			return
		}
		p.c.Post(func() {
			defer cancel()
			if p.ctx.Err() != nil {
				return
			}
			p.cancel = nil
			p.busy.Set("")
			if ctx.Err() != nil || errors.Is(err, context.Canceled) {
				return
			}
			if err != nil {
				p.problem.Set(err.Error())
				return
			}
			done(result)
		})
	}()
}

func (p *page) show(view screen) {
	p.problem.Set("")
	p.screen.Set(view)
}

func (p *page) home(c *sub.Catalog) {
	next := make(map[string]*ui.Signal[bool], len(c.Sources))
	for _, src := range c.Sources {
		checked := p.selected[src.ID]
		if checked == nil {
			checked = ui.NewSignal(false)
		}
		next[src.ID] = checked
	}
	p.selected = next
	kind := "sources"
	if len(c.Sources) == 0 {
		kind = "editor"
	}
	p.show(screen{kind: kind, catalog: c})
}

func (p *page) load() {
	run(p, "正在读取来源", func(context.Context) (*sub.Catalog, error) { return p.lib.Load() }, p.home)
}

func (p *page) current() []byte {
	if p.options.Current == nil {
		return nil
	}
	return bytes.Clone(p.options.Current())
}

// The host can finish its modal review while this page remains mounted.
// Refresh its snapshot before a subsequent operation without discarding the
// user's current selection or treating a draft as an approval.
func (p *page) latest(c *sub.Catalog, next func(*sub.Catalog)) {
	if c.Pending == nil {
		next(c)
		return
	}
	run(p, "正在核对批准记录", func(context.Context) (*sub.Catalog, error) { return p.lib.Load() }, func(fresh *sub.Catalog) {
		p.home(fresh)
		if !reflect.DeepEqual(c.Sources, fresh.Sources) {
			p.problem.Set(sub.ErrRevision.Error())
			return
		}
		next(fresh)
	})
}

func (p *page) prepare(c *sub.Catalog, sources []sub.Source) {
	if p.options.Current == nil {
		p.problem.Set("未连接当前配置，无法生成候选")
		return
	}
	base := p.current()
	opts := sub.PlanOptions{Deduplicate: p.dedupe.Peek()}
	run(p, fetching, func(ctx context.Context) (*sub.Batch, error) {
		return sub.Prepare(ctx, sources, nil)
	}, func(b *sub.Batch) {
		v := screen{kind: "review", catalog: c, review: &review{batch: b, base: base, opts: opts}}
		p.show(v)
		p.plan(v, opts)
	})
}

func (p *page) plan(view screen, opts sub.PlanOptions) {
	d := *view.review
	d.opts = opts
	run(p, "正在检查节点与引用", func(ctx context.Context) (*sub.Proposal, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return d.batch.Plan(d.base, view.catalog.Links, opts)
	}, func(proposal *sub.Proposal) {
		d.proposal = proposal
		view.kind, view.review = "review", &d
		p.show(view)
	})
}

func (p *page) submit(v screen) {
	d := v.review
	if p.options.Preview == nil {
		p.problem.Set("未连接主工作区的审批入口")
		return
	}
	if !bytes.Equal(p.current(), d.base) {
		p.problem.Set("配置已变化，请重新计算候选")
		return
	}
	type staged struct {
		catalog *sub.Catalog
		stop    func() bool
	}
	run(p, "正在登记候选来源", func(ctx context.Context) (staged, error) {
		if err := ctx.Err(); err != nil {
			return staged{}, err
		}
		c, err := p.lib.Stage(v.catalog.Revision, d.batch, d.proposal)
		if err != nil {
			return staged{}, err
		}
		// A vault write can outlive the page. Until the UI receives it,
		// nobody else has the source token needed to withdraw this stage.
		source := c.Pending.Source
		stop := context.AfterFunc(ctx, func() { _ = p.lib.Complete(source, nil) })
		return staged{c, stop}, nil
	}, func(result staged) {
		result.stop()
		c := result.catalog
		if !bytes.Equal(p.current(), d.base) {
			// The host may change the current document during a vault write.
			run(p, "正在撤回过期候选", func(context.Context) (*sub.Catalog, error) {
				if err := p.lib.Complete(c.Pending.Source, nil); err != nil {
					return nil, err
				}
				return p.lib.Load()
			}, func(c *sub.Catalog) {
				v.catalog = c
				p.show(v)
				p.problem.Set("配置已变化，请重新计算候选")
			})
			return
		}
		p.home(c)
		p.options.Preview(c.Pending.Source, bytes.Clone(d.proposal.Raw))
	})
}

func (p *page) button(title, key string, variant kit.ButtonVariant, click func()) ui.Element {
	return kit.Button(title, kit.WithKey(key), kit.WithVariant(variant), kit.WithSize(kit.SizeSM), kit.WithDisabled(p.working), kit.WithOnClick(click))
}

func (p *page) header(title string, back func(), actions func()) {
	ui.Row().Style(bar).Children(func() {
		if back != nil {
			p.button("返回", "sub-back", kit.ButtonGhost, back)
		}
		ui.Text(title).Style(kit.TextTitle, fill, line)
		if actions != nil {
			actions()
		}
	})
}

func sourceName(c *sub.Catalog, id string) string {
	for _, src := range c.Sources {
		if src.ID == id {
			return src.Name
		}
	}
	return "本地"
}

func display(name string) string {
	if strings.Contains(name, "://") {
		return "含链接的节点（已隐藏）"
	}
	return name
}

func (p *page) sources(c *sub.Catalog) {
	selected := p.selected
	edit := func(id string) {
		p.latest(c, func(fresh *sub.Catalog) { p.show(screen{kind: "editor", catalog: fresh, id: id}) })
	}
	prepare := func(sources []sub.Source) {
		p.latest(c, func(fresh *sub.Catalog) { p.prepare(fresh, sources) })
	}
	p.header("订阅来源", nil, func() {
		if c.Pending != nil {
			kit.IconButton(kit.IconRefresh, "刷新批准记录", kit.WithKey("sub-refresh-approval"), kit.WithVariant(kit.ButtonGhost), kit.WithSize(kit.SizeSM), kit.WithDisabled(p.working), kit.WithOnClick(p.load))
		}
		p.button("处理历史", "sub-history", kit.ButtonSecondary, func() {
			run(p, "正在读取历史", func(context.Context) (*sub.Catalog, error) { return p.lib.Load() }, func(fresh *sub.Catalog) { p.show(screen{kind: "history", catalog: fresh}) })
		})
		kit.Button("添加订阅", kit.WithKey("sub-add"), kit.WithIcon(kit.IconPlus), kit.WithVariant(kit.ButtonPrimary), kit.WithSize(kit.SizeSM), kit.WithDisabled(p.working), kit.WithOnClick(func() { edit("") }))
	})
	count := func() int {
		n := 0
		for _, src := range c.Sources {
			if selected[src.ID].Get() {
				n++
			}
		}
		return n
	}
	ui.Row().Style(bar).Children(func() {
		kit.Button(func() string {
			if count() == len(c.Sources) {
				return "取消全选"
			}
			return "全选"
		},
			kit.WithKey("sub-all"), kit.WithVariant(kit.ButtonGhost), kit.WithSize(kit.SizeSM), kit.WithDisabled(p.working), kit.WithOnClick(func() {
				all := ui.Untrack(count) != len(c.Sources)
				for _, src := range c.Sources {
					selected[src.ID].Set(all)
				}
			}))
		ui.Text(func() string { return fmt.Sprintf("已选 %d / %d", count(), len(c.Sources)) }).Style(kit.TextMuted, fill, line)
		kit.Checkbox(p.dedupe, "跨源去重", "sub-dedupe")
		kit.Button("预览所选", kit.WithVariant(kit.ButtonSoftAccent), kit.WithKey("sub-aggregate"), kit.WithSize(kit.SizeSM),
			kit.WithDisabled(func() bool { return p.working() || count() == 0 }), kit.WithOnClick(func() {
				var sources []sub.Source
				for _, src := range c.Sources {
					if selected[src.ID].Peek() {
						sources = append(sources, src)
					}
				}
				prepare(sources)
			}))
	})
	ui.Divider()
	list := ui.List(func() []sub.Source { return c.Sources }, func(src sub.Source) string { return src.ID }, func(src sub.Source, _ ui.ListRow) {
		ui.Row().Style(bar, s.Padding(10, 2)).Children(func() {
			kit.Checkbox(selected[src.ID], "", "sub-choose-"+src.ID).Label("选择 " + src.Name)
			ui.Show(func() bool { return !p.compact() }, func() { kit.IconTile(kit.IconServer, kit.ToneAccent, 36) })
			ui.Column().Style(fill, s.Gap(4)).Children(func() {
				ui.Text(src.Name).Style(kit.TextSection, line)
				ui.Text(summary(c, src)).Style(kit.TextCaption, line)
			})
			if len(c.Sources) > 1 {
				i := slices.IndexFunc(c.Sources, func(v sub.Source) bool { return v.ID == src.ID })
				for _, delta := range []int{-1, 1} {
					if i+delta < 0 || i+delta >= len(c.Sources) {
						continue
					}
					label := "上移"
					if delta > 0 {
						label = "下移"
					}
					p.button(label, "sub-"+label+"-"+src.ID, kit.ButtonGhost, func() {
						p.latest(c, func(fresh *sub.Catalog) {
							run(p, "正在调整来源顺序", func(context.Context) (*sub.Catalog, error) {
								return p.lib.MoveSource(fresh.Revision, src.ID, delta)
							}, p.home)
						})
					})
				}
			}
			p.button("预览更新", "sub-preview-"+src.ID, kit.ButtonSecondary, func() { prepare([]sub.Source{src}) })
			kit.IconButton(kit.IconEdit, "编辑 "+src.Name, kit.WithKey("sub-edit-"+src.ID), kit.WithSize(kit.SizeSM), kit.WithVariant(kit.ButtonGhost), kit.WithDisabled(p.working), kit.WithOnClick(func() {
				edit(src.ID)
			}))
		})
	}).Style(flex, s.Padding(0)).Key("sub-sources").Label("订阅来源列表")
	if len(c.Links) > 0 {
		list.Style(s.MaxHeight(func() float32 { return min(float32(len(c.Sources))*74, max(74, p.height()*.40)) }))
		p.provenance(c, selected)
	}
	ui.Text("按列表顺序聚合。仅在你预览时读取来源，批准后才会写入当前配置。").Style(kit.TextCaption, s.NoShrink(true))
}

// Show the approved associations without fetching any subscription. These
// are historical positions, deliberately distinct from live or draft state.
func (p *page) provenance(c *sub.Catalog, selected map[string]*ui.Signal[bool]) {
	query := ui.NewSignal("")
	labels := make(map[string]string, len(c.Sources))
	for _, src := range c.Sources {
		labels[src.ID] = src.Name
	}
	filtered := ui.NewMemoFunc(func() []sub.Link {
		check := map[string]bool{}
		for id, sig := range selected {
			if sig.Get() {
				check[id] = true
			}
		}
		q := strings.ToLower(strings.TrimSpace(query.Get()))
		var out []sub.Link
		for _, link := range c.Links {
			if len(check) != 0 && !check[link.SourceID] {
				continue
			}
			if q != "" && !strings.Contains(strings.ToLower(display(link.Name)+" "+display(link.Remote)+" "+labels[link.SourceID]), q) {
				continue
			}
			out = append(out, link)
		}
		return out
	}, nil)
	ui.Divider()
	ui.Row().Style(bar).Children(func() {
		ui.Text("上次批准的节点").Style(kit.TextSection, line)
		ui.Text(func() string { return fmt.Sprintf("%d / %d", len(filtered.Get()), len(c.Links)) }).Style(kit.TextCaption, line)
		kit.TextField(query, kit.WithKey("sub-origin-filter"), kit.WithInputSize(kit.SizeSM), kit.WithAriaLabel("查找节点归属"), kit.WithPlaceholder("按名称、原名或来源查找"), kit.WithLeadingIcon(kit.IconSearch), kit.WithStyle(fill))
	})
	ui.Show(func() bool { return len(filtered.Get()) == 0 }, func() {
		ui.Text("所选来源中没有匹配的节点。").Style(kit.TextMuted)
	})
	ui.List(filtered, func(link sub.Link) string { return link.SourceID + "\x00" + link.Name }, func(link sub.Link, _ ui.ListRow) {
		ui.Row().Style(bar, s.Height(34), s.PaddingX(4)).Children(func() {
			pos := "—"
			if link.Position > 0 {
				pos = fmt.Sprint(link.Position)
			}
			ui.Text(pos).Style(kit.TextCaption, s.Width(38), s.FontFeatures("tnum"))
			ui.Text(display(link.Name)).Style(kit.TextBody, fill, line)
			if link.Name != link.Remote {
				ui.Text("原名 "+display(link.Remote)).Style(kit.TextCaption, fill, line)
			}
			ui.Text(labels[link.SourceID]).Style(kit.TextMuted, s.MaxWidth(148), line)
		})
	}).RowHeight(34).Style(flex, s.Padding(0)).Key("sub-origins").Label("已批准的节点归属")
}

func summary(c *sub.Catalog, src sub.Source) string {
	count := 0
	for _, link := range c.Links {
		if link.SourceID == src.ID {
			count++
		}
	}
	label := "粘贴内容"
	if src.URL != "" {
		label = "远程订阅"
	}
	label += fmt.Sprintf("  ·  已跟踪 %d 个节点", count)
	for _, r := range c.History {
		i := slices.IndexFunc(r.Reports, func(report sub.Report) bool { return report.ID == src.ID })
		if i < 0 {
			continue
		}
		label += "  ·  " + r.Time.Local().Format("01-02 15:04") + " " + r.Status
		u := r.Reports[i].Usage
		if u.Total > 0 {
			label += fmt.Sprintf("  ·  %.2f / %.2f GB", float64(u.Used)/1e9, float64(u.Total)/1e9)
		}
		break
	}
	return label
}

func (p *page) history(c *sub.Catalog) {
	p.header("处理历史", func() { p.home(c) }, nil)
	if len(c.History) == 0 {
		ui.Text("尚未送审。提交候选后，这里会显示来源版本、节点数量与批准状态。").Style(kit.TextMuted)
		return
	}
	ui.List(func() []sub.Record { return c.History }, func(r sub.Record) string { return r.Source }, func(r sub.Record, _ ui.ListRow) {
		ui.Column().Style(s.Width(s.Fill), s.Padding(8, 4), s.Gap(5)).Children(func() {
			ui.Row().Style(bar).Children(func() {
				tone := kit.ToneNeutral
				if r.Status == sub.Confirmed {
					tone = kit.ToneSuccess
				} else if r.Status == sub.Staged {
					tone = kit.ToneAccent
				}
				kit.StatusBadge(r.Status, tone)
				ui.Text(fmt.Sprintf("%s · %d 项变更", r.Mode, r.Changes)).Style(kit.TextSection, fill, line)
				ui.Text(r.Time.Local().Format("2006-01-02 15:04")).Style(kit.TextCaption)
			})
			for _, report := range r.Reports {
				ui.Text(fmt.Sprintf("%s   %s  ·  %d → %d 个节点  ·  版本 %.12s", report.Name, report.Format, report.Input, report.Output, report.Version)).Style(kit.TextMuted, line)
			}
		})
	}).Style(flex).Label("订阅处理历史")
}
