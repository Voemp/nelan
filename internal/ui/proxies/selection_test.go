package proxies

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"nelan/internal/mihomo"
	"nelan/internal/subscription"
)

const testTarget = "https://measurement.example.test/check"

func TestSelectionScopeEvidenceOrderAndConstraints(t *testing.T) {
	d := document(t, strings.Replace(fixture, "[B, Auto, A, DIRECT]", "[B, Auto, A, A, DIRECT, Loose]", 1))
	c := indexDocument(d, snapshot())
	facts := localFacts{
		c.nodes["A"].Location: {Region: "JP", Carrier: "ISP", Verified: true},
		c.nodes["B"].Location: {Region: "US", Carrier: "ISP", Verified: true},
	}
	for _, tc := range []struct {
		policy subscription.Policy
		want   string
	}{
		{subscription.Policy{}, "B|A|Cloud 2|Cloud 1"},
		{subscription.Policy{NoRelay: true}, "A"},
		{subscription.Policy{Via: "A"}, "B"},
		{subscription.Policy{Region: "jp", Carrier: "isp"}, "A"},
		{subscription.Policy{Fixed: "Cloud 2"}, "Cloud 2"},
		{subscription.Policy{Fixed: "Cloud 1", NoRelay: true}, ""},
		{subscription.Policy{Region: "JP", Via: "A"}, ""},
		{subscription.Policy{Fixed: "B", Carrier: "other"}, ""},
		{subscription.Policy{Fixed: "DIRECT"}, ""},
		{subscription.Policy{Fixed: "Auto"}, ""},
		{subscription.Policy{Fixed: "Loose"}, ""},
	} {
		plan := c.scope("Work", tc.policy, facts)
		var eligible []string
		for _, r := range plan.items {
			if r.excluded == "" {
				eligible = append(eligible, r.Name)
			}
		}
		if strings.Join(eligible, "|") != tc.want || plan.eligible != len(eligible) || len(plan.items) != 7 {
			t.Fatalf("%+v: %v, want %s", tc.policy, eligible, tc.want)
		}
	}
	for _, group := range []string{"Auto", "Backups", "Balance", "Removed", ""} {
		if c.scope(group, subscription.Policy{}, nil) != nil {
			t.Errorf("attempted to control %q", group)
		}
	}
	plan := c.scope("Work", subscription.Policy{}, facts)
	if !plan.valid(c, facts, "Auto") || plan.valid(c, nil, "Auto") || plan.valid(c, facts, "A") ||
		plan.valid(indexDocument(document(t, fixture), snapshot()), facts, "Auto") {
		t.Fatal("did not bind scope to document, confirmed local facts and current selection")
	}
	for _, g := range []mihomo.Proxy{
		{Type: "Selector", Now: "missing", All: plan.members},
		{Type: "Selector", All: plan.members},
		{Type: "URLTest", Now: "Auto", All: plan.members},
		{Now: "Auto", All: plan.members},
		{Type: "Selector", Now: "Auto", All: []string{"Auto", "B"}},
	} {
		next := snapshot()
		next["Work"] = g
		if plan.valid(indexDocument(d, next), facts, "Auto") {
			t.Errorf("scope survived a group change: %+v", g)
		}
	}
}

func TestMeasureOrderedSuccessFailureAndJitter(t *testing.T) {
	c := indexDocument(document(t, fixture), snapshot())
	plan := c.scope("Work", subscription.Policy{}, nil)
	var mu sync.Mutex
	calls := map[string]int{}
	rows := plan.measure(t.Context(), testTarget, func(ctx context.Context, name, target string, group bool) (map[string]time.Duration, error) {
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > sampleTimeout || target != testTarget || group {
			t.Errorf("wrong call %s, %q, group %t, timeout %v", name, target, group, deadline)
		}
		mu.Lock()
		k := calls[name]
		calls[name]++
		mu.Unlock()
		var ms int
		switch name {
		case "A":
			ms = []int{70, 80, 90}[k]
		case "B":
			ms = []int{1, 130, 1}[k]
		case "Cloud 1":
			ms = []int{1, 0, 11}[k]
		case "Cloud 2":
			switch k {
			case 0:
				return map[string]time.Duration{"wrong": time.Millisecond}, nil
			case 1:
				return nil, errors.New("controller details")
			default:
				ms = 1
			}
		default:
			t.Errorf("tested excluded node %q", name)
		}
		return map[string]time.Duration{name: time.Duration(ms) * time.Millisecond}, nil
	}, nil)
	if !maps.Equal(calls, map[string]int{"A": 3, "B": 3, "Cloud 1": 3, "Cloud 2": 3}) {
		t.Fatal(calls)
	}
	choice := plan.choose(time.Unix(1, 0), subscription.Selection{Name: "Auto"}, rows)
	if choice.Name != "A" || rows[2].score != 95 || rows[0].Jitter != 129*time.Millisecond ||
		rows[4].Available || !strings.Contains(rows[4].summary(), "失败 2/3 · 抖动 未知") ||
		!strings.Contains(rows[5].summary(), "均值 6.0 ms · 失败 1/3 · 抖动 10.0 ms") {
		t.Fatalf("choice %+v rows %+v", choice, rows)
	}
	for _, row := range plan.items {
		if row.Samples != 0 || row.Available {
			t.Fatal("modified approved scope while probing")
		}
	}
}

func TestMeasureCappedWorkersCancellationAndDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		live := snapshot()
		g := live["Work"]
		g.All = slices.Clone(g.All)
		for i := range 24 {
			name := fmt.Sprintf("provider %d", i)
			g.All = append(g.All, name)
			live[name] = mihomo.Proxy{Type: "VMess"}
		}
		live["Work"] = g
		c := indexDocument(document(t, fixture), live)
		plan := c.scope("Work", subscription.Policy{}, nil)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var calls atomic.Int64
		stall := func(ctx context.Context, name, _ string, _ bool) (map[string]time.Duration, error) {
			calls.Add(1)
			<-ctx.Done()
			return map[string]time.Duration{name: time.Millisecond}, nil
		}
		results := make(chan []candidate, 1)
		go func() { results <- plan.measure(ctx, testTarget, stall, nil) }()
		synctest.Wait()
		if calls.Load() != probeWorkers {
			t.Fatal("incorrect concurrency", calls.Load())
		}
		cancel()
		if rows := <-results; rows != nil || calls.Load() != probeWorkers {
			t.Fatal("workers kept probing after cancellation")
		}
		one := c.scope("Work", subscription.Policy{Fixed: "A"}, nil)
		start := time.Now()
		rows := one.measure(t.Context(), testTarget, stall, nil)
		choice := one.choose(time.Now(), subscription.Selection{Name: "B"}, rows)
		if time.Since(start) != samplesPerNode*sampleTimeout || choice.Name != "" ||
			rows[2].Failures != 3 || !strings.Contains(rows[2].summary(), "均值 未知") {
			t.Fatal("late reply accepted", choice, rows[2])
		}
	})
}
