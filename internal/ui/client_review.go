package workspace

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"nelan/internal/client"
	"nelan/internal/profile"
	"nelan/internal/subscription"
	"nelan/internal/ui/kit"
)

func (v *clientView) library() subscription.Library {
	return subscription.Library{Dir: v.Dir, Secrets: v.Secrets}
}

func (v *clientView) pick() {
	if v.PickYAML == nil {
		v.expandEditor(true)
		return
	}
	var raw []byte
	v.do("选择本地 YAML", func(ctx context.Context) error {
		path, err := v.PickYAML(ctx)
		if err != nil || path == "" {
			return err
		}
		raw, err = client.ImportFile(path)
		return err
	}, func() {
		if raw != nil {
			v.preview("本地文件", raw)
		}
	})
}

func (v *clientView) export(name string, b []byte) {
	if v.SaveAs == nil {
		kit.ToastWarning(v.c, "系统保存对话框不可用")
		return
	}
	notice := "导出的原文可能包含节点密码和订阅链接。请选择只有你能访问的目录。"
	if name == "connections.json" {
		notice = "导出筛选后的本机连接元数据，包含目标、地址与应用名称。不会发送给其他设备。"
	}
	v.ask("导出到本机", notice, "选择保存位置", func() {
		v.do("正在导出", func(ctx context.Context) error {
			path, err := v.SaveAs(ctx, name)
			if err != nil {
				return err
			}
			if path == "" {
				return context.Canceled
			}
			return v.Manager.Export(path, b)
		}, func() { kit.ToastSuccess(v.c, "文件已保存") })
	})
}

func (v *clientView) preview(source string, raw []byte) {
	base := client.Version(v.doc.Peek())
	var r *client.Review
	var parseErr error
	v.do("正在比较配置", func(ctx context.Context) error {
		var err error
		r, err = v.Manager.Preview(ctx, source, base, raw)
		if errors.Is(err, profile.ErrStale) && client.Version(v.Manager.State().Document) == base {
			r, err = v.Manager.ReviewDisk(source, raw)
		}
		if err != nil && source == "本地文件" && !errors.Is(err, profile.ErrStale) {
			parseErr = err
			return nil
		}
		return err
	}, func() {
		if parseErr != nil {
			v.ask("文件未通过预检", parseErr.Error()+"。可以在编辑器里修正，当前配置不变。打开文件将替换尚未应用的草稿。", "打开草稿", func() {
				v.editor.SetText(string(raw))
				v.expandEditor(true)
			})
			return
		}
		v.showReview(r)
		if source == "手动编辑" {
			v.reviewDraft = r.Next
		}
	})
}

func (v *clientView) disk() {
	var r *client.Review
	v.do("正在读取磁盘版本", func(ctx context.Context) error {
		var err error
		r, err = v.Manager.ReviewDisk("磁盘文件", nil)
		return err
	}, func() { v.showReview(r) })
}

func (v *clientView) showReview(r *client.Review) {
	if r == nil {
		return
	}
	if v.w.activePage.Peek() != PageReview {
		v.returnPage = v.w.activePage.Peek()
	}
	old := v.review.Peek()
	if old != nil && old.Source != r.Source && strings.HasPrefix(old.Source, "订阅 · ") {
		go func() { _ = v.library().Complete(old.Source, nil) }()
	}
	if r.Source != "手动编辑" {
		v.reviewDraft = nil
	}
	v.review.Set(r)
	v.navigate(PageReview)
}

func (v *clientView) partial(ids []int) {
	before := v.review.Peek()
	var after *client.Review
	v.do("正在复核所选变更", func(context.Context) error {
		var err error
		after, err = v.Manager.Partial(before, ids...)
		return err
	}, func() { v.showReview(after) })
}

func (v *clientView) removeControllers() {
	before := v.review.Peek()
	if before == nil {
		return
	}
	var after *client.Review
	v.do("正在重新比较控制入口", func(context.Context) error {
		var err error
		after, err = v.Manager.WithoutControllers(before)
		return err
	}, func() { v.showReview(after) })
}

func (v *clientView) cancelReview() {
	r := v.review.Peek()
	if r == nil || v.working.Peek() != "" {
		return
	}
	v.do("正在取消候选", func(context.Context) error { return v.library().Complete(r.Source, nil) }, func() {
		v.review.Set(nil)
		v.reviewDraft = nil
		v.disableAfter = ""
		v.navigate(cmp.Or(v.returnPage, PageHome))
	})
}

func (v *clientView) editReview() {
	r := v.review.Peek()
	if r == nil {
		return
	}
	begin := func() {
		v.editor.SetText(string(r.Next.Raw))
		v.expandEditor(true)
	}
	if ui.Untrack(v.editor.Dirty) && v.editor.Text() != string(r.Next.Raw) {
		v.ask("替换未应用的草稿", "当前草稿还没有应用。用这份候选替换编辑内容后，仍需重新预览。", "替换草稿", begin)
	} else {
		begin()
	}
}

func (v *clientView) approve() {
	r := v.review.Peek()
	if r == nil {
		return
	}
	var info string
	disable := v.disableAfter != "" && v.disableAfter == r.Next.Version && r.Source == "停用安全接入"
	if original := v.reviewDraft; original != nil && v.editor.Text() != string(original.Raw) {
		v.ask("草稿已更新", "预览之后编辑器里又有改动。请重新比较最新草稿，当前版本会继续运行。", "重新预览", func() {
			v.preview("手动编辑", []byte(v.editor.Text()))
		})
		return
	}
	if v.reviewDraft != nil && !bytes.Equal(v.reviewDraft.Raw, r.Next.Raw) {
		// Partial adoption intentionally leaves the unaccepted changes in
		// the editor. Never silently replace them with the approved subset.
		info = "仅应用审阅中的内容，其余编辑留在草稿。"
	}
	v.do("正在校验并应用配置", func(ctx context.Context) error {
		if err := v.Manager.Apply(ctx, r); err != nil {
			return err
		}
		if err := v.library().Complete(r.Source, r.Next.Raw); err != nil {
			info = "配置已启用，订阅来源基线未更新。请在订阅页核实。"
		}
		if disable {
			if err := v.Manager.SetAccess(false); err != nil {
				info = "阻断规则已启用，插件停用失败。请在设置中核对。"
			}
		}
		return nil
	}, func() {
		v.editor.Sync()
		if v.editor.Text() == string(r.Next.Raw) {
			v.editor.Discard()
		}
		if v.Mesh != nil && (r.Source == "安全接入" || disable) {
			v.Mesh.InvalidateAccess()
		}
		v.review.Set(nil)
		v.reviewDraft = nil
		v.disableAfter = ""
		back := v.returnPage
		if r.Before == nil || back == PageHistory || back == PageEditor && !ui.Untrack(v.editor.Dirty) {
			back = PageHome
		}
		if back == PageAccess && !v.enabled.Peek() {
			back = PageSettings
		}
		if back == PageSync {
			back = PageRules
		}
		v.navigate(cmp.Or(back, PageHome))
		if info != "" {
			kit.ToastWarning(v.c, info)
		} else if v.w.activePage.Peek() == PageHome && !v.state.Peek().Terminal {
			if v.clearApplied != nil {
				v.clearApplied()
			}
			v.applied.Set(true)
			v.clearApplied = v.c.After(4*time.Second, func() { v.applied.Set(false) })
		} else {
			kit.ToastSuccess(v.c, "配置已通过校验并在内核启用")
		}
	})
}

func (v *clientView) showHistory() {
	var list []profile.Revision
	v.do("正在读取历史版本", func(context.Context) error {
		var err error
		list, err = v.Manager.History()
		return err
	}, func() {
		v.revisions = list
		v.navigate(PageHistory)
	})
}

func (v *clientView) rollback(version string) {
	var r *client.Review
	v.do("正在比较历史版本", func(context.Context) error {
		var err error
		r, err = v.Manager.Rollback(version)
		return err
	}, func() { v.showReview(r) })
}

func (v *clientView) accessDraft(remove bool) {
	bridge := v.Manager.Access()
	if bridge == nil {
		return
	}
	d := v.doc.Peek()
	if d == nil {
		if remove {
			v.setAccess(false)
		} else {
			kit.ToastInfo(v.c, "安全接入可独立使用。导入 YAML 后可以生成分流规则。")
		}
		return
	}
	var r *client.Review
	source := "安全接入"
	if remove {
		source = "停用安全接入"
	}
	v.do("正在核对安全接入引用", func(ctx context.Context) error {
		build := bridge.Candidate
		if remove {
			build = bridge.Uninstall
		}
		draft, err := build(d.Raw)
		if err != nil {
			return err
		}
		if !draft.Changed {
			return nil
		}
		r, err = v.Manager.Preview(ctx, source, d.Version, draft.YAML)
		if err == nil {
			r.Warnings = append(r.Warnings, fmt.Sprintf("安全接入 · 引用 %d 项 · 转发 %d 条 · 保留阻断 %d 条。只影响本机接管范围。", len(draft.References), draft.Forwarded, draft.Blocked))
		}
		return err
	}, func() {
		if r == nil {
			if remove {
				v.setAccess(false)
			} else {
				kit.ToastInfo(v.c, "已确认资源与配置一致，无需修改 YAML")
			}
			return
		}
		if remove {
			v.disableAfter = r.Next.Version
		}
		v.showReview(r)
	})
}
func (v *clientView) setAccess(on bool) {
	v.do("正在更新安全接入", func(context.Context) error { return v.Manager.SetAccess(on) }, func() {
		if on {
			v.navigate(PageAccess)
		} else {
			v.navigate(PageSettings)
		}
	})
}
