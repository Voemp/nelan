package mobile

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"strings"

	"nelan/internal/profile"
	"nelan/internal/subscription"
)

func (v *phoneView) pick() {
	var raw []byte
	v.run("正在选择配置", func(ctx context.Context) error {
		var err error
		raw, err = v.files.importFile(ctx)
		return err
	}, func() { v.propose("本地文件", raw) })
}

func (v *phoneView) export(raw string) {
	if !usable([]byte(raw)) {
		v.say(errSource.Error(), true)
		return
	}
	v.exportText = raw
	v.push("export")
}

func (v *phoneView) confirmExport() {
	raw := v.exportText
	if raw == "" || v.edit.Text() != raw {
		v.say("原文已变化，请重新确认导出", true)
		return
	}
	v.run("正在导出副本", func(ctx context.Context) error { return v.files.exportFile(ctx, []byte(raw)) }, func() {
		v.back()
		v.say("配置副本已导出", false)
	})
}

func (v *phoneView) startCurrent() {
	d := v.doc.Peek()
	if d != nil {
		v.propose("当前配置", d.Raw)
	}
}

func (v *phoneView) propose(source string, raw []byte) {
	if v.busy.Peek() != "" {
		v.dropSource(source)
		return
	}
	base := v.st.Peek().Index.Current.Version
	raw = bytes.Clone(raw)
	var p *candidate
	var problem error
	v.run("正在校验配置", func(ctx context.Context) error {
		p, problem = v.m.prepare(ctx, source, base, raw)
		if problem != nil {
			_ = v.library().Complete(source, nil)
			if source != "手动编辑" && usable(raw) && !errors.Is(problem, profile.ErrStale) && !errors.Is(problem, context.Canceled) && !errors.Is(problem, context.DeadlineExceeded) {
				return nil
			}
		}
		return problem
	}, func() {
		if problem != nil {
			v.fileError.Set(&fileProblem{raw, problem.Error()})
			v.push("repair")
			return
		}
		plan := &reviewPlan{item: p}
		if source == "手动编辑" {
			plan.draft = string(raw)
		}
		v.plan.Set(plan)
		if source == "当前配置" && !p.Running && mobileDNS(p.Next) && len(p.Diff.Hunks) == 0 {
			v.push("authorize")
		} else {
			v.push("review")
		}
	})
}

func (v *phoneView) previous(id string, recover bool) {
	var p *candidate
	v.run("正在核验历史版本", func(ctx context.Context) error {
		var err error
		p, err = v.m.historical(ctx, id)
		return err
	}, func() {
		next := &reviewPlan{item: p}
		if recover {
			next.recovery = id
			p.Source = "恢复上次可用配置"
		}
		v.plan.Set(next)
		v.push("review")
	})
}

func (v *phoneView) subset(ids []int) {
	before := v.plan.Peek()
	if before == nil {
		return
	}
	var p *candidate
	v.run("正在复核选中的变更", func(ctx context.Context) error {
		var err error
		p, err = v.m.partial(ctx, before.item, ids)
		return err
	}, func() {
		v.plan.Set(&reviewPlan{item: p, draft: before.draft})
		v.say("已按所选内容生成新候选，请再次核对", false)
	})
}

func (v *phoneView) addDNS(input string) {
	addr, err := netip.ParseAddr(strings.TrimSpace(input))
	if err != nil {
		v.say("请输入 DNS 服务器的 IPv4 地址", true)
		return
	}
	before := v.plan.Peek()
	if before == nil {
		return
	}
	var p *candidate
	v.run("正在检查 DNS 配置", func(ctx context.Context) error {
		d := before.item
		raw, err := d.Next.WithDNS(addr)
		if err != nil {
			return err
		}
		p, err = v.m.prepare(ctx, d.Source, d.Diff.BaseVersion, raw)
		return err
	}, func() {
		v.plan.Set(&reviewPlan{item: p, draft: before.draft})
		v.back()
		v.say("已加入 DNS 候选，尚未保存", false)
	})
}

// Only this method can authorize a reviewed configuration. A user may edit
// a draft while a slow comparison is pending. Check it at the last tap.
func (v *phoneView) approve(p *reviewPlan, how intent, s scope) {
	if p == nil || v.plan.Peek() != p || p.draft != "" && p.draft != v.edit.Text() {
		v.say("草稿已变化，请返回编辑器重新预览", true)
		return
	}
	if p.recovery != "" && how == connect {
		if p.item.Next.Version != p.recovery {
			v.say(profile.ErrStale.Error(), true)
			return
		}
		how = recoverLast
	}
	var label, success string
	switch how {
	case saveOnly:
		label, success = "正在保存配置", "已保存到本机，尚未连接"
	case reload:
		label, success = "正在重载配置", "内核已确认新版本"
	default:
		label, success = "等待系统授权与内核确认", "已连接"
	}
	var completeErr error
	v.run(label, func(ctx context.Context) error {
		if err := v.m.commit(ctx, p.item, how, s); err != nil {
			return err
		}
		completeErr = v.library().Complete(p.item.Source, p.item.Next.Raw)
		return nil
	}, func() {
		v.plan.Set(nil)
		v.proxies.last.Set(change{})
		v.router.Reset("/home")
		switch {
		case errors.Is(completeErr, subscription.ErrApproval):
			v.say(success+"。应用内容与原候选不同，订阅基线未更新。", true)
		case completeErr != nil:
			v.say(success+"。订阅记录未能更新，请在订阅页检查。", true)
		default:
			v.say(success, false)
		}
	})
}

func (v *phoneView) openProposal() { v.push("original") }
func (v *phoneView) replaceDraft(raw []byte) {
	v.edit.SetText(string(raw))
	v.router.Reset("/home")
	v.push("editor")
	v.say("已放入草稿，尚未保存", false)
}
