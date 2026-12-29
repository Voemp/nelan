package rulesview

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/policy"
	"nelan/internal/ui/kit"
)

type editKind int

const (
	add editKind = iota + 1
	change
	reposition
	retarget
)

type editRequest struct {
	kind  editKind
	index int
}

func (v *view) open(kind editKind, index int) {
	if !v.current() {
		return
	}
	v.notice.Set("")
	v.edit.Set(editRequest{kind, index})
}

func (v *view) editor() {
	kit.ModalFor(v.edit, 520, func(e editRequest, panel ui.Element) {
		n := len(v.p.Rules)
		var original policy.Rule
		if e.index >= 0 {
			original = v.p.Rules[e.index]
		}
		title := "新增规则"
		at := e.index
		switch e.kind {
		case add:
			at = n
			for i, r := range v.p.Rules {
				if r.Type == "MATCH" {
					at = i
					break
				}
			}
		case change:
			title = fmt.Sprintf("编辑第 %d 条规则", at+1)
		case reposition:
			title = fmt.Sprintf("移动第 %d 条规则", at+1)
		case retarget:
			title = fmt.Sprintf("更换第 %d 条规则的策略", at+1)
		}
		position := ui.NewSignal(strconv.Itoa(at + 1))
		draft := ui.NewSignal(original.Raw)
		target := ui.NewSignal(original.Target)
		submit := func() {
			i := e.index
			raw := strings.TrimSpace(draft.Peek())
			name := target.Peek()
			pos, err := strconv.Atoi(strings.TrimSpace(position.Peek()))
			if e.kind == add || e.kind == reposition {
				maximum := n
				if e.kind == add {
					maximum++
				}
				if err != nil || pos < 1 || pos > maximum {
					v.notice.Set(fmt.Sprintf("请选择第 1 至 %d 条之间的位置", maximum))
					return
				}
			}
			switch e.kind {
			case add:
				v.preview(fmt.Sprintf("在第 %d 条插入规则", pos), func() ([]byte, error) { return v.p.Insert(pos-1, raw) })
			case change:
				v.preview(title, func() ([]byte, error) { return v.p.Replace(i, raw) })
			case retarget:
				v.preview(fmt.Sprintf("第 %d 条从 %s 改为 %s", i+1, original.Target, name), func() ([]byte, error) { return v.p.Retarget(i, name) })
			case reposition:
				v.move(i, pos-1)
			}
		}
		panel.Key("rule-editor").Children(func() {
			ui.Text(title).Style(kit.TextTitle)
			if e.kind == add || e.kind == change {
				kit.TextField(draft, kit.WithLabel("规则内容"), kit.WithAriaLabel("编辑规则内容"), kit.WithKey("rule-draft"), kit.WithFullWidth(), kit.WithOnSubmit(submit),
					kit.WithPlaceholder("DOMAIN,docs.example.org,DIRECT"))
			} else {
				ui.Text(original.Raw).Style(kit.TextBody, style.MaxLines(3))
			}
			if e.kind == add || e.kind == reposition {
				maximum := n
				if e.kind == add {
					maximum++
				}
				ui.Row().Style(row).Children(func() {
					ui.Text("调整后排在第").Style(kit.TextBody)
					kit.TextField(position, kit.WithKey("rule-position"), kit.WithAriaLabel("调整后的位置"), kit.WithStyle(style.Width(80)), kit.WithOnSubmit(submit))
					ui.Text(fmt.Sprintf("条，共 %d 条", maximum)).Style(kit.TextBody)
					ui.Box().Style(flex)
					button("开头", "rule-first", kit.ButtonGhost, func() { position.Set("1") })
					button("末尾", "rule-last", kit.ButtonGhost, func() { position.Set(strconv.Itoa(maximum)) })
				})
			}
			if e.kind == retarget {
				kit.Select(target, v.p.Targets(), kit.WithFullWidth(), kit.WithKey("rule-new-target"), kit.WithAriaLabel("新的策略"))
			}
			ui.Text("仅生成候选。请在主工作区查看差异和影响，再决定是否应用。").Style(kit.TextMuted)
			ui.Show(func() bool { return v.notice.Get() != "" }, func() { ui.Text(v.notice).Style(kit.TextMuted, style.TextColor(kit.Tokens.Danger), style.MaxLines(2)) })
			ui.Row().Style(row, style.Justify(style.End)).Children(func() {
				button("取消", "rule-cancel", kit.ButtonSecondary, func() { v.notice.Set(""); v.edit.Set(editRequest{}) }, kit.WithDisabled(v.busy))
				button("预览修改", "rule-preview", kit.ButtonPrimary, submit, kit.WithDisabled(v.readOnly))
			})
		})
	}, kit.WithModalTitle("编辑规则"), kit.WithModalLocked(v.busy))
}

func (v *view) move(from, to int) {
	v.preview(fmt.Sprintf("规则从第 %d 条移至第 %d 条", from+1, to+1), func() ([]byte, error) { return v.p.Move(from, to) })
}

// Work is started by a UI event. The worker captures immutable inputs and
// returns the changes to be applied only if this page is still mounted.
func (v *view) work(job func() (func(), error)) {
	if v.busy.Peek() {
		return
	}
	v.busy.Set(true)
	v.notice.Set("")
	c, ctx := v.c, v.ctx
	go func() {
		apply, err := job()
		if ctx.Err() != nil {
			return
		}
		c.Post(func() {
			if ctx.Err() != nil {
				return
			}
			v.busy.Set(false)
			if err != nil {
				v.notice.Set(err.Error())
				return
			}
			apply()
		})
	}()
}

func (v *view) preview(title string, build func() ([]byte, error)) {
	if v.opts.Preview == nil || !v.canPreview() {
		return
	}
	list := v.favs.Peek()
	before, choices := v.p, v.choices
	v.work(func() (func(), error) {
		data, err := build()
		if err != nil {
			return nil, err
		}
		if bytes.Equal(data, v.raw) {
			return nil, errors.New("规则没有变化")
		}
		after, err := policy.Parse(data)
		if err != nil {
			return nil, err
		}
		impacts := policy.CompareWith(before, after, list, choices)
		return func() {
			if !v.canPreview() {
				return
			}
			v.edit.Set(editRequest{})
			v.impacts.Set(impacts)
			v.opts.Preview(title, data)
		}, nil
	})
}

func (v *view) canPreview() bool {
	if !v.current() {
		return false
	}
	if v.opts.Choices != nil && !maps.Equal(v.choices, v.opts.Choices()) {
		v.notice.Set("组内选择已变化，请重新读取后再预览")
		return false
	}
	return true
}
