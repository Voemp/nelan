package inspector

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"nelan/internal/diagnosis"
	"nelan/internal/profile"
	"nelan/internal/traffic"
)

func TestDiagnosisWithNoRecordsOrPermissions(t *testing.T) {
	scope := ui.NewSignal("接管状态未知")
	m := New(Options{Scope: scope.Get})
	tt := window(t, 320, 420, m.Diagnosis)
	requireTexts(t, tt, "暂无可分析的连接", "接管状态未知")
	tap(t, tt, "应用连不上")
	requireTexts(t, tt, "不读取手机进程或系统丢包事件", "未取得请求证据", "无需修改 YAML")
	visible(t, tt, 320, 420, "返回记录", "选择现象")
	render(t, tt, "missing")
	scope.Set("仅应用已有记录")
	tt.Advance(100 * time.Millisecond)
	requireTexts(t, tt, "仅应用已有记录")
	tap(t, tt, "选择现象")
	input(t, tt, "搜索现象", "回送")
	tap(t, tt, diagnosis.Loopback)
	requireTexts(t, tt, "暂停主动重试", "不能证明回送", "无需修改 YAML")
	for _, bad := range []string{"PID ", "已检测到回送", "已确认循环", "启动观察", "授予权限", "UWP", "复测一次"} {
		if tt.HasText(bad) {
			t.Fatalf("fabricated capability or evidence %s in %q", bad, tt.Texts())
		}
	}
	tt.Scroll(ui.Point{X: 180, Y: 290}, 0, 1900)
	tt.Advance(500 * time.Millisecond)
	render(t, tt, "feedback")
	tap(t, tt, "仍然失败")
	requireTexts(t, tt, "用户反馈  ·  仍然失败")
	tap(t, tt, "清除")
	if tt.HasText("用户反馈  ·  仍然失败") {
		t.Fatal("feedback not cleared")
	}
	tap(t, tt, "返回记录")
	requireTexts(t, tt, "暂无可分析的连接")
}

func TestDiagnosisHistoricalReportAndOfflineCorrection(t *testing.T) {
	d := document(t, sample)
	rows := records("history-1")
	rows[0].Down = 0
	rows[0].FirstReturn = time.Time{}
	rows[0].State = traffic.Failed
	rows[0].Reason = "dial tcp docs.example.org:443: i/o timeout"
	all := ui.NewSignalFunc(rows, nil)
	var page string
	var candidate []byte
	m := New(Options{Current: func() *profile.Document { return d }, Records: all.Get, Scope: func() string { return "本机入口" },
		Navigate: func(to string) { page = to }, Preview: func(source string, b []byte) {
			if !strings.Contains(source, "最小修正") {
				t.Fatal(source)
			}
			candidate = b
		}})
	tt := window(t, 320, 420, m.Diagnosis)
	tap(t, tt, "docs.example.org:443")
	waitFor(t, tt, "仅模拟")
	requireTexts(t, tt, "当时配置 history-1", "未设预期", "目标响应未证实", "首个失败  ·  建连超时", "本机入口", "确定事实", "可能原因", "尚不能确定", "下一步")
	visible(t, tt, 320, 420, "另选记录", "原连接", "规则推演")
	if tt.HasText("dial tcp") || tt.HasText("生成最小修正") {
		t.Fatal(tt.Texts())
	}
	render(t, tt, "diagnosis")
	tt.Resize(430, 790)
	tt.SetDark(true)
	tt.Advance(300 * time.Millisecond)
	tap(t, tt, "选择预期出口")
	tap(t, tt, "开发")
	waitFor(t, tt, "生成最小修正")
	requireTexts(t, tt, "实际出口链未包含预期项", "目标响应未证实")
	tap(t, tt, "收藏预期")
	requireTexts(t, tt, "已收藏目标", "仅本次使用")
	render(t, tt, "diagnosis-dark")
	tap(t, tt, "生成最小修正")
	waitFor(t, tt, "预览修正")
	requireTexts(t, tt, "候选路径", "1 个收藏中")
	tap(t, tt, "预览修正")
	if len(candidate) == 0 || bytes.Equal(candidate, d.Raw) || string(d.Raw) != sample {
		t.Fatal("missing or applied candidate")
	}
	if all.Peek()[0].Version != "history-1" || len(all.Peek()) != len(rows) {
		t.Fatal("history rewritten")
	}
	tap(t, tt, "规则推演")
	if page != "rules" || m.expected.Peek() != "开发" || m.historyID.Peek() != "first" {
		t.Fatal(page)
	}
	tap(t, tt, "原连接")
	if page != "connections" || m.selected.Peek() != "first" {
		t.Fatal(page)
	}
	tap(t, tt, "另选记录")
	tap(t, tt, "stream.example.net:53")
	waitFor(t, tt, "域名解析超时")
	requireTexts(t, tt, "拨号尝试", "未设预期")
	if tt.HasText("实际出口链包含预期项") || tt.HasText("生成最小修正") {
		t.Fatal(tt.Texts())
	}
	all.Set(nil)
	tt.Advance(100 * time.Millisecond)
	requireTexts(t, tt, "原记录已移出", "暂无可分析的连接")
}

func TestDiagnosisWithoutConfigurationKeepsEvidence(t *testing.T) {
	all := records("historic")
	all[0].Reason = "private freeform message"
	m := New(Options{Records: func() []traffic.Record { return all }})
	m.Inspect("first")
	tt := window(t, 340, 490, m.Diagnosis)
	requireTexts(t, tt, "尚无生效配置", "内核记录到回传", "DomainSuffix,example.org", "historic")
	if tt.HasText("private freeform") || tt.HasExactText(diagnosis.Responded) || tt.HasText("生成最小修正") {
		t.Fatal(tt.Texts())
	}
}

func TestInspectorHostPageLifecycle(t *testing.T) {
	page := ui.NewSignal("connections")
	d := ui.NewSignal(document(t, sample))
	all := ui.NewSignalFunc(records(d.Peek().Version), nil)
	m := New(Options{Dir: t.TempDir(), Records: all.Get, Current: d.Get, Navigate: page.Set})
	tt := window(t, 360, 650, func() {
		ui.DynamicOn(page.Get, func(p string) {
			switch p {
			case "connections":
				m.Connections()
			case "diagnostics":
				m.Diagnosis()
			case "rules":
				m.Rules()
			}
		})
	})
	tap(t, tt, "活跃")
	tap(t, tt, "docs.example.org:443")
	tap(t, tt, "诊断")
	waitFor(t, tt, "仅模拟")
	tap(t, tt, "选择预期出口")
	tap(t, tt, "开发")
	tap(t, tt, "收藏预期")
	waitFor(t, tt, "已收藏目标")
	tap(t, tt, "规则推演")
	waitFor(t, tt, "当前推演")
	requireTexts(t, tt, "历史命中", "开发")
	tap(t, tt, "查看原记录")
	requireTexts(t, tt, "当时路径")
	tap(t, tt, "返回列表")
	requireTexts(t, tt, "1 条")
	if tt.HasText("stream.example.net") {
		t.Fatal("lost state on return")
	}
	m.Inspect("first")
	tt.Advance(50 * time.Millisecond)
	tap(t, tt, "诊断")
	waitFor(t, tt, "与预期不同")
	for i := range 8 {
		page.Set("rules")
		tt.Advance(time.Millisecond)
		page.Set("diagnostics")
		tt.Advance(time.Millisecond)
		if i%2 == 0 {
			d.Set(document(t, "# updated\n"+sample))
		} else {
			d.Set(document(t, sample))
		}
		tt.Advance(time.Millisecond)
	}
	waitFor(t, tt, "与预期不同")
	waitFor(t, tt, "仅模拟")
	if len(all.Peek()) != 3 {
		t.Fatal("diagnostics altered records")
	}
}
