package proxies

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/subscription"
	"nelan/internal/ui/kit"
)

func policyText(p subscription.Policy) string {
	var parts []string
	if p.Fixed != "" {
		parts = append(parts, "固定 "+p.Fixed)
	}
	if p.Region != "" {
		parts = append(parts, "地区 "+p.Region)
	}
	if p.Carrier != "" {
		parts = append(parts, "运营商 "+p.Carrier)
	}
	if p.NoRelay {
		parts = append(parts, unrelayed)
	}
	if p.Via != "" {
		parts = append(parts, "经 "+p.Via)
	}
	return cmp.Or(strings.Join(parts, " · "), "不限地区、运营商、线路和中转")
}

func (a *autoSession) review() {
	plan := a.scope
	ui.Text(a.target).Style(kit.TextSection, s.BreakAll(true), s.Width(s.Fill), s.MaxLines(2)).Tooltip(a.target)
	note(func() string { return "当前 " + plan.from + "  /  " + policyText(plan.policy) })
	if plan.eligible == 0 {
		ui.Text("没有满足全部条件的候选。未放宽限制，不会发送请求或切换。").
			Style(kit.TextBody, s.Width(s.Fill), s.TextColor(kit.Tokens.Warning))
	} else {
		count := plan.eligible * samplesPerNode * a.total
		ui.Text(fmt.Sprintf("本组 %d 个节点符合条件，每个测 %d 次，共 %d 轮，最多 %d 次探测。并发上限 %d，单次超时 %d 秒，每轮最多 %d 分钟。",
			plan.eligible, samplesPerNode, a.total, count, probeWorkers, sampleTimeout/time.Second, roundTimeout/time.Minute)).
			Style(kit.TextBody, s.Width(s.Fill))
		ui.Text("搜索和折叠不缩小范围。Mihomo 每次探测发送 1 至 2 个 HEAD 请求，目标可见出口地址。确认后可在以下合格节点间自动切换，离开前台即停止。").
			Style(kit.TextCaption, s.Width(s.Fill))
	}
	candidateList(plan.items, "", a.current)
	ui.Row().Style(autoBar).Children(func() {
		kit.Button("取消", kit.WithOnClick(a.close))
		kit.Button("修改条件", kit.WithOnClick(func() { a.stage.Set(configure) }))
		if plan.eligible > 0 {
			kit.Button("确认并自动选择", kit.WithKey("proxies-auto-confirm"), kit.WithVariant(kit.ButtonPrimary),
				kit.WithDisabled(a.switchBusy), kit.WithOnClick(a.start))
		}
	})
}

func candidateList(rows []candidate, selected, current string) {
	ui.List(func() []candidate { return rows }, func(row candidate) string { return row.Name }, func(row candidate, _ ui.ListRow) {
		ui.Column().Style(s.Width(s.Fill), s.Padding(6, 2), s.Gap(4)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
				name := row.Name
				if name == current {
					name += " · 原选择"
				}
				ui.Text(name).Style(kit.TextSection, flex, clip).Tooltip(row.Name)
				state := "纳入测量"
				switch {
				case row.excluded != "":
					state = "排除 · " + row.excluded
				case row.Samples > 0:
					state = fmt.Sprintf("得分 %.1f", row.score)
					if row.Name == selected {
						state = "本轮选择 · " + state
					}
				}
				ui.Text(state).Style(kit.TextCaption, clip, s.When(row.Name == selected, s.TextColor(kit.Tokens.AccentFg))).Tooltip(state)
			})
			note(row.evidence)
			if row.Samples > 0 {
				note(row.summary)
			}
		})
	}).Style(autoBody, s.Padding(0)).Label("候选与排除依据")
}

func (row candidate) evidence() string {
	switch {
	case row.Name == "DIRECT" || strings.EqualFold(row.Type, "direct") && row.Relay == "":
		return direct
	case isBuiltin(row.Name):
		return "内置策略"
	case groupProtocol(row.Type):
		return "内核策略组 · " + row.Type
	case row.RelayUnknown:
		return attributes(row.Facts) + " · " + unknown
	case row.Relay != "":
		return attributes(row.Facts) + " · 经 " + row.Relay
	default:
		return attributes(row.Facts) + " · " + unrelayed
	}
}

func (r *autoReport) outcome(pending *switchRequest) string {
	switch {
	case r.selected == "":
		return "没有可用候选，未切换"
	case r.selected == r.before:
		return "保持当前线路 " + r.before
	case r.confirmed:
		return "内核已确认 " + r.before + " → " + r.selected
	case r.request != nil && pending == r.request:
		return "已请求 " + r.before + " → " + r.selected + "，等待内核确认"
	}
	return "未确认切换到 " + r.selected
}

func (a *autoSession) report() *autoReport {
	r := a.reports.Get()[a.dialog.group]
	if !a.dialog.history && !a.hasReport {
		return nil
	}
	for i := a.older.Get(); r != nil && i > 0; i-- {
		r = r.previous
	}
	return r
}

func (a *autoSession) results(stage autoStage) {
	if a.message != "" {
		ui.Text(a.message).Style(kit.TextBody, s.Width(s.Fill), s.TextColor(kit.Tokens.Warning))
	}
	if stage == betweenRounds {
		ui.Text(fmt.Sprintf("%d 秒后开始下一轮，离开前台即停止。", repeatInterval/time.Second)).
			Style(kit.TextBody, s.Width(s.Fill))
	}
	ui.DynamicOn(a.report, func(r *autoReport) {
		if r == nil {
			if a.message == "" {
				ui.Text("本次配置暂无选路记录。").Style(kit.TextMuted)
			}
			ui.Box().Style(autoBody)
			return
		}
		ui.Text(func() string { return r.outcome(a.pending.Get()) }).Style(kit.TextSection, s.Width(s.Fill), s.MaxLines(2))
		note(func() string {
			return fmt.Sprintf("%s · 第 %d/%d 轮 · %s · %s", r.at.Local().Format("15:04:05"), r.round, r.total, r.target, policyText(r.policy))
		})
		ui.Text(r.reason).Style(kit.TextBody, s.Width(s.Fill))
		ui.Text("得分越低越好。得分 = 均值 + 1.5 × 抖动 + 2000 × 失败率。抖动为相邻成功样本的平均绝对差，单位为毫秒。").
			Style(kit.TextCaption, s.Width(s.Fill))
		candidateList(r.rows, r.selected, r.before)
	})
}

func (a *autoSession) actions(stage autoStage) {
	ui.Row().Style(autoBar).Children(func() {
		if stage == complete {
			ui.Show(func() bool { r := a.report(); return r != nil && (r.previous != nil || a.older.Get() > 0) }, func() {
				small("上一轮", func() { a.older.Set(a.older.Peek() + 1) }).
					Disabled(func() bool { r := a.report(); return r == nil || r.previous == nil })
				small("下一轮", func() { a.older.Set(a.older.Peek() - 1) }).
					Disabled(func() bool { return a.older.Get() == 0 })
				ui.Box().Style(flex)
			})
			ui.Show(func() bool {
				r := a.report()
				return r != nil && r.confirmed && r.request != nil && r.request == a.latest.Get()[a.dialog.group].request
			}, func() { a.undoAction(a.dialog.group, false) })
			kit.Button("关闭", kit.WithOnClick(a.close))
			return
		}
		kit.Button("停止自动选择", kit.WithOnClick(func() {
			message := "已停止自动选择，不再发出新的测试请求。"
			if stage == awaitingCore {
				message += "已提交的切换仍可能生效，可在确认后撤销。"
			}
			a.finish(message)
		}))
	})
}
