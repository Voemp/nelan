package diagnosis

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"nelan/internal/traffic"
)

func failedRecord() traffic.Record {
	return traffic.Record{
		ID: "core/f/10", Seen: time.Unix(200, 0), State: traffic.Failed,
		Device: "A", Entry: "SOCKS", Network: "tcp", Host: "docs.test", Port: "443",
		Version: "old", Rule: "DomainSuffix", Payload: "test", Chain: []string{"DIRECT"},
		Reason: "dial tcp 192.0.2.1:443: i/o timeout",
	}
}

func TestHistoricalRouteAndResponseAreIndependent(t *testing.T) {
	r := failedRecord()
	p := Analyze(r, "开发")
	if p.Source.Device != "A" || p.Source.Version != "old" || p.Source.ID != r.ID || p.Source.At != r.Seen ||
		p.Route.Verdict != RouteDiffers || p.Route.Rule != "DomainSuffix,test" ||
		p.FirstFailure != "建连超时" || p.LastConfirmed != "内核已选择出口" ||
		p.Reachability != ResponseUnknown || len(p.Hypotheses) == 0 || len(p.Unknowns) == 0 || len(p.Next) == 0 {
		t.Fatalf("unexpected evidence: %+v", p)
	}
	r.Chain[0] = "other"
	if p.Route.Node != "DIRECT" {
		t.Fatal("report changed with the input")
	}
	if got := Analyze(r, "").Route.Verdict; got != NoExpectation {
		t.Fatal(got)
	}
	r.Chain = nil
	if got := Analyze(r, "指定节点").Route.Verdict; got != RouteUnknown {
		t.Fatal(got)
	}
	r.State, r.Chain, r.Up = traffic.Ended, []string{"出口", "开发", "手选"}, 120
	p = Analyze(r, "开发")
	if p.Route.Verdict != RouteMatches || p.Route.Group != "手选" || p.Route.Path != "手选  →  开发  →  出口" ||
		p.Reachability != ResponseUnknown || p.FirstFailure != "" || r.Node() != "出口" {
		t.Fatalf("upload is not a response: %+v", p)
	}
	r.Down = 1
	if p = Analyze(r, ""); p.Reachability != ReturnObserved || !strings.Contains(strings.Join(p.Unknowns, ""), "另一台设备") {
		t.Fatalf("return is not delivery: %+v", p)
	}
}

func TestFailureTypesStayConservative(t *testing.T) {
	for _, tc := range []struct{ reason, want string }{
		{"DNS", "域名解析失败"},
		{"lookup api.test on 192.0.2.1: no such host", "域名解析失败"},
		{"lookup api.test: i/o timeout", "域名解析超时"},
		{"dial tcp: lookup api.test: i/o timeout", "域名解析超时"},
		{"DNS 解析超时", "域名解析超时"},
		{"timeout", "超时"},
		{"连接超时", "建连超时"},
		{"连接被拒绝", "连接被拒绝"},
		{"目标不可达", "内核报告目标不可达"},
		{"reset", "连接被重置"},
		{"dial", "拨号失败"},
		{"access session expired", "安全接入会话失效"},
		{"timeout.test failed", "内核报告连接失败"},
		{"dns.test: unexpected EOF", "内核报告连接失败"},
		{"https://secret@private.test/?token=secret", "内核报告连接失败"},
		{"", "内核报告连接失败"},
	} {
		r := failedRecord()
		r.Reason = tc.reason
		r.Device, r.Version, r.Entry, r.Rule, r.Chain = "", "", "", "", nil
		p := Analyze(r, "")
		data, err := json.Marshal(p)
		if err != nil || strings.Contains(string(data), "secret") || p.FirstFailure != tc.want ||
			p.Route.Rule != "" || len(p.Next) == 0 || p.Source.Version != "" || p.Source.Device != "" {
			t.Errorf("%q: %+v", tc.reason, p)
		}
	}
	if p := Analyze(traffic.Record{}, "开发"); len(p.Facts) != 0 || p.Route.Verdict != RouteUnknown || len(p.Unknowns) == 0 {
		t.Fatalf("no record: %+v", p)
	}
}

func TestVerificationRequiresEvidenceOfANewCheck(t *testing.T) {
	old := failedRecord()
	fresh := old
	fresh.ID, fresh.State, fresh.Seen = "core/c/11", traffic.Active, old.Seen.Add(time.Second)
	fresh.Version, fresh.Chain = "new", []string{"node", "开发"}
	v := Verify(old, "开发", CheckResult{Record: fresh, Connected: true})
	if v.Route.Verdict != RouteMatches || v.Source.Version != "new" || v.Reachability != ConnectedOnly {
		t.Fatalf("routing can recover without a response: %+v", v)
	}
	v = Verify(old, "开发", CheckResult{Responded: true})
	if v.Reachability != Responded || v.Route.Verdict != RouteUnknown || v.Source.ID != "" {
		t.Fatalf("response without a correlated path: %+v", v)
	}
	for _, change := range []func(*traffic.Record){
		func(r *traffic.Record) { r.ID = old.ID },
		func(r *traffic.Record) { r.ID = "" },
		func(r *traffic.Record) { r.Seen = old.Seen },
		func(r *traffic.Record) { r.Host = "elsewhere.test" },
		func(r *traffic.Record) { r.Port = "80" },
		func(r *traffic.Record) { r.Network = "udp" },
	} {
		other := fresh
		change(&other)
		v := Verify(old, "开发", CheckResult{Record: other})
		if v.Source.ID != "" || v.Route.Verdict != RouteUnknown || v.Reachability != ResponseUnknown {
			t.Fatalf("reused or unrelated record: %+v", v)
		}
	}
}
