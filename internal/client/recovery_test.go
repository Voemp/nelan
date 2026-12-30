package client

import (
	"bytes"
	"context"
	"errors"
	"net"
	"slices"
	"testing"

	"nelan/internal/app"
	"nelan/internal/platform/tunguard"
	"nelan/internal/profile"
)

func TestRetryNetworkRecoveryWithoutDocument(t *testing.T) {
	m, core, _, guard, raw := setup(t)
	ctx := t.Context()
	g := &journalGuard{guardTest: guard, pending: true, recoverFail: 2}
	m.guard = g
	m.external, m.problem = true, "磁盘文件未审阅"
	if err := m.Start(ctx, true); !errors.Is(err, tunguard.ErrPending) {
		t.Fatal(err)
	}
	r := m.State().NetworkRecovery
	if r == 0 || m.State().TerminalRecovery != 0 {
		t.Fatal("no local recovery action")
	}
	*core.events = nil
	if err := m.Start(ctx, false); !errors.Is(err, errTunRecovery) {
		t.Fatal("resume ignored incomplete recovery", err)
	}
	if err := m.Takeover(ctx, true, nil); !errors.Is(err, errTunRecovery) {
		t.Fatal("terminal could displace a local recovery", err)
	}
	if preview, err := m.Preview(ctx, "导入", "", raw); err != nil || len(preview.Blockers) == 0 {
		t.Fatal("review did not explain why apply is blocked", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := m.RetryNetworkRecovery(canceled, r); !errors.Is(err, context.Canceled) || len(*core.events) != 0 {
		t.Fatal("canceled retry ran", err, *core.events)
	}
	if err := m.RetryNetworkRecovery(ctx, r); !errors.Is(err, tunguard.ErrPending) || !g.pending || m.State().NetworkRecovery != r {
		t.Fatal("lost pending journal after failed retry", err)
	}
	if err := m.RetryNetworkRecovery(ctx, r); err != nil || g.pending || m.State().NetworkRecovery != 0 {
		t.Fatal("recovery failed", err)
	}
	if s := m.State(); !s.DiskChanged || s.Problem != "磁盘文件未审阅" || s.Running || s.Document != nil {
		t.Fatal("recovery changed unrelated state", s.Problem)
	}
	if err := m.RetryNetworkRecovery(ctx, r); !errors.Is(err, errNetworkChanged) || !slices.Equal(*core.events, []string{"recover", "recover"}) {
		t.Fatal("repeated cleanup or touched a core", err, *core.events)
	}
}

func TestRetryNetworkRecoveryScopedToIncident(t *testing.T) {
	m, core, _, _, raw := setup(t)
	ctx := t.Context()
	p := &partialTerminalProxy{fail: true, hold: true}
	m.proxy = app.NewProxyMode(p, nil)
	if err := apply(t, m, raw); err != nil {
		t.Fatal(err)
	}
	*core.events = nil
	failEnable := func() uint64 {
		t.Helper()
		if _, err := m.Switch(ctx, System, true, m.doc.Version, nil); err == nil {
			t.Fatal("failed proxy treated as installed")
		}
		r := m.State().NetworkRecovery
		if err := m.Poll(ctx); err != nil || r == 0 || r != m.State().NetworkRecovery {
			t.Fatal("poll displaced confirmation", err)
		}
		if _, err := m.endpoint(); !errors.Is(err, errProxyRecovery) {
			t.Fatal("announced exit readiness during recovery", err)
		}
		if err := m.Takeover(ctx, true, nil); !errors.Is(err, errProxyRecovery) || p.address == "" {
			t.Fatal("displaced unconfirmed proxy", err)
		}
		return r
	}
	first := failEnable()
	if err := m.RetryNetworkRecovery(ctx, first); err == nil || m.State().NetworkRecovery != first {
		t.Fatal("retry did not preserve confirmation after failure", err)
	}
	p.hold = false
	if err := m.RetryNetworkRecovery(ctx, first); err != nil || !m.State().Running || m.State().Proxy || m.State().Problem != "" {
		t.Fatal("proxy-only recovery did not retain approved core", err)
	}
	p.hold = true
	second := failEnable()
	p.hold = false
	if first == second {
		t.Fatal("reused previous confirmation")
	}
	for _, old := range []uint64{0, first} {
		if err := m.RetryNetworkRecovery(ctx, old); !errors.Is(err, errNetworkChanged) || p.address == "" {
			t.Fatal("old confirmation released a later entry", err)
		}
	}
	if err := m.proxy.Set(ctx, false); err != nil {
		t.Fatal(err)
	}
	p.fail = false
	other := "127.0.0.1:1"
	if err := m.proxy.PointAt(ctx, other); err != nil {
		t.Fatal(err)
	}
	defer m.proxy.Close(ctx)
	if err := m.RetryNetworkRecovery(ctx, second); !errors.Is(err, errNetworkChanged) || p.address != other || m.State().NetworkRecovery != 0 {
		t.Fatal("released a replacement or retained stale action", err)
	}
	if len(*core.events) > 0 || !bytes.Equal(raw, core.raw) {
		t.Fatal("unexpected reload or stop", *core.events)
	}
	assertApproved(t, m, raw)
}

func TestRetryNetworkRecoveryHaltsUnapprovedCore(t *testing.T) {
	m, core, _, _, raw := setup(t)
	ctx := t.Context()
	tun, err := profile.SetTun(raw, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := apply(t, m, tun); err != nil {
		t.Fatal(err)
	}
	p := &partialTerminalProxy{fail: true, hold: true}
	m.proxy = app.NewProxyMode(p, nil)
	if _, err := m.Switch(ctx, System, true, m.doc.Version, nil); err == nil || !m.State().Running || m.doc.Version == m.live.Version {
		t.Fatal("expected a running listener on the unapproved version", err)
	}
	r := m.State().NetworkRecovery
	*core.events = nil
	if err := m.RetryNetworkRecovery(ctx, r); err == nil || !m.State().Running || len(*core.events) != 0 {
		t.Fatal("stopped a listener still used by the OS", err, *core.events)
	}
	p.hold = false
	probe := &lifecycleCore{fakeCore: core, stop: func(context.Context) error { return nil }}
	m.core = probe
	if err := m.RetryNetworkRecovery(ctx, r); err == nil || m.State().NetworkRecovery == 0 || p.address != "" {
		t.Fatal("did not verify stop", err)
	}
	probe.stop = nil
	if err := m.RetryNetworkRecovery(ctx, m.State().NetworkRecovery); err != nil || m.State().NetworkRecovery != 0 || m.State().Running || m.State().Problem != "" || !slices.Equal(*core.events, []string{"stop"}) {
		t.Fatal("stale state after retry", err, *core.events, m.State().Problem)
	}
	assertApproved(t, m, tun)
	if err := m.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if err := m.RetryNetworkRecovery(ctx, r); !errors.Is(err, net.ErrClosed) {
		t.Fatal("accepted retry after close", err)
	}
}
