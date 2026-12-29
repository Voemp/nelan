package inspector

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"nelan/internal/diagnosis"
	"nelan/internal/traffic"
)

func TestEvidenceOnlyBindsMatchingVersions(t *testing.T) {
	d := document(t, sample)
	rows := records(d.Version)
	if line := observed(rows[0]).line(d); line != 7 {
		t.Fatal(line)
	}
	if line := observed(rows[1]).line(d); line != 0 {
		t.Fatal(line)
	}
	if p := nodeFor(d, rows[2]); p.Type != "socks5" || p.Port != 1080 {
		t.Fatal(p)
	}
	rows[2].Version = "older"
	if p := nodeFor(d, rows[2]); p.Name != "" {
		t.Fatal(p)
	}
	duplicate := document(t, sample+"  - DOMAIN-SUFFIX,example.org,DIRECT\n")
	rows[0].Version = duplicate.Version
	if line := observed(rows[0]).line(duplicate); line != 0 {
		t.Fatalf("duplicate misattributed to %d", line)
	}
	q, err := recordQuery(rows[0])
	if err != nil || q.Host != "docs.example.org" || q.IP != "192.0.2.2" || q.Process != "阅读" || q.Network != "TCP" || q.InType != "TUN" {
		t.Fatal(q, err)
	}
	if report := reportFor(rows[1], "开发"); report.Route.Verdict != diagnosis.RouteUnknown || report.FirstFailure != "域名解析超时" {
		t.Fatal(report)
	}
	q, err = recordQuery(traffic.Record{Host: "example.org", Network: "other", Entry: "自定义"})
	if err != nil || q.Network != "" || q.Process != "" || q.InType != "" {
		t.Fatal(q, err)
	}
}

func TestConnectionsTouchDetailAndNavigation(t *testing.T) {
	d := ui.NewSignal(document(t, sample))
	all := ui.NewSignalFunc(records(d.Peek().Version), nil)
	var page string
	var line int
	m := New(Options{Current: d.Get, Records: all.Get, Locate: func(n int) { line = n }, Navigate: func(v string) { page = v }})
	tt := window(t, 320, 420, m.Connections)
	visible(t, tt, 320, 420, "应用、目标、IP 或出口", "筛选", "全部", "已结束", "失败", "连接列表")
	render(t, tt, "connections")
	tap(t, tt, "docs.example.org:443")
	requireTexts(t, tt, "返回列表", "当时路径", "定位命中规则 · 第 7 行", "内核记录到回传")
	visible(t, tt, 320, 420, "返回列表", "规则推演", "诊断", "路径", "回程")
	render(t, tt, "route")
	tt.Resize(390, 710)
	tt.Advance(200 * time.Millisecond)
	click(t, tt, "定位命中规则 · 第 7 行")
	if line != 7 {
		t.Fatal(line)
	}
	d.Set(document(t, "# moved\n"+sample))
	tt.Advance(250 * time.Millisecond)
	if tt.HasText("定位命中规则") {
		t.Fatal("stale document line remained active")
	}
	requireTexts(t, tt, "无法唯一对应", "DomainSuffix,example.org", "DIRECT")
	tap(t, tt, "时序")
	requireTexts(t, tt, "12:05:03.000", "首次采样")
	tap(t, tt, "回程")
	requireTexts(t, tt, "8.0 KB", "未取得证据")
	updated := slices.Clone(all.Peek())
	updated[0].Down = 16384
	all.Set(updated)
	tt.Advance(180 * time.Millisecond)
	requireTexts(t, tt, "16.0 KB")
	tap(t, tt, "规则推演")
	if page != "rules" || m.query.Peek().Host != "docs.example.org" {
		t.Fatal(page, m.query.Peek())
	}
	tap(t, tt, "诊断")
	if page != "diagnostics" {
		t.Fatal(page)
	}
	tap(t, tt, "返回列表")
	tap(t, tt, "失败")
	tap(t, tt, "stream.example.net:53")
	requireTexts(t, tt, "域名解析超时", "拨号尝试", "旧版-v8")
	tap(t, tt, "返回列表")
	if tt.HasText("docs.example.org:443") {
		t.Fatal("lost filter")
	}
	m.Inspect("third")
	tt.Advance(200 * time.Millisecond)
	if page != "connections" {
		t.Fatal(page)
	}
	tap(t, tt, "协议")
	requireTexts(t, tt, "无法确认代理协议")
	d.Set(document(t, sample))
	tt.Advance(200 * time.Millisecond)
	requireTexts(t, tt, "SOCKS5", "1080", "192.0.2.1")
	tap(t, tt, "定位节点定义")
	if line != 3 {
		t.Fatal(line)
	}
	all.Set(nil)
	tt.Advance(200 * time.Millisecond)
	requireTexts(t, tt, "记录已不在列表中")
	if tt.HasText("文档节点") {
		t.Fatal("stale record")
	}
	tap(t, tt, "返回列表")
	tap(t, tt, "应用连不上")
	if page != "diagnostics" || !m.manual.Peek() {
		t.Fatal(page)
	}
}

func TestConnectionsFilterAndLargeList(t *testing.T) {
	rows := records("v2")
	for i := range 8000 {
		rows = append(rows, traffic.Record{ID: fmt.Sprint(i), Host: fmt.Sprintf("r%d.test", i), State: traffic.Active, Device: "手机", Network: "tcp"})
	}
	m := New(Options{Records: func() []traffic.Record { return rows }})
	tt := window(t, 430, 790, m.Connections)
	tt.SetDark(true)
	tt.Advance(300 * time.Millisecond)
	render(t, tt, "connections-dark")
	if n := len(tt.Texts()); n > 240 {
		t.Fatalf("non-virtual list with %d texts", n)
	}
	from, to := ui.Point{X: 130, Y: 580}, ui.Point{X: 130, Y: 330}
	tt.FingerDown(from)
	tt.FingerMove(to)
	tt.FingerUp(to)
	tt.Advance(2 * time.Second)
	if m.selected.Peek() != "" || ui.Untrack(m.connections.scroll.Y) <= 0 {
		t.Fatalf("swipe selected %q or failed to scroll", m.selected.Peek())
	}
	input(t, tt, "应用、目标、IP 或出口", "docs")
	requireTexts(t, tt, "2 条")
	click(t, tt, "筛选")
	click(t, tt, "选择设备")
	click(t, tt, "手机")
	click(t, tt, "选择入口")
	click(t, tt, "TUN")
	tap(t, tt, "TCP")
	click(t, tt, "完成")
	requireTexts(t, tt, "已筛选", "docs.example.org", "2 条")
	click(t, tt, "已筛选")
	click(t, tt, "重置所有筛选")
	requireTexts(t, tt, "8003 条")
	input(t, tt, "应用、目标、IP 或出口", "r4444.test")
	tap(t, tt, "r4444.test")
	if m.selected.Peek() != "4444" {
		t.Fatal(m.selected.Peek(), strings.Join(tt.Texts(), " "))
	}
}

func TestConnectionsEmpty(t *testing.T) {
	m := New(Options{})
	tt := window(t, 320, 420, m.Connections)
	requireTexts(t, tt, "暂无连接记录")
	m.Inspect("expired")
	tt.Advance(16 * time.Millisecond)
	requireTexts(t, tt, "记录已不在列表中")
}
