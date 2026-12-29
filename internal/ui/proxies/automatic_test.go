package proxies

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// Scripted probes never contact a controller, resolver or remote service.
type measured struct {
	sync.Mutex
	calls []probeCall
	ms    map[string]int
}

func (m *measured) delay(ctx context.Context, name, target string, group bool) (map[string]time.Duration, error) {
	m.Lock()
	defer m.Unlock()
	m.calls = append(m.calls, probeCall{ctx, name, target, group})
	if ms := m.ms[name]; ms > 0 {
		return map[string]time.Duration{name: time.Duration(ms) * time.Millisecond}, nil
	}
	return nil, errors.New("private controller details " + target)
}

func (m *measured) check(t *testing.T, want map[string]int) {
	t.Helper()
	m.Lock()
	defer m.Unlock()
	got := map[string]int{}
	for _, c := range m.calls {
		if c.target != testTarget || c.group {
			t.Fatal("wrong target or group probe", c)
		}
		got[c.name]++
	}
	if !maps.Equal(got, want) {
		t.Fatalf("calls %v, want %v", got, want)
	}
}

func mountMeasured(t *testing.T) (*workspace, *measured) {
	t.Helper()
	m := &measured{ms: map[string]int{"A": 40, "B": 130, "Cloud 1": 120}}
	w := mount(t, document(t, fixture), snapshot(), func(o *Options) { o.Delay = m.delay })
	return w, m
}

func (w *workspace) reviewSelection(repeat bool) {
	w.t.Helper()
	w.click("自动选择Work线路")
	w.fill("自动选择测试目标", testTarget)
	if repeat {
		w.click("连续 3 轮，每轮结束后间隔 30 秒")
	}
	w.click("核对候选")
}

func TestAutomaticSelectionConsentConfirmationEvidenceAndUndo(t *testing.T) {
	w, probes := mountMeasured(t)
	w.fill("搜索代理", "cloud 1")
	w.reviewSelection(false)
	probes.check(t, nil)
	if len(w.selected) != 0 || !w.HasText("4 个节点符合条件") || !w.HasText("最多 12 次探测") ||
		!w.HasText("搜索和折叠不缩小范围") || !w.HasText("嵌套策略组") || !w.HasText("不是代理节点") || !w.HasText(testTarget) {
		t.Fatal(w.selected, w.Texts())
	}
	w.click("修改条件")
	w.click("核对候选")
	probes.check(t, nil)
	w.click("确认并自动选择")
	w.awaitText("已请求 Auto → A")
	probes.check(t, map[string]int{"A": 3, "B": 3, "Cloud 1": 3, "Cloud 2": 3})
	if !slices.Equal(w.selected, []string{"Work/A"}) || w.location.Path != "proxy-groups[0].proxies[2]" ||
		w.HasText("内核已确认") || w.HasText("观察到切换") || !w.HasText("均值 40.0 ms · 失败 0/3 · 抖动 0.0 ms") ||
		!w.HasText("本轮选择 · 得分 40.0") || w.HasText("private") || w.HasText("/check") {
		t.Fatal(w.selected, w.location, w.Texts())
	}
	if report := w.model.reports.Peek()["Work"]; report == nil || report.confirmed || report.rows[4].Failures != 3 ||
		report.rows[4].excluded == "" || !strings.Contains(report.rows[4].summary(), "抖动 未知") {
		t.Fatal("failure evidence or status lost", report)
	}
	w.report("Work", "A")
	w.awaitText("内核已确认 Auto → A")
	w.click("关闭")
	w.click("清空搜索")
	w.click("查看Work · A详情")
	if !w.HasText("Auto → A · 自动选择") || !w.HasText("本机选路实测") || !w.HasText("measurement.example.test/…") ||
		!w.HasText("40 ms · 选路") || w.HasText("/check") || !w.Checked("Work · A") {
		t.Fatal(w.Texts())
	}
	w.mounted.Set(false)
	w.Advance(time.Second)
	w.mounted.Set(true)
	w.Advance(time.Second)
	w.click("选路记录")
	w.box("内核已确认 Auto → A")
	w.click("关闭")
	w.click("撤销Work切换")
	w.report("Work", "Auto")
	w.Advance(5 * time.Minute)
	probes.check(t, map[string]int{"A": 3, "B": 3, "Cloud 1": 3, "Cloud 2": 3})
	if !slices.Equal(w.selected, []string{"Work/A", "Work/Auto"}) || string(w.doc.Peek().Raw) != fixture ||
		!w.HasText("A → Auto · 撤销切换") {
		t.Fatal(w.selected, w.Texts())
	}
}

func TestAutomaticSelectionUsesConfirmedFactsAndNoRelaxation(t *testing.T) {
	w, probes := mountMeasured(t)
	w.confirmFacts("B", "US", "Idaho")
	w.click("查看Work策略")
	w.click("自动选择")
	w.fill("自动选择测试目标", testTarget)
	w.fill("固定地区", "us")
	w.fill("固定运营商", "IDAHO")
	w.fill("固定节点", "B")
	w.click("自动选择中转条件")
	w.click(via)
	w.fill("自动选择指定中转", "A")
	w.click("核对候选")
	if !w.HasText("1 个节点符合条件") || !w.HasText("地区 US · 运营商 Idaho（本机确认）") ||
		!w.HasText("固定 B · 地区 us · 运营商 IDAHO · 经 A") {
		t.Fatal(w.Texts())
	}
	probes.check(t, nil)
	w.click("确认并自动选择")
	w.awaitText("保持指定线路")
	w.report("Work", "B")
	w.awaitText("内核已确认 Auto → B")
	w.click("关闭")
	w.click("自动选择")
	w.fill("自动选择测试目标", testTarget)
	w.fill("固定地区", "JP")
	w.click("核对候选")
	if !w.HasText("没有满足全部条件") || !w.HasText("排除 · 地区不符") ||
		!w.HasText("排除 · 地区未知") || w.HasText("确认并自动选择") {
		t.Fatal(w.Texts())
	}
	w.click("取消")
	probes.check(t, map[string]int{"B": 3})
	if !slices.Equal(w.selected, []string{"Work/B"}) {
		t.Fatal(w.selected)
	}
}

func TestAutoNeverControlsKernelGroupsOrAcceptsSecretURL(t *testing.T) {
	w, probes := mountMeasured(t)
	for _, group := range []string{"Auto", "Backups", "Balance"} {
		if _, ok := w.Find("自动选择" + group + "线路"); ok {
			t.Fatal("taking over kernel group", group)
		}
	}
	w.click("自动选择Work线路")
	w.fill("自动选择测试目标", testTarget+"?token=private")
	w.ClickAt(w.box("核对候选").Center())
	w.Advance(time.Second)
	if !w.HasText("查询参数或片段") || w.HasText("确认并自动选择") {
		t.Fatal(w.Texts())
	}
	w.Key(0, ui.KeyEscape)
	w.Advance(time.Second)
	w.reviewSelection(false)
	w.Key(0, ui.KeyEscape)
	w.Advance(time.Minute)
	probes.check(t, nil)
	if len(w.selected) != 0 || w.HasText("private") {
		t.Fatal(w.selected, w.Texts())
	}
}

func TestAutoRepeatUsesActualSwitchTimeAndEndsAtApprovedCount(t *testing.T) {
	w, probes := mountMeasured(t)
	w.reviewSelection(true)
	if !w.HasText("共 3 轮，最多 36 次探测") {
		t.Fatal(w.Texts())
	}
	w.click("确认并自动选择")
	w.awaitText("已请求 Auto → A")
	w.busy.Set(true) // The controller is still applying our own request.
	w.report("Work", "A")
	w.busy.Set(false)
	w.awaitText("30 秒后开始下一轮")
	probes.Lock()
	probes.ms["B"] = 1
	probes.Unlock()
	w.Advance(31 * time.Second)
	w.awaitText("切换未满一分钟")
	if !w.HasText("保持当前线路 A") || !w.HasText("第 2/3 轮") || len(w.selected) != 1 {
		t.Fatal(w.selected, w.Texts())
	}
	w.Advance(31 * time.Second)
	w.awaitText("已请求 A → B")
	w.report("Work", "B")
	w.awaitText("内核已确认 A → B")
	w.Advance(time.Hour)
	probes.check(t, map[string]int{"A": 9, "B": 9, "Cloud 1": 9, "Cloud 2": 9})
	if !w.HasText("第 3/3 轮") || !slices.Equal(w.selected, []string{"Work/A", "Work/B"}) ||
		w.HasText("停止自动选择") {
		t.Fatal(w.selected, w.Texts())
	}
	w.click("撤销切换")
	w.report("Work", "A")
	if !slices.Equal(w.selected, []string{"Work/A", "Work/B", "Work/A"}) {
		t.Fatal(w.selected)
	}
}

func TestAutoCancelWhileMeasuringAndNoLateCommit(t *testing.T) {
	for _, action := range []string{"stop", "escape", "unmount", "focus", "busy", "version", "offline", "choice", "type", "members", "node", "timeout"} {
		t.Run(action, func(t *testing.T) {
			w, backend := mountProbes(t)
			w.click("自动选择Work线路")
			w.fill("自动选择测试目标", testTarget)
			w.fill("固定节点", "B")
			w.click("核对候选")
			w.click("确认并自动选择")
			call := backend.call(t)
			if call.name != "B" || call.group || call.target != testTarget {
				t.Fatal(call)
			}
			switch action {
			case "stop":
				w.click("停止自动选择")
			case "escape":
				w.Key(0, ui.KeyEscape)
			case "unmount":
				w.mounted.Set(false)
			case "focus":
				w.SetWindowActive(false)
			case "busy":
				w.busy.Set(true)
			case "version":
				w.doc.Set(document(t, fixture+"# changed\n"))
			case "offline":
				w.running.Set(false)
			case "choice":
				w.report("Work", "A")
			case "type", "members", "node":
				next := maps.Clone(w.live.Peek())
				g := next["Work"]
				switch action {
				case "type":
					g.Type = "URLTest"
				case "members":
					g.All = slices.Clone(g.All)
					g.All[0] = "Different"
				case "node":
					n := next["B"]
					n.Type = "Direct"
					next["B"] = n
				}
				next["Work"] = g
				w.live.Set(next)
			case "timeout":
				w.Advance(roundTimeout)
			}
			w.Advance(time.Second)
			select {
			case <-call.ctx.Done():
			default:
				t.Fatal("cancellation was not propagated", w.Texts())
			}
			w.mounted.Set(true)
			w.running.Set(true)
			w.SetWindowActive(true)
			w.Advance(5 * time.Minute)
			if len(w.selected) > 0 || len(w.model.samples.Peek()) > 0 || len(w.model.reports.Peek()) > 0 ||
				len(backend.calls) != 0 || w.HasText("77 ms") || w.HasText("确认并自动选择") {
				t.Fatal("late measurement, restart or stale approval", w.selected, w.Texts())
			}
		})
	}
}

func TestAutoStopAndConfirmationTimeoutPreventFurtherRounds(t *testing.T) {
	for _, action := range []string{"stop", "timeout", "mismatch", "close", "unmount", "focus"} {
		t.Run(action, func(t *testing.T) {
			w, probes := mountMeasured(t)
			w.reviewSelection(true)
			w.click("确认并自动选择")
			w.awaitText("已请求 Auto → A")
			switch action {
			case "stop":
				w.click("停止自动选择")
				w.report("Work", "A")
				w.awaitText("内核已确认 Auto → A")
			case "timeout":
				w.Advance(25 * time.Second)
				w.awaitText("未取得本次切换的内核确认")
			case "mismatch":
				w.report("Work", "B")
				w.awaitText("未取得本次切换的内核确认")
			default:
				w.report("Work", "A")
				w.awaitText("30 秒后开始下一轮")
				switch action {
				case "close":
					w.Key(0, ui.KeyEscape)
				case "unmount":
					w.mounted.Set(false)
				case "focus":
					w.SetWindowActive(false)
				}
			}
			w.Advance(4 * time.Minute)
			probes.check(t, map[string]int{"A": 3, "B": 3, "Cloud 1": 3, "Cloud 2": 3})
			if !slices.Equal(w.selected, []string{"Work/A"}) {
				t.Fatal(w.selected)
			}
		})
	}
}

func TestAutoRecheckOnApprovalAndNoFallbackOnProbeFailure(t *testing.T) {
	w, probes := mountMeasured(t)
	w.reviewSelection(false)
	w.report("Work", "A")
	if !w.HasText("本次授权已停止") || w.HasText("确认并自动选择") {
		t.Fatal(w.Texts())
	}
	w.click("关闭")
	probes.check(t, nil)
	w.click("筛选代理线路")
	w.fill("指定线路", "Cloud 2")
	w.reviewSelection(false)
	if !w.HasText("固定 Cloud 2") || !w.HasText("1 个节点符合条件") {
		t.Fatal("explicit filters dropped", w.Texts())
	}
	w.click("确认并自动选择")
	w.awaitText("没有可用候选，未切换")
	w.Advance(time.Hour)
	probes.check(t, map[string]int{"Cloud 2": 3})
	if len(w.selected) != 0 || w.HasText("private controller") || w.HasText("/check") || !w.HasText("未放宽限制") {
		t.Fatal(w.selected, w.Texts())
	}
}
