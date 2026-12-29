package inspector

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"nelan/internal/profile"
	"nelan/internal/traffic"
)

func TestRelatedUsesUniqueEvidenceAndLineTotals(t *testing.T) {
	d := document(t, `rules: ["DOMAIN-SUFFIX,example.org,DIRECT", "DOMAIN-SUFFIX,example.org,REJECT", "MATCH,DIRECT"]
`)
	makeRow := func(id, version, route string) traffic.Record {
		r := traffic.Record{ID: id, Host: id + ".example.org", Network: "tcp", State: traffic.Ended, Rule: "DomainSuffix", Payload: "EXAMPLE.ORG", Version: version}
		if route != "" {
			r.Chain = []string{route}
		}
		return r
	}
	all := ui.NewSignalFunc([]traffic.Record{makeRow("older", "old", "DIRECT"), makeRow("ambiguous", d.Version, ""), makeRow("other", d.Version, "REJECT")}, nil)
	var page string
	m := New(Options{Current: func() *profile.Document { return d }, Records: all.Get, Hits: func() map[int]uint64 { return map[int]uint64{1: 27} }, Navigate: func(v string) { page = v }})
	tt := window(t, 320, 420, m.Rules)
	waitFor(t, tt, "行合计 27 次")
	tap(t, tt, "查看第 1 条规则")
	tap(t, tt, "查看命中记录")
	requireTexts(t, tt, "暂无可关联记录")
	all.Set(append(slices.Clone(all.Peek()), makeRow("unique", d.Version, "DIRECT")))
	tt.Advance(100 * time.Millisecond)
	requireTexts(t, tt, "unique.example.org")
	for _, other := range []string{"older", "other", "ambiguous"} {
		if tt.HasText(other + ".example.org") {
			t.Fatal(tt.Texts())
		}
	}
	tap(t, tt, "返回规则")
	tap(t, tt, "查看命中记录")
	tap(t, tt, "unique.example.org")
	if page != "connections" || m.selected.Peek() != "unique" {
		t.Fatal(page, m.selected.Peek())
	}
}

func TestLateRuleAndLongMetadata(t *testing.T) {
	d := document(t, sample)
	r := records(d.Version)[0]
	r.Rule, r.Payload = "", ""
	r.Host = strings.Repeat("x", 63) + "." + strings.Repeat("y", 60) + ".example.org"
	r.SourceIP, r.SourcePort = "2001:db8:0:0:1:2:3:4", "21500"
	r.App = strings.Repeat("应用程序名称", 12)
	r.ID = strings.Repeat("streamID", 13)
	q, err := recordQuery(r)
	if err != nil || q.SourceIP != "2001:db8::1:2:3:4" || q.SourcePort != 21500 {
		t.Fatal(q, err)
	}
	all := ui.NewSignalFunc([]traffic.Record{r}, nil)
	line := 0
	m := New(Options{Current: func() *profile.Document { return d }, Records: all.Get, Locate: func(n int) { line = n }})
	m.Inspect(r.ID)
	tt := window(t, 320, 420, m.Connections)
	requireTexts(t, tt, "无法唯一对应")
	if rect, ok := tt.Find(r.Target()); !ok || rect.X+rect.W > 308 {
		t.Errorf("unbounded title %+v", rect)
	}
	if rect, ok := tt.Find(r.App); !ok || rect.H < 42 || rect.X+rect.W > 320 {
		t.Fatalf("app label not wrapped %+v", rect)
	}
	render(t, tt, "long-record")
	r.Rule, r.Payload = "DomainSuffix", "example.org"
	all.Set([]traffic.Record{r})
	tt.Advance(100 * time.Millisecond)
	requireTexts(t, tt, "定位命中规则 · 第 7 行")
	r.Rule, r.Payload = "Match", ""
	all.Set([]traffic.Record{r})
	tt.Advance(100 * time.Millisecond)
	requireTexts(t, tt, "定位命中规则 · 第 10 行")
	if tt.HasText("第 7 行") || line != 0 {
		t.Fatal("stale or automatic location", line, tt.Texts())
	}
	tap(t, tt, "协议")
	requireTexts(t, tt, "[2001:db8:0:0:1:2:3:4]:21500", "直连由执行设备")
	if rect, ok := tt.Find(r.Target()); !ok || rect.X+rect.W > 320 {
		t.Fatalf("long endpoint outside viewport %+v", rect)
	}
}

func TestListRestoresScrollAndDoesNotFreezeRows(t *testing.T) {
	records := make([]traffic.Record, 200)
	for i := range records {
		records[i] = traffic.Record{ID: fmt.Sprint(i), Host: fmt.Sprintf("r%d.test", i), State: traffic.Active, Network: "TCP"}
	}
	all := ui.NewSignalFunc(records, nil)
	m := New(Options{Records: all.Get})
	tt := window(t, 320, 420, m.Connections)
	m.connections.scroll.ScrollTo(0, 78*70)
	tt.Advance(100 * time.Millisecond)
	changed := slices.Clone(all.Peek())
	changed[70].App = "补齐应用"
	changed[70].Down = 2048
	changed[70].State = traffic.Ended
	all.Set(changed)
	tt.Advance(100 * time.Millisecond)
	requireTexts(t, tt, "补齐应用", "2.0 KB")
	tap(t, tt, "r70.test")
	tap(t, tt, "时序")
	tap(t, tt, "返回列表")
	requireTexts(t, tt, "r70.test")
	if pos := ui.Untrack(m.connections.scroll.Y); pos != 78*70 {
		t.Fatal("list position", pos)
	}
	tap(t, tt, "r70.test")
	requireTexts(t, tt, "内核与采样时间")
}
