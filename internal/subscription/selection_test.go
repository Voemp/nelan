package subscription

import (
	"testing"
	"time"
)

func TestExclusionBeforeProbingMatchesChoose(t *testing.T) {
	o := Observation{Name: "JP ISP", Type: "VMess", RelayUnknown: true,
		Available: true, Samples: 3, Latency: time.Millisecond}
	for _, tc := range []struct {
		policy Policy
		reason string
	}{
		{Policy{}, ""},
		{Policy{Region: "JP"}, "地区未知"},
		{Policy{Carrier: "ISP"}, "运营商未知"},
		{Policy{NoRelay: true}, "中转未知"},
		{Policy{Via: "hub"}, "中转未知"},
		{Policy{Fixed: "other"}, "已固定其他线路"},
	} {
		pre := tc.policy.Exclusion(o)
		result, err := Choose(time.Unix(1, 0), tc.policy, []Observation{o}, Selection{})
		if pre != tc.reason || result.Candidates[0].Excluded != pre || (err != nil) != (pre != "") {
			t.Errorf("policy %+v: before %q, after %+v (%v)", tc.policy, pre, result, err)
		}
	}
	for _, proto := range []string{"Direct", "PassRule", "RejectDrop", "Compatible"} {
		o.Type = proto
		if reason := (Policy{}).Exclusion(o); reason != "不属于可选代理" {
			t.Errorf("policy admitted %q: %q", proto, reason)
		}
	}
}

func TestChooseNeverRelaxesPolicy(t *testing.T) {
	now := time.Unix(200, 0)
	valid := Observation{Name: "A", Facts: Facts{"JP", "ISP", true}, Available: true, Latency: time.Second, Samples: 10, Relay: "hub"}
	other := valid
	other.Name = "JP ISP B"
	other.Latency = time.Millisecond
	unknown := other
	unknown.Facts.Verified = false
	p := Policy{Region: "JP", Carrier: "ISP", Via: "hub"}
	got, err := Choose(now, p, []Observation{unknown, valid}, Selection{})
	if err != nil || got.Name != "A" || got.Candidates[0].Excluded != "地区未知" {
		t.Fatalf("%+v %v", got, err)
	}
	for _, policy := range []Policy{{Fixed: "missing"}, {Region: "HK"}, {Carrier: "other"}, {NoRelay: true}, {Via: "another"}} {
		got, err = Choose(now, policy, []Observation{valid}, got)
		if err == nil || got.Name != "" || got.Reason == "" || got.Candidates[0].Excluded == "" {
			t.Fatalf("constraint ignored: %+v", got)
		}
	}
	other.Available = false
	got, err = Choose(now, Policy{Fixed: other.Name}, []Observation{valid, other}, Selection{})
	if err == nil || got.Name != "" {
		t.Fatal("silent fallback")
	}
}

func TestChooseStability(t *testing.T) {
	now := time.Unix(300, 0)
	a := Observation{Name: "A", Available: true, Samples: 10, Latency: 100 * time.Millisecond}
	b := a
	b.Name = "B"
	b.Latency = 90 * time.Millisecond
	previous := Selection{Name: "A", Since: now.Add(-2 * time.Minute)}
	check := func(want string) {
		t.Helper()
		got, err := Choose(now, Policy{}, []Observation{a, b}, previous)
		if err != nil || got.Name != want || got.Reason == "" || len(got.Candidates) != 2 {
			t.Fatalf("want %s, got %+v %v", want, got, err)
		}
		if want == "A" && !got.Since.Equal(previous.Since) {
			t.Error("reset hold-down on every sample")
		}
	}
	check("A")
	b.Latency = 30 * time.Millisecond
	check("B")
	b.Failures = 2
	check("A")
	b.Failures = 0
	b.Jitter = 50 * time.Millisecond
	check("A")
	b.Jitter = 0
	b.Samples = 1
	check("A")
	b.Samples = 10
	previous.Since = now.Add(-20 * time.Second)
	check("A")
	a.Available = false
	check("B")
}
