// Package rulesview renders the bounded native rules workspace. It submits
// candidates to the host. The only local writes are explicit favorites.
package rulesview

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/policy"
	"nelan/internal/ui/kit"
)

// History is a record supplied by the host, not a prediction. Rule is the
// original YAML scalar. A historical Line is never used as a current location.
type History struct {
	Query   policy.Query
	Version string
	Rule    string
	Line    int
	Target  string
}

// Current and Choices may read host signals. Non-reactive hosts can remount
// Page or use its refresh button. All callbacks run on the UI thread.
// Connections receives the rule's original scalar, Locate a one-based line.
// Leaving Dir empty keeps explicit favorites in memory for the page lifetime.
type Options struct {
	Dir         string
	Current     func() []byte
	Preview     func(source string, raw []byte)
	Locate      func(line int)
	Connections func(rule string)
	Upstream    func()
	Group       func(name string)
	Choices     func() map[string]string

	Query     policy.Query
	Expected  string
	FocusRule string
	History   *History
}

type source struct {
	raw     []byte
	choices map[string]string
	refresh int
}

type snapshot struct {
	source
	p           *policy.Policy
	err         error
	favorites   []policy.Favorite
	favoriteErr error
}

type page struct {
	opts        Options
	form        *form
	reload      *ui.Signal[int]
	size        ui.Reader[ui.Size]
	search, tab *ui.Signal[string]
	focus       string
	memory      []policy.Favorite
}

type view struct {
	*page
	*snapshot
	c        *ui.Context
	ctx      context.Context
	narrow   *ui.Memo[bool]
	selected *ui.Signal[int]
	rows     *ui.Memo[[]int]
	list     *ui.ListElement[int, int]
	favs     *ui.Signal[[]policy.Favorite]
	notice   *ui.Signal[string]
	busy     *ui.Signal[bool]
	edit     *ui.Signal[editRequest]
	analysis *ui.Async[*prediction]
	impacts  *ui.Signal[[]policy.Impact]
}

var (
	fill    = style.Of(style.Width(style.Fill), style.Grow(1), style.MinHeight(0), style.MinWidth(0))
	row     = style.Of(style.Width(style.Fill), style.Align(style.Center), style.Gap(8), style.NoShrink(true))
	flex    = style.Of(style.Grow(1), style.MinWidth(0))
	line    = style.Of(style.SingleLine(true), style.Overflow(style.Clip))
	caption = style.Of(kit.TextCaption, line)
	number  = style.Of(kit.TextCaption, line, style.FontFeatures("tnum"))
)

// Page must be mounted in a height-bounded flex parent, outside ScrollView.
func Page(opts Options) {
	if opts.History != nil {
		h := *opts.History
		opts.History = &h
		if opts.Query == (policy.Query{}) {
			opts.Query = h.Query
		}
	}
	root := ui.Column().Style(fill, style.Gap(10), style.Overflow(style.Clip)).Key("rules-page").Label("规则工作区")
	p := &page{opts: opts, form: newForm(opts), size: root.Size(), reload: ui.NewSignal(0), search: ui.NewSignal(""), tab: ui.NewSignal("rules"), focus: opts.FocusRule}
	root.Children(func() {
		// NewAsyncFunc cancels obsolete work and posts the result back to
		// this owner. The background job only sees immutable snapshots.
		data := ui.NewAsyncFunc(func() source {
			s := source{refresh: p.reload.Get()}
			if opts.Current != nil {
				s.raw = bytes.Clone(opts.Current())
			}
			if opts.Choices != nil {
				s.choices = maps.Clone(opts.Choices())
			}
			return s
		}, func(ctx context.Context, s source) (*snapshot, error) {
			d := &snapshot{source: s}
			d.p, d.err = policy.Parse(s.raw)
			if ctx.Err() == nil && d.err == nil {
				d.favorites, d.favoriteErr = policy.LoadFavorites(opts.Dir)
			}
			return d, nil
		}, func(a, b source) bool {
			return a.refresh == b.refresh && bytes.Equal(a.raw, b.raw) && maps.Equal(a.choices, b.choices)
		})
		ui.Loading(func() { ui.Text("正在读取规则…").Style(kit.TextMuted) }, func() {
			ui.DynamicOn(data.Get, func(d *snapshot) {
				if d.err != nil {
					ui.Text("当前配置无法推演").Style(kit.TextTitle)
					ui.Text(d.err.Error()).Style(kit.TextMuted, style.MaxLines(3))
					ui.Row().Style(row).Children(func() {
						button("重新读取", "rules-refresh", kit.ButtonSecondary, p.refresh)
						if opts.Upstream != nil {
							button("上游差异", "rules-upstream", kit.ButtonGhost, opts.Upstream)
						}
					})
					return
				}
				p.mount(d)
			})
		})
	})
}

func (p *page) refresh() { p.reload.Update(func(i int) int { return i + 1 }) }

func (p *page) mount(d *snapshot) {
	ctx, cancel := context.WithCancel(context.Background())
	ui.OnCleanup(cancel)
	sel := -1
	if r, ok := d.p.UniqueRule(p.focus); ok {
		sel = r.Index
	}
	favorites := d.favorites
	if p.opts.Dir == "" {
		favorites = p.memory
	}
	v := &view{page: p, snapshot: d, c: ui.Current(), ctx: ctx, selected: ui.NewSignal(sel),
		favs: ui.NewSignalFunc(favorites, slices.Equal[[]policy.Favorite]),
		busy: ui.NewSignal(false), notice: ui.NewSignal(""), edit: ui.NewSignal(editRequest{}),
		impacts: ui.NewSignalFunc([]policy.Impact(nil), nil)}
	v.narrow = ui.NewMemo(func() bool { return p.size.Get().Width < 720 })
	v.analysis = ui.NewAsync(v.request, func(ctx context.Context, r request) (*prediction, error) {
		out := &prediction{request: r}
		if r.query != (policy.Query{}) && ctx.Err() == nil {
			result := d.p.DiagnoseWith(r.query, r.expected, d.choices)
			out.diagnosis = &result
		}
		return out, nil
	})
	v.rows = ui.NewMemoFunc(func() []int {
		q := strings.ToLower(strings.TrimSpace(p.search.Get()))
		rows := make([]int, 0, len(d.p.Rules))
		for i, r := range d.p.Rules {
			if q == "" || strings.Contains(strings.ToLower(r.Raw), q) {
				rows = append(rows, i)
			}
		}
		return rows
	}, slices.Equal[[]int])
	ui.Watch(v.selected.Get, func(i, _ int) {
		if i >= 0 && i < len(v.p.Rules) {
			p.focus = v.p.Rules[i].Raw
		}
	})

	v.header()
	v.queryBar()
	v.history()
	v.result()
	ui.Show(func() bool { return len(v.impacts.Get()) > 0 && v.tab.Get() == "rules" }, func() {
		ui.Row().Style(row).Children(func() {
			ui.Text(func() string { return impactSummary(v.impacts.Get()) }).Style(kit.TextMuted, line, flex)
			button("查看收藏影响", "rules-impact", kit.ButtonGhost, func() { v.tab.Set("favorites") })
		})
	})
	ui.Show(func() bool { return v.notice.Get() != "" && v.edit.Get().kind == 0 }, func() {
		ui.Row().Style(row).Children(func() {
			ui.Text(v.notice).Style(kit.TextMuted, style.TextColor(kit.Tokens.Warning), flex, style.MaxLines(2))
			kit.IconButton(kit.IconClose, "关闭规则提示", kit.WithSize(kit.SizeSM), kit.WithOnClick(func() { v.notice.Set("") }))
		})
	})
	ui.Show(func() bool { return p.tab.Get() == "rules" }, v.ruleTable, v.favoriteTable)
	v.editor()
}

func (v *view) header() {
	ui.Row().Style(row, style.Wrap(true)).Children(func() {
		kit.Tabs(v.tab, func() []kit.TabItem {
			return []kit.TabItem{
				{ID: "rules", Label: "规则", Badge: fmt.Sprint(len(v.p.Rules))},
				{ID: "favorites", Label: "收藏", Badge: fmt.Sprint(len(v.favs.Get()))},
			}
		}, kit.WithTabSize(kit.SizeSM), kit.WithAriaLabel("规则与收藏"))
		ui.Box().Style(flex, style.MinWidth(115)).Children(func() {
			kit.TextField(v.search, kit.WithPlaceholder("搜索规则或策略"), kit.WithAriaLabel("搜索规则或策略"), kit.WithLeadingIcon(kit.IconSearch),
				kit.WithKey("rules-search"), kit.WithFullWidth(), kit.WithInputSize(kit.SizeSM))
		})
		if v.opts.Upstream != nil {
			button("上游差异", "rules-upstream", kit.ButtonSecondary, v.opts.Upstream)
		}
		button("新增规则", "rules-add", kit.ButtonSoftAccent, func() { v.open(add, -1) }, kit.WithIcon(kit.IconPlus), kit.WithDisabled(v.readOnly))
		kit.IconButton(kit.IconRefresh, "重新读取规则", kit.WithSize(kit.SizeSM), kit.WithKey("rules-refresh"), kit.WithOnClick(v.refresh), kit.WithDisabled(v.busy))
	})
}

func button(label, key string, variant kit.ButtonVariant, click func(), opts ...kit.ButtonOption) ui.Element {
	return kit.Button(label, append(opts, kit.WithKey(key), kit.WithSize(kit.SizeSM), kit.WithVariant(variant), kit.WithOnClick(click))...)
}

func (v *view) readOnly() bool { return v.busy.Get() || v.opts.Preview == nil }

func (v *view) current() bool {
	if v.opts.Current == nil || !bytes.Equal(v.raw, v.opts.Current()) {
		v.notice.Set("配置已变化，请重新读取后再操作")
		return false
	}
	return true
}

func (v *view) locate(i int) {
	if v.opts.Locate != nil && i > 0 && v.current() {
		v.opts.Locate(i)
	}
}
