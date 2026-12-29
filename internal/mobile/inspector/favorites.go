package inspector

import (
	"context"
	"slices"

	"github.com/egoist/mygo/ui"

	"nelan/internal/policy"
	"nelan/internal/ui/kit"
)

// One mounted page owns its read and explicit edits. A write in progress
// is serialized with the next page's load, even when its owner is gone.
type favorites struct {
	model        *Model
	ctx          context.Context
	c            *ui.Context
	items        *ui.Signal[[]policy.Favorite]
	busy, failed *ui.Signal[bool]
	message      *ui.Signal[string]
}

func (m *Model) openFavorites() *favorites {
	ctx, cancel := context.WithCancel(context.Background())
	ui.OnCleanup(cancel)
	b := &favorites{
		model: m, ctx: ctx, c: ui.Current(), items: m.memory,
		busy: ui.NewSignal(m.opts.Dir != ""), failed: ui.NewSignal(false), message: ui.NewSignal(""),
	}
	if m.opts.Dir != "" {
		b.items = ui.NewSignalFunc([]policy.Favorite(nil), slices.Equal[[]policy.Favorite])
		go b.sync(nil, nil, "")
	}
	return b
}

func (b *favorites) sync(before, next []policy.Favorite, message string) {
	m := b.model
	m.favoriteIO.Lock()
	defer m.favoriteIO.Unlock()
	if b.ctx.Err() != nil {
		return
	}
	list, err := policy.LoadFavorites(m.opts.Dir)
	readFailed := err != nil
	switch {
	case readFailed:
		message = "收藏读取失败，原文件已保留。"
	case message == "": // initial load
	case !slices.Equal(list, before):
		message = "收藏已在其他页面变化，请核对后再保存。"
	case b.ctx.Err() != nil:
		return
	case policy.SaveFavorites(m.opts.Dir, next) != nil:
		message = "收藏保存失败，原文件已保留。"
	default:
		list = next
	}
	b.c.Post(func() {
		if b.ctx.Err() != nil {
			return
		}
		b.items.Set(list)
		b.failed.Set(readFailed)
		b.message.Set(message)
		b.busy.Set(false)
	})
}

func (b *favorites) locked() bool { return b.busy.Get() || b.failed.Get() }

func (b *favorites) change(f policy.Favorite, remove bool) {
	if b.busy.Peek() || b.failed.Peek() {
		return
	}
	old := b.items.Peek()
	message := "已收藏目标和预期出口"
	var next []policy.Favorite
	if remove {
		i := slices.Index(old, f)
		if i < 0 {
			return
		}
		next = slices.Delete(slices.Clone(old), i, i+1)
		message = "已移除收藏"
	} else {
		var err error
		next, err = policy.WithFavorite(old, f)
		if err != nil {
			b.message.Set(err.Error())
			return
		}
	}
	if b.model.opts.Dir == "" {
		b.items.Set(next)
		b.message.Set(message + " · 仅本次使用")
		return
	}
	b.message.Set("")
	b.busy.Set(true)
	go b.sync(old, next, message)
}

func (b *favorites) expected(q policy.Query) string {
	for _, item := range b.items.Get() {
		if item.Query == q {
			return item.Expected
		}
	}
	return ""
}

func (b *favorites) status() {
	ui.Show(func() bool { return b.busy.Get() || b.message.Get() != "" }, func() {
		ui.Text(func() string {
			if b.busy.Get() {
				return "正在同步本机收藏…"
			}
			return b.message.Get()
		}).Style(note)
	})
}

func (b *favorites) saveButton(q func() policy.Query, expected func() string) {
	button("收藏预期", "save-favorite", kit.ButtonSecondary, func() {
		b.change(policy.Favorite{Query: ui.Untrack(q), Expected: ui.Untrack(expected)}, false)
	}, kit.WithDisabled(func() bool { return b.locked() || q().Address() == "" || expected() == "" }))
}
