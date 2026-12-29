package device

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestOutageBlocksUntilNetworkServiceAndGrantRecover(t *testing.T) {
	n, h := newLoopNet(), newEcho(t)
	var down atomic.Bool
	h.Ready = func(context.Context) bool { return !down.Load() }
	a := n.start(t, "A", h.Options)
	notices := make(chan Notification, 10)
	b := n.start(t, "B", Options{Notify: func(ev Notification) { notices <- ev }})
	must(t, a.SetPermissions("B", Permissions{Exit: true, Secure: true}))
	must(t, a.SetSharing(true))
	var switches []bool
	apply := func(_ context.Context, remote bool) error {
		switches = append(switches, remote)
		return nil
	}
	must(t, b.UseRemote(t.Context(), "A", apply))
	c, err := b.DialContext(t.Context(), "tcp", "public.test:443")
	must(t, err)
	defer c.Close()
	transferred(t, c)
	n.online("A", false)
	if err := b.Check(t.Context()); !errors.Is(err, ErrOffline) {
		t.Fatal(err)
	}
	expectClosed(t, c)
	blocked := func() {
		t.Helper()
		if st := b.Snapshot(); !st.Blocked || st.Mode != Remote || st.Exit.ID != "A" || st.Reason == "" {
			t.Fatalf("lost takeover %+v", st)
		}
		if _, err := b.DialContext(t.Context(), "tcp", "public.test:443"); !errors.Is(err, ErrBlocked) {
			t.Fatalf("did not block %v", err)
		}
	}
	blocked()
	if !b.Snapshot().Self.Online {
		t.Fatal("A being offline does not mean B is offline")
	}
	select {
	case ev := <-notices:
		if ev.Title != "家中主机 A 暂时不可用" || ev.Body != "已暂停经 A 转发的流量。恢复连接后将自动继续。" ||
			ev.Actions != [2]string{"检查 A 状态", "切换到本地直连"} || ev.PeerID != "A" {
			t.Fatalf("wrong notification %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("missing notification")
	}
	for range 3 {
		_ = b.Check(t.Context())
		blocked()
	}
	n.online("A", true)
	down.Store(true)
	_ = b.Check(t.Context())
	blocked()
	down.Store(false)
	must(t, a.SetSharing(false))
	_ = b.Check(t.Context())
	blocked()
	if p, _ := a.Snapshot().Peer("B"); !p.Permissions.Secure {
		t.Fatal("pause erased sharing grants")
	}
	must(t, a.SetSharing(true))
	must(t, a.SetPermissions("B", Permissions{}))
	if err := b.Check(t.Context()); !errors.Is(err, ErrDenied) {
		t.Fatal("grant not rechecked", err)
	}
	blocked()
	must(t, a.SetPermissions("B", Permissions{Exit: true}))
	must(t, b.Check(t.Context()))
	if st := b.Snapshot(); st.Blocked || !st.Recovered || st.Exit.SecureReady || st.Exit.Permissions.Secure {
		t.Fatalf("unexpected recovery %+v", st)
	}
	resumed, err := b.DialContext(t.Context(), "tcp", "public.test:443")
	must(t, err)
	defer resumed.Close()
	transferred(t, resumed)
	if len(switches) != 1 || !switches[0] || len(notices) != 0 {
		t.Fatalf("unexpected automatic change %v or repeated notice %d", switches, len(notices))
	}
	h.expect(t, []string{"public.test:443", "public.test:443"}, nil)
	must(t, b.SetEnabled(false))
	expectClosed(t, resumed)
	blocked()
	select {
	case <-notices:
	case <-time.After(2 * time.Second):
		t.Fatal("second outage missing notice")
	}
	must(t, b.SetEnabled(true))
	must(t, b.Check(t.Context()))
	if st := b.Snapshot(); st.Mode != Remote || st.Blocked || !st.Recovered {
		t.Fatalf("could not recover after toggling network %+v", st)
	}
}

func TestExplicitDirectSurvivesReconnectAndFailedChangesRollBack(t *testing.T) {
	n := newLoopNet()
	a := n.start(t, "A", newEcho(t).Options)
	b := n.start(t, "B", Options{})
	must(t, a.SetPermissions("B", Permissions{Exit: true}))
	must(t, a.SetSharing(true))
	failure := errors.New("system switch failed")
	fail := func(context.Context, bool) error { return failure }
	if err := b.UseRemote(t.Context(), "A", fail); !errors.Is(err, failure) || b.Snapshot().Mode != Independent {
		t.Fatal("failed takeover changed mode", err)
	}
	must(t, b.UseRemote(t.Context(), "A", acceptSwitch))
	n.online("A", false)
	_ = b.Check(t.Context())
	if err := b.ConfirmDirect(t.Context(), fail); !errors.Is(err, failure) || !b.Snapshot().Blocked {
		t.Fatal("failed release changed mode", err)
	}
	if err := b.ConfirmDirect(t.Context(), nil); !errors.Is(err, ErrTakeover) {
		t.Fatal("released without explicit callback", err)
	}
	must(t, b.ConfirmDirect(t.Context(), func(_ context.Context, on bool) error {
		if on {
			t.Fatal("re-enabled on release")
		}
		return nil
	}))
	n.online("A", true)
	must(t, b.Check(t.Context()))
	if st := b.Snapshot(); st.Mode != Direct || st.Blocked || st.Exit.ID != "" {
		t.Fatalf("selection lost on recovery %+v", st)
	}
	if _, err := b.DialContext(t.Context(), "tcp", "public.test:443"); !errors.Is(err, ErrBlocked) {
		t.Fatal("direct did not disable the remote entry", err)
	}
}

func TestChangingHostsPreservesTakeoverAndRetiresOldStreams(t *testing.T) {
	n, first, second := newLoopNet(), newEcho(t), newEcho(t)
	a := n.start(t, "A", first.Options)
	b := n.start(t, "B", Options{})
	c := n.start(t, "C", second.Options)
	must(t, a.SetSharing(true))
	must(t, c.SetSharing(true))
	must(t, a.SetPermissions("B", Permissions{Exit: true}))
	var applied []bool
	apply := func(_ context.Context, remote bool) error {
		applied = append(applied, remote)
		return nil
	}
	must(t, b.UseRemote(t.Context(), "A", apply))
	old, err := b.DialContext(t.Context(), "tcp", "first.test:443")
	must(t, err)
	defer old.Close()
	if err := b.UseRemote(t.Context(), "C", apply); !errors.Is(err, ErrDenied) {
		t.Fatal("switched to unauthorized host", err)
	}
	transferred(t, old)
	must(t, c.SetPermissions("B", Permissions{Exit: true}))
	must(t, b.UseRemote(t.Context(), "C", apply))
	expectClosed(t, old)
	current, err := b.DialContext(t.Context(), "tcp", "second.test:443")
	must(t, err)
	defer current.Close()
	transferred(t, current)
	if len(applied) != 1 || !applied[0] || b.Snapshot().Exit.ID != "C" {
		t.Fatalf("unexpected system changes %v", applied)
	}
	first.expect(t, []string{"first.test:443"}, nil)
	second.expect(t, []string{"second.test:443"}, nil)
}

func TestTargetErrorsAndCallerCancellationDoNotMarkHostDown(t *testing.T) {
	n := newLoopNet()
	a := n.start(t, "A", newEcho(t).Options)
	b := n.start(t, "B", Options{})
	must(t, a.SetPermissions("B", Permissions{Exit: true}))
	must(t, a.SetSharing(true))
	must(t, b.UseRemote(t.Context(), "A", acceptSwitch))
	for _, tc := range []struct {
		net, addr string
		want      error
	}{
		{"tcp", "unreachable.test:443", ErrTarget},
		{"udp", "public.test:443", ErrTarget},
		{"tcp", "protected.test:443", ErrProtected},
	} {
		if _, err := b.DialContext(t.Context(), tc.net, tc.addr); !errors.Is(err, tc.want) {
			t.Fatalf("got %v, want %v", err, tc.want)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := b.DialContext(ctx, "tcp", "public.test:443"); err == nil || b.Snapshot().Blocked {
		t.Fatal("request failure marked exit unavailable")
	}
}

func TestCanceledManualCheckLeavesHealthyStreamsAlone(t *testing.T) {
	n, h := newLoopNet(), newEcho(t)
	h.Ready = func(ctx context.Context) bool { return ctx.Err() == nil }
	a := n.start(t, "A", h.Options)
	b := n.start(t, "B", Options{})
	must(t, a.SetPermissions("B", Permissions{Exit: true}))
	must(t, a.SetSharing(true))
	must(t, b.UseRemote(t.Context(), "A", acceptSwitch))
	conn, err := b.DialContext(t.Context(), "tcp", "live.test:443")
	must(t, err)
	defer conn.Close()
	transferred(t, conn)
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // page was unmounted while its refresh was queued
	for _, svc := range []*Service{a, b} {
		if err := svc.Check(ctx); !errors.Is(err, context.Canceled) {
			t.Errorf("canceled check returned %v", err)
		}
	}
	if !a.Snapshot().HostReady || b.Snapshot().Blocked {
		t.Fatal("a canceled check reported a false outage")
	}
	transferred(t, conn)
}

func TestConcurrentLossOnlyOneIncidentAndCloseUnsubscribes(t *testing.T) {
	n := newLoopNet()
	a := n.start(t, "A", newEcho(t).Options)
	notices := make(chan Notification, 32)
	b := n.start(t, "B", Options{Notify: func(ev Notification) { notices <- ev }})
	must(t, a.SetSharing(true))
	must(t, a.SetPermissions("B", Permissions{Exit: true}))
	must(t, b.UseRemote(t.Context(), "A", acceptSwitch))
	events, unsub := b.Subscribe()
	defer unsub()
	<-events
	must(t, a.SetEnabled(false)) // network still lists A, service is gone
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if c, err := b.DialContext(t.Context(), "tcp", "public.test:443"); err == nil {
				_ = c.Close()
				t.Error("connected after shutdown")
			}
		})
	}
	wg.Wait()
	select {
	case <-notices:
	case <-time.After(2 * time.Second):
		t.Fatal("no loss notification")
	}
	if !b.Snapshot().Blocked || len(notices) != 0 {
		t.Fatal("wrong outage state")
	}
	must(t, b.Close())
	must(t, b.Close())
	for range events {
	}
	if !errors.Is(b.SetEnabled(true), net.ErrClosed) {
		t.Fatal("closed service restarted")
	}
}
