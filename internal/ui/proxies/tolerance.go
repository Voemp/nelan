package proxies

import (
	"bytes"
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"gopkg.in/yaml.v3"

	"nelan/internal/profile"
	"nelan/internal/ui/kit"
)

// The workspace owns validation and approval. Only propose a single numeric
// change, without formatting the document or replacing the policy type.
type toleranceRequest struct {
	doc   *profile.Document
	group profile.Group
}

type toleranceEdit struct {
	at             int
	old, pre, post string
}

func (e toleranceEdit) candidate(raw []byte, value string) []byte {
	out := make([]byte, 0, len(raw)+len(e.pre)+len(value)+len(e.post))
	out = append(out, raw[:e.at]...)
	out = append(out, e.pre...)
	out = append(out, value...)
	out = append(out, e.post...)
	return append(out, raw[e.at+len(e.old):]...)
}

func field(n *yaml.Node, name string) *yaml.Node {
	if n != nil && n.Kind == yaml.MappingNode {
		for i := 0; i < len(n.Content); i += 2 {
			if n.Content[i].Value == name {
				return n.Content[i+1]
			}
		}
	}
	return nil
}

// yaml.v3 counts one-based Unicode columns and ignores a leading BOM.
func offset(raw []byte, n *yaml.Node) int {
	at := len(raw) - len(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf")))
	for line := 1; line < n.Line; line++ {
		next := bytes.IndexByte(raw[at:], '\n')
		if next < 0 {
			return -1
		}
		at += next + 1
	}
	for col := 1; col < n.Column; col++ {
		if at >= len(raw) || raw[at] == '\n' || raw[at] == '\r' {
			return -1
		}
		_, width := utf8.DecodeRune(raw[at:])
		at += width
	}
	return at
}

func validTolerance(value string) bool {
	t, err := strconv.ParseUint(value, 10, 16)
	return err == nil && strconv.FormatUint(t, 10) == value
}

// Read the original mapping, because a Location in an expanded merge may
// point at a shared anchor. Decline ambiguous edits and leave them to YAML.
func (r *toleranceRequest) edit() *toleranceEdit {
	raw := r.doc.Raw
	var doc yaml.Node
	if r.group.Version != r.doc.Version || !strings.EqualFold(r.group.Type, "url-test") ||
		yaml.Unmarshal(raw, &doc) != nil || len(doc.Content) != 1 || doc.Content[0].Anchor != "" {
		return nil
	}
	groups := field(doc.Content[0], "proxy-groups")
	if groups == nil || groups.Kind != yaml.SequenceNode || groups.Anchor != "" {
		return nil
	}
	for _, g := range groups.Content {
		if g.Line != r.group.Line || g.Column != r.group.Column || g.Kind != yaml.MappingNode ||
			g.Anchor != "" || field(g, "<<") != nil || len(g.Content) == 0 {
			continue
		}
		name, kind := field(g, "name"), field(g, "type")
		if name == nil || name.Value != r.group.Name || kind == nil || kind.Value != r.group.Type {
			return nil
		}
		if old := field(g, "tolerance"); old != nil {
			at := offset(raw, old)
			if old.Kind != yaml.ScalarNode || old.Style != 0 || old.Tag != "!!int" || old.Anchor != "" ||
				!validTolerance(old.Value) || at < 0 || !bytes.HasPrefix(raw[at:], []byte(old.Value)) {
				return nil
			}
			return &toleranceEdit{at: at, old: old.Value}
		}
		if g.Style&yaml.FlowStyle != 0 {
			at := offset(raw, g)
			if at < 0 || at >= len(raw) || raw[at] != '{' {
				return nil
			}
			return &toleranceEdit{at: at + 1, pre: "tolerance: ", post: ", "}
		}
		first := g.Content[0]
		at := offset(raw, first)
		if at < 0 || first.Line != g.Line || first.Column != g.Column || first.Column < 1 {
			return nil
		}
		nl := "\n"
		if bytes.Contains(raw, []byte("\r\n")) {
			nl = "\r\n"
		}
		return &toleranceEdit{at: at, pre: "tolerance: ", post: nl + strings.Repeat(" ", first.Column-1)}
	}
	return nil
}

func (p *page) toleranceDialog(r *toleranceRequest, panel ui.Element) {
	c := ui.Current()
	ctx, cancel := context.WithCancel(context.Background())
	ui.OnCleanup(cancel)
	loading := ui.NewSignal(true)
	edit := ui.NewSignal[*toleranceEdit](nil)
	draft := ui.NewSignal("")
	stale := func() bool { return r.doc.Version != p.data.Get().version() }
	go func() {
		e := r.edit()
		c.Post(func() {
			if ctx.Err() == nil && p.tuning.Peek() == r {
				edit.Set(e)
				loading.Set(false)
			}
		})
	}()
	panel.Children(func() {
		ui.Text("自动选择容差  /  "+r.group.Name).Style(kit.TextTitle, clip, s.Width(s.Fill)).Tooltip(r.group.Name)
		ui.Text("url-test 组可用延迟容差减少小幅波动引起的切换。内核仍按原组策略选路，预览不会切换节点或发起测速。").
			Style(kit.TextBody, s.Width(s.Fill))
		ui.Text(func() string {
			switch {
			case stale():
				return "配置已更新，请关闭后重新检查。"
			case loading.Get():
				return "正在读取原始配置…"
			case edit.Get() == nil:
				return "无法单独修改此字段，请在 YAML 编辑器中检查锚点、合并或特殊写法。"
			case edit.Get().old == "":
				return "此组未声明 tolerance，具体行为由内核决定。"
			default:
				return "当前配置值  " + edit.Get().old + " ms"
			}
		}).Style(kit.TextMuted, s.Width(s.Fill))
		ui.Show(func() bool { return edit.Get() != nil && !stale() }, func() {
			kit.TextField(draft, kit.WithAriaLabel("延迟容差"), kit.WithPlaceholder("新容差，0 到 65535 毫秒"), kit.WithFullWidth(),
				kit.WithInvalid(func() bool { return draft.Get() != "" && !validTolerance(draft.Get()) }))
		})
		disabled := func() bool {
			e := edit.Get()
			return e == nil || stale() || !validTolerance(draft.Get()) || draft.Get() == e.old || p.Busy()
		}
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8)).Children(func() {
			kit.Button("取消", kit.WithOnClick(func() { p.tuning.Set(nil) }))
			kit.Button("预览更改", kit.WithVariant(kit.ButtonPrimary), kit.WithDisabled(disabled), kit.WithOnClick(func() {
				if p.tuning.Peek() != r || ui.Untrack(disabled) {
					return
				}
				value := draft.Peek()
				raw := edit.Peek().candidate(r.doc.Raw, value)
				p.tuning.Set(nil)
				p.Preview(fmt.Sprintf("自动选择容差 · %s · %s ms", r.group.Name, value), raw)
			}))
		})
	})
}
