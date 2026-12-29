package tunguard

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

type mockHost struct {
	state Snapshot
	err   error
	calls int
}

func (h *mockHost) probe(context.Context) (Snapshot, error) {
	h.calls++
	return h.state, h.err
}

func original(platform string) Snapshot {
	s := Snapshot{
		Platform: platform, CanConfigure: true,
		Interfaces: []Interface{
			{Name: "lo", Index: 1, Up: true, Addresses: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/8")}},
			{Name: "Ethernet", Index: 7, Up: true, Addresses: []netip.Prefix{netip.MustParsePrefix("192.0.2.77/24")}},
		},
		Routes: []Route{
			{Prefix: netip.MustParsePrefix("0.0.0.0/0"), Gateway: netip.MustParseAddr("192.0.2.1"), Index: 7, Metric: 11},
			{Prefix: netip.MustParsePrefix("192.0.2.0/24"), Index: 7},
		},
	}
	if platform == "linux" {
		for i := range s.Routes {
			s.Routes[i].Table = 254
		}
		s.Rules = []Rule{{Priority: 0, Table: 255}, {Priority: 32766, Table: 254}, {Priority: 32767, Table: 253}}
	}
	return s
}

func (h *mockHost) activate(t *testing.T, path string) {
	t.Helper()
	j, found, err := readRecord(path)
	if err != nil || !found || j.Observed != nil {
		t.Fatalf("sidecar started without prepared log: %+v, %v", j, err)
	}
	s := &h.state
	dev := Interface{Name: j.Plan.Device, Index: 28, Identity: 999, Up: true, Tunnel: true,
		Addresses: slices.Concat(j.Plan.Inet4Address, j.Plan.Inet6Address)}
	s.Interfaces = append(s.Interfaces, dev)
	s.Routes = append(s.Routes, Route{Prefix: j.Plan.Inet4Address[0].Masked(), Index: dev.Index, Identity: dev.Identity})
	for _, target := range j.Targets {
		addr := j.Plan.Inet4Address[0].Addr()
		if target.Addr().Is6() {
			addr = j.Plan.Inet6Address[0].Addr()
		}
		if s.Platform != "darwin" {
			addr = addr.Next()
		}
		r := Route{Prefix: target, Index: dev.Index, Identity: dev.Identity, Gateway: addr}
		if s.Platform == "linux" {
			r.Table = j.Plan.IPRoute2TableIndex
		}
		s.Routes = append(s.Routes, r)
	}
	if s.Platform == "linux" && j.Plan.AutoRoute {
		for _, v6 := range []bool{false, true} {
			if v6 && len(j.Plan.Inet6Address) == 0 {
				continue
			}
			start := j.Plan.IPRoute2RuleIndex
			s.Rules = append(s.Rules,
				Rule{IPv6: v6, Priority: start + 1, Input: dev.Name, Goto: start + 10},
				Rule{IPv6: v6, Priority: start + 2, Table: j.Plan.IPRoute2TableIndex, Signature: "TUN policy"},
				Rule{IPv6: v6, Priority: start + 10})
		}
	}
}

func setup(t *testing.T, platform string) (*Guard, *mockHost, string) {
	t.Helper()
	h := &mockHost{state: original(platform)}
	path := filepath.Join(t.TempDir(), "isolated", "mihomo-tun.json")
	return New(path, h.probe), h, path
}

func assertJournal(t *testing.T, path string, want bool) {
	t.Helper()
	if _, found, err := readRecord(path); err != nil || found != want {
		t.Fatalf("journal found=%t want=%t error=%v", found, want, err)
	}
}

func TestGuardLifecycleAcrossDesktops(t *testing.T) {
	for _, platform := range []string{"windows", "darwin", "linux"} {
		t.Run(platform, func(t *testing.T) {
			ctx := t.Context()
			g, h, path := setup(t, platform)
			p := mustPlan(t, "proxies: [{name: hidden, password: sensitive}]\ntun: {enable: true}")
			if err := g.Recover(ctx); err != nil || h.calls != 0 {
				t.Fatalf("empty recover: %v", err)
			}
			if err := g.Preflight(ctx, p); err != nil {
				t.Fatal(err)
			}
			assertJournal(t, path, false)
			if err := g.Prepare(ctx, p); err != nil {
				t.Fatal(err)
			}
			if h.calls != 2 {
				t.Fatal("Prepare did not recheck the preview")
			}
			data, err := os.ReadFile(path)
			if err != nil || strings.Contains(string(data), "sensitive") || strings.Contains(string(data), "192.0.2.77") || strings.Contains(string(data), "hidden") {
				t.Fatalf("journal collected unrelated data: %s, %v", data, err)
			}
			if err := g.Verify(ctx); !errors.Is(err, ErrUnverified) {
				t.Fatalf("accepted absent device: %v", err)
			}
			other := New(path, h.probe)
			if err := other.Prepare(ctx, p); !errors.Is(err, ErrPending) {
				t.Fatalf("second Prepare: %v", err)
			}
			h.activate(t, path)
			if err := other.Verify(ctx); !errors.Is(err, ErrUnverified) {
				t.Fatalf("different controller adopted session: %v", err)
			}
			if err := g.Verify(ctx); err != nil {
				t.Fatal(err)
			}
			e, ok := g.Evidence()
			want := 1
			if platform == "darwin" {
				want = 8
			}
			if !ok || e.Index != 28 || len(e.Routes) != want || platform == "linux" && len(e.Rules) != 3 {
				t.Fatalf("evidence: %+v", e)
			}
			e.Routes[0].Metric = 99
			if current, _ := g.Evidence(); current.Routes[0].Metric == 99 {
				t.Fatal("evidence aliases public slice")
			}
			if j, _, err := readRecord(path); err != nil || j.Observed == nil || j.Observed.Index != 28 {
				t.Fatalf("verification not recorded: %+v, %v", j, err)
			}
			slices.Reverse(h.state.Routes)
			slices.Reverse(h.state.Rules)
			if err := g.Verify(ctx); err != nil {
				t.Fatalf("order-only change: %v", err)
			}
			if err := g.Recover(ctx); !errors.Is(err, ErrPending) {
				t.Fatalf("claimed live interface released: %v", err)
			}
			assertJournal(t, path, true)
			if _, ok := g.Evidence(); ok {
				t.Fatal("stale observation after recovery attempt")
			}
			h.state = original(platform)
			h.state.CanConfigure = false
			if err := g.Recover(ctx); err != nil {
				t.Fatal(err)
			}
			assertJournal(t, path, false)
			if err := g.Recover(ctx); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPreflightRefusesConflictsWithoutWriting(t *testing.T) {
	for _, tc := range []struct {
		name, platform string
		change         func(*Snapshot)
	}{
		{"duplicate adapter", "windows", func(s *Snapshot) { s.Interfaces[0].Name = "META" }},
		{"occupied address", "linux", func(s *Snapshot) { s.Interfaces[0].Addresses = []netip.Prefix{netip.MustParsePrefix("198.18.0.2/32")} }},
		{"occupied subnet", "darwin", func(s *Snapshot) { s.Routes[1].Prefix = netip.MustParsePrefix("198.18.0.0/15") }},
		{"competing default", "windows", func(s *Snapshot) { s.Interfaces[1].Tunnel = true }},
		{"split default", "windows", func(s *Snapshot) { s.Routes[1].Prefix = netip.MustParsePrefix("0.0.0.0/1") }},
		{"special default", "linux", func(s *Snapshot) { s.Routes[0].Special = true }},
		{"policy table", "linux", func(s *Snapshot) { s.Routes[1].Table = 2022 }},
		{"policy priority", "linux", func(s *Snapshot) { s.Rules = append(s.Rules, Rule{Priority: 9010, IPv6: true}) }},
		{"policy selector", "linux", func(s *Snapshot) { s.Rules = append(s.Rules, Rule{Priority: 123, Table: 2022}) }},
		{"policy jump", "linux", func(s *Snapshot) { s.Rules = append(s.Rules, Rule{Priority: 123, Goto: 9001}) }},
		{"policy device", "linux", func(s *Snapshot) { s.Rules = append(s.Rules, Rule{Output: "Meta"}) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, h, path := setup(t, tc.platform)
			p := mustPlan(t, "tun: {enable: true}")
			if err := g.Preflight(t.Context(), p); err != nil {
				t.Fatal(err)
			}
			tc.change(&h.state)
			if err := g.Prepare(t.Context(), p); !errors.Is(err, ErrConflict) {
				t.Fatalf("did not refuse conflict: %v", err)
			}
			assertJournal(t, path, false)
		})
	}
}

func TestGuardRejectsPartialAndForeignObservations(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Snapshot)
	}{
		{"down", func(s *Snapshot) { s.Interfaces[2].Up = false }},
		{"not tun", func(s *Snapshot) { s.Interfaces[2].Tunnel = false }},
		{"wrong address", func(s *Snapshot) { s.Interfaces[2].Addresses = nil }},
		{"wrong next hop", func(s *Snapshot) { s.Routes[3].Gateway = netip.MustParseAddr("198.18.0.3") }},
		{"missing auto route", func(s *Snapshot) { s.Routes = s.Routes[:3] }},
		{"duplicate auto route", func(s *Snapshot) { s.Routes = append(s.Routes, s.Routes[3]) }},
		{"wrong interface", func(s *Snapshot) { s.Routes[3].Index = 7 }},
		{"physical route replaced", func(s *Snapshot) { s.Routes[0].Metric++ }},
		{"unexpected route", func(s *Snapshot) {
			s.Routes = append(s.Routes, Route{Prefix: netip.MustParsePrefix("10.0.0.0/8"), Index: 28})
		}},
		{"no policy", func(s *Snapshot) { s.Rules = s.Rules[:3] }},
		{"missing loop guard", func(s *Snapshot) { s.Rules[3].Input = "other" }},
		{"external policy", func(s *Snapshot) { s.Rules = append(s.Rules, Rule{Priority: 9003, Table: 123}) }},
		{"unrelated main table lookup", func(s *Snapshot) { s.Rules = append(s.Rules, Rule{Priority: 9003, Table: 254}) }},
		{"wrong family", func(s *Snapshot) { s.Rules = append(s.Rules, Rule{Priority: 9003, IPv6: true}) }},
		{"unrelated output interface", func(s *Snapshot) { s.Rules[4].Output = "eth0" }},
		{"only subnet route", func(s *Snapshot) { s.Rules[4].Restricted = true }},
		{"backwards policy jump", func(s *Snapshot) { s.Rules = append(s.Rules, Rule{Priority: 9004, Goto: 9001}) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, h, path := setup(t, "linux")
			if err := g.Prepare(t.Context(), mustPlan(t, "tun: {enable: true}")); err != nil {
				t.Fatal(err)
			}
			h.activate(t, path)
			tc.change(&h.state)
			if err := g.Verify(t.Context()); err == nil {
				t.Fatal("accepted partial or conflicting change")
			}
			if _, ok := g.Evidence(); ok {
				t.Fatal("recorded unverified state")
			}
			assertJournal(t, path, true)
			if err := New(path, h.probe).Recover(t.Context()); !errors.Is(err, ErrPending) {
				t.Fatalf("discarded active log: %v", err)
			}
			h.state = original("linux")
			if err := New(path, h.probe).Recover(t.Context()); err != nil {
				t.Fatal(err)
			}
			assertJournal(t, path, false)
		})
	}
}

func TestGuardDetectsReplacementOnRecheck(t *testing.T) {
	for _, change := range []func(*Snapshot){
		func(s *Snapshot) { s.Interfaces[2].Identity++ },
		func(s *Snapshot) { s.Routes[3].Metric++ },
		func(s *Snapshot) { s.Rules[4].Signature = "different selector" },
	} {
		g, h, path := setup(t, "linux")
		if err := g.Prepare(t.Context(), mustPlan(t, "tun: {enable: true}")); err != nil {
			t.Fatal(err)
		}
		h.activate(t, path)
		if err := g.Verify(t.Context()); err != nil {
			t.Fatal(err)
		}
		change(&h.state)
		if err := g.Verify(t.Context()); !errors.Is(err, ErrConflict) {
			t.Fatalf("missed replacement: %v", err)
		}
		if _, ok := g.Evidence(); ok {
			t.Fatal("exposed stale evidence")
		}
		assertJournal(t, path, true)
	}
}

func TestGuardAcceptsRecognizedPlatformDetails(t *testing.T) {
	for _, platform := range []string{"windows", "linux"} {
		g, h, path := setup(t, platform)
		if err := g.Prepare(t.Context(), mustPlan(t, "tun: {enable: true}")); err != nil {
			t.Fatal(err)
		}
		h.activate(t, path)
		if platform == "windows" {
			h.state.Interfaces[2].Name = "META"
		} else {
			h.state.Rules = append(h.state.Rules,
				Rule{Priority: 9000, Table: 2022, Restricted: true},
				Rule{Priority: 9001, Table: 254, MainBypass: true, Restricted: true})
		}
		if err := g.Verify(t.Context()); err != nil {
			t.Fatal(err)
		}
		assertJournal(t, path, true)
		if err := g.Verify(t.Context()); err != nil {
			t.Fatal(err)
		}
		h.state = original(platform)
		if err := g.Recover(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCrashRecoveryWaitsForAllResources(t *testing.T) {
	for _, verified := range []bool{false, true} {
		g, h, path := setup(t, "linux")
		if err := g.Prepare(t.Context(), mustPlan(t, "tun: {enable: true}")); err != nil {
			t.Fatal(err)
		}
		h.activate(t, path)
		if verified {
			if err := g.Verify(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		restarted := New(path, h.probe)
		h.state.Interfaces = h.state.Interfaces[:2]
		if err := restarted.Recover(t.Context()); !errors.Is(err, ErrPending) {
			t.Fatalf("ignored orphan routes: %v", err)
		}
		h.state.Routes = h.state.Routes[:2]
		if err := restarted.Recover(t.Context()); !errors.Is(err, ErrPending) {
			t.Fatalf("ignored orphan rules: %v", err)
		}
		h.state = original("linux")
		h.state.Routes[0].Gateway = netip.MustParseAddr("192.0.2.254")
		if err := restarted.Recover(t.Context()); !errors.Is(err, ErrPending) {
			t.Fatalf("claimed modified gateway was restored: %v", err)
		}
		assertJournal(t, path, true)
		h.state = original("linux")
		if err := restarted.Recover(t.Context()); err != nil {
			t.Fatal(err)
		}
		assertJournal(t, path, false)
	}
}

func TestDualStackAndManualMode(t *testing.T) {
	for _, platform := range []string{"linux", "windows", "darwin"} {
		for _, doc := range []string{"tun: {enable: true, route-address: [10.0.0.0/8], route-exclude-address: [10.128.0.0/9]}", "ipv6: false\ntun: {enable: true, auto-route: false}"} {
			g, h, path := setup(t, platform)
			h.state.ForceIPv6 = true
			p := mustPlan(t, doc)
			if err := g.Prepare(t.Context(), p); err != nil {
				t.Fatal(err)
			}
			h.activate(t, path)
			if err := g.Verify(t.Context()); err != nil {
				t.Fatalf("%s, %s: %v", platform, doc, err)
			}
			e, _ := g.Evidence()
			if p.AutoRoute {
				if len(e.Routes) < 2 {
					t.Fatalf("missing routes: %+v", e)
				}
			} else if len(e.Routes)+len(e.Rules) != 0 {
				t.Fatalf("manual mode claimed route changes: %+v", e)
			}
		}
	}
}

func TestProbeFailuresAndNoPermission(t *testing.T) {
	p := mustPlan(t, "tun: {enable: true}")
	for _, platform := range []string{"windows", "darwin", "linux"} {
		g, h, path := setup(t, platform)
		h.state.CanConfigure = false
		if err := g.Prepare(t.Context(), p); !errors.Is(err, ErrPermission) {
			t.Fatalf("permission error: %v", err)
		}
		assertJournal(t, path, false)
	}
	g, h, path := setup(t, "windows")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := g.Prepare(ctx, p); !errors.Is(err, context.Canceled) || h.calls != 0 {
		t.Fatalf("canceled preflight: %v", err)
	}
	h.err = errors.New("incomplete dump")
	if err := g.Prepare(t.Context(), p); !errors.Is(err, h.err) {
		t.Fatalf("ignored probe error: %v", err)
	}
	assertJournal(t, path, false)
	h.err = nil
	if err := g.Prepare(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	h.err = errors.New("unable to read OS state")
	if err := g.Recover(t.Context()); !errors.Is(err, h.err) || !errors.Is(err, ErrPending) {
		t.Fatalf("ignored recovery error: %v", err)
	}
	assertJournal(t, path, true)
	h.err = nil
	if err := g.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestJournalCorruptionAndExclusivePublication(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mihomo-tun.json")
	host := original("linux")
	probe := func(context.Context) (Snapshot, error) { return host, nil }
	p := mustPlan(t, "tun: {enable: true}")
	a, b := New(path, probe), New(path, probe)
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, g := range []*Guard{a, b} {
		wg.Go(func() { results <- g.Prepare(t.Context(), p) })
	}
	wg.Wait()
	first, second := <-results, <-results
	if (first == nil) == (second == nil) || !errors.Is(errors.Join(first, second), ErrPending) {
		t.Fatalf("concurrent publication: %v / %v", first, second)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"{", "{}", string(data) + "{}", strings.Replace(string(data), "0.0.0.0/0", "10.0.0.0/8", 1)} {
		if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if err := a.Recover(t.Context()); err == nil {
			t.Fatal("accepted corrupt journal")
		}
		if err := b.Prepare(t.Context(), p); err == nil {
			t.Fatal("replaced corrupt journal")
		}
		got, err := os.ReadFile(path)
		if err != nil || string(got) != bad {
			t.Fatalf("rewrote corrupt log: %v", err)
		}
	}
}

func TestVerifyRejectsRenamedInterfacesAndMismatchedRoutes(t *testing.T) {
	for _, tc := range []string{"index reused", "identity reused", "inconsistent route", "foreign address"} {
		t.Run(tc, func(t *testing.T) {
			g, h, path := setup(t, "windows")
			h.state.Interfaces = append(h.state.Interfaces, Interface{Name: "Other", Index: 28, Identity: 999})
			if err := g.Prepare(t.Context(), mustPlan(t, "tun: {enable: true}")); err != nil {
				t.Fatal(err)
			}
			h.state.Interfaces = h.state.Interfaces[:2]
			h.activate(t, path)
			dev := &h.state.Interfaces[2]
			if tc != "index reused" {
				dev.Index = 30
			}
			if tc != "identity reused" {
				dev.Identity = 1001
			}
			for i := 2; i < len(h.state.Routes); i++ {
				h.state.Routes[i].Index = dev.Index
				h.state.Routes[i].Identity = dev.Identity
			}
			switch tc {
			case "inconsistent route":
				h.state.Routes[3].Identity++
			case "foreign address":
				dev.Addresses = append(dev.Addresses, netip.MustParsePrefix("10.9.0.1/24"))
			}
			if err := g.Verify(t.Context()); !errors.Is(err, ErrConflict) {
				t.Fatalf("accepted replacement: %v", err)
			}
			assertJournal(t, path, true)
		})
	}
}

func TestGuardDoesNotOverwriteReplacedJournal(t *testing.T) {
	for _, op := range []string{"verify", "recheck", "recover"} {
		t.Run(op, func(t *testing.T) {
			g, h, path := setup(t, "windows")
			if err := g.Prepare(t.Context(), mustPlan(t, "tun: {enable: true}")); err != nil {
				t.Fatal(err)
			}
			if op != "recover" {
				h.activate(t, path)
			}
			if op == "recheck" {
				if err := g.Verify(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			// The replacement deliberately retains the previous session token.
			changed := append(before, '\n')
			g.probe = func(ctx context.Context) (Snapshot, error) {
				if err := os.WriteFile(path, changed, 0600); err != nil {
					t.Fatal(err)
				}
				return h.probe(ctx)
			}
			if op == "recover" {
				err = g.Recover(t.Context())
			} else {
				err = g.Verify(t.Context())
			}
			if !errors.Is(err, ErrPending) {
				t.Fatalf("accepted replacement: %v", err)
			}
			after, err := os.ReadFile(path)
			if err != nil || !slices.Equal(after, changed) {
				t.Fatalf("overwrote another journal: %v", err)
			}
			g.probe = h.probe
			if err := g.Verify(t.Context()); !errors.Is(err, ErrUnverified) {
				t.Fatalf("adopted altered log: %v", err)
			}
		})
	}
}
