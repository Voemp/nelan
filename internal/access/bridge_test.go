package access

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/proxy"
	"nelan/internal/app"
	"nelan/internal/network/routing"
	"nelan/internal/store"
	"nelan/internal/vpn"
)

// No real credentials, DNS, account store, outbound dial or gateway login.
type testGateway struct {
	id    string
	rules []routing.Resource
	calls atomic.Int64
	dial  func(context.Context, string) (net.Conn, error)
}

func (g *testGateway) Resources() []routing.Resource { return slices.Clone(g.rules) }
func (g *testGateway) Close() error                  { return nil }
func (g *testGateway) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	g.calls.Add(1)
	if g.dial != nil {
		return g.dial(ctx, address)
	}
	c, peer := net.Pipe()
	go func() {
		defer peer.Close()
		if _, err := io.WriteString(peer, g.id+" "+network+" "+address); err == nil {
			_, _ = io.Copy(io.Discard, peer)
		}
	}()
	return c, nil
}

func connect(t *testing.T, s *app.Service, id string) {
	t.Helper()
	changed, unsubscribe := s.Subscribe()
	defer unsubscribe()
	if err := s.Connect(id, ""); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(3 * time.Second)
	for {
		for _, p := range s.State().Profiles {
			if p.ID == id && p.Status == app.Online {
				return
			}
		}
		select {
		case <-changed:
		case <-deadline:
			t.Fatal("mock login did not complete")
		}
	}
}

func openGateway(t *testing.T, gateways ...*testGateway) *app.Service {
	t.Helper()
	s, err := app.Open(filepath.Join(t.TempDir(), "test.json"), nil, func(_ context.Context, cfg vpn.Settings, _ func(context.Context, vpn.Challenge) (vpn.Answer, error)) (app.Session, error) {
		for _, g := range gateways {
			if cfg.Username == "test-"+g.id {
				return g, nil
			}
		}
		return nil, errors.New("unexpected mock profile")
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	settings := s.Settings()
	settings.AutoReconnect = store.BoolPtr(false)
	if err := s.UpdateSettings(settings); err != nil {
		t.Fatal(err)
	}
	for i, g := range gateways {
		protocol := store.ProtocolATrust
		if i%2 != 0 {
			protocol = store.ProtocolEasyConnect
		}
		profile := store.Profile{ID: g.id, Name: "test-" + g.id, Gateway: g.id + ".vpn.test", Protocol: protocol, Username: "test-" + g.id}
		if err := s.SaveProfile(profile); err != nil {
			t.Fatal(err)
		}
		connect(t, s, g.id)
	}
	return s
}

func enabledBridge(t *testing.T, s *app.Service, active []byte) *Bridge {
	t.Helper()
	b := New(s)
	t.Cleanup(func() { _ = b.Close() })
	if err := b.Restore(active); err != nil {
		t.Fatal(err)
	}
	if err := b.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	return b
}

func approve(t *testing.T, b *Bridge, base []byte) []byte {
	t.Helper()
	draft, err := b.Candidate(base)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Preflight(draft.YAML); err != nil {
		t.Fatal(err)
	}
	if err := b.Applied(draft.YAML); err != nil {
		t.Fatal(err)
	}
	return draft.YAML
}

func socksDial(t *testing.T, server string) proxy.ContextDialer {
	t.Helper()
	host, _, err := net.SplitHostPort(server)
	if err != nil || host != "127.0.0.1" {
		t.Fatalf("not a loopback endpoint: %q", server)
	}
	d, err := proxy.SOCKS5("tcp", server, nil, proxy.Direct)
	if err != nil {
		t.Fatal(err)
	}
	return d.(proxy.ContextDialer)
}

func verifyGateway(t *testing.T, c net.Conn, want string) {
	t.Helper()
	t.Cleanup(func() { _ = c.Close() })
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	got := make([]byte, len(want))
	if _, err := io.ReadFull(c, got); err != nil || string(got) != want {
		t.Fatalf("gateway got %q, want %q: %v", got, want, err)
	}
	_ = c.SetReadDeadline(time.Time{})
}

func verifyClosed(t *testing.T, c net.Conn) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, err := c.Read(make([]byte, 1))
	var timeout net.Error
	if err == nil || errors.As(err, &timeout) && timeout.Timeout() {
		t.Fatalf("connection survived revocation: %v", err)
	}
}

func TestBridgeReviewGuardAndIndependentSOCKS(t *testing.T) {
	g := &testGateway{id: "a", rules: []routing.Resource{resource("site", "app.test"), resource("disabled", "blocked.test")}}
	s := openGateway(t, g)
	if err := s.SetEnabled("a", "disabled", false); err != nil {
		t.Fatal(err)
	}
	b := New(s)
	t.Cleanup(func() { _ = b.Close() })
	if status := b.Status(); status.Enabled || status.Address != "" {
		t.Fatal("default listener active")
	}
	if _, err := b.Candidate(nil); !errors.Is(err, ErrDisabled) {
		t.Fatalf("unexpected disabled preview: %v", err)
	}
	if err := b.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	original := []byte(baseConfig)
	draft, err := b.Candidate(original)
	if err != nil || !draft.Changed || draft.Forwarded != 1 || draft.Blocked != 1 || string(original) != baseConfig {
		t.Fatalf("bad preview: %+v, %v", draft, err)
	}
	if err := b.Preflight(draft.YAML); err != nil {
		t.Fatal(err)
	}
	if d := b.Guard("tcp", "app.test:443"); !d.Protected || d.Allowed || d.Reason == "" {
		t.Fatalf("preview active: %+v", d)
	}
	d := socksDial(t, b.Status().Address)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if c, err := d.DialContext(ctx, "tcp", "app.test:443"); err == nil {
		c.Close()
		t.Fatal("SOCKS forwarded before apply")
	}
	if g.calls.Load() != 0 {
		t.Fatal("preview used VPN")
	}
	if err := b.Applied(draft.YAML); err != nil {
		t.Fatal(err)
	}
	if !b.Guard("tcp", "app.test:443").Allowed || !b.Protected("tcp", "blocked.test:443") || b.Protected("tcp", "ordinary.test:443") || b.Protected("tcp", "app.test:80") {
		t.Fatal("wrong protected ranges")
	}
	for _, addr := range []string{"app.test:80", "ordinary.test:443", "blocked.test:443"} {
		if c, err := d.DialContext(ctx, "tcp", addr); err == nil {
			c.Close()
			t.Fatalf("unexpected VPN dial: %s", addr)
		}
	}
	c, err := d.DialContext(ctx, "tcp", "APP.TEST.:443")
	if err != nil {
		t.Fatal(err)
	}
	verifyGateway(t, c, "a tcp app.test:443")
	if g.calls.Load() != 1 || b.Status().Active != 1 || b.Status().LastDenied == "" {
		t.Fatalf("bad status: %+v", b.Status())
	}
	if err := b.Preflight(original); !errors.Is(err, ErrStale) {
		t.Fatalf("removed all guards: %v", err)
	}
	if err := b.SetEnabled(false); err != nil {
		t.Fatal(err)
	}
	verifyClosed(t, c)
	if !b.Status().Guarding || !b.Protected("tcp", "app.test:443") {
		t.Fatal("lost protection while referenced")
	}
	if c, err := d.DialContext(ctx, "tcp", "app.test:443"); err == nil {
		c.Close()
		t.Fatal("disabled plugin forwarded")
	}
	independent, err := s.DialSOCKSContext(ctx, "tcp", "app.test:443")
	if err != nil {
		t.Fatal(err)
	}
	verifyGateway(t, independent, "a tcp app.test:443")
	if err := b.Preflight(draft.YAML); !errors.Is(err, ErrDisabled) {
		t.Fatalf("stale enabled configuration passed: %v", err)
	}
	off, err := b.Uninstall(draft.YAML)
	if err != nil || !off.Changed || off.Forwarded != 0 || off.Blocked != 2 || bytes.Contains(off.YAML, []byte(ProxyName)) {
		t.Fatalf("uninstall: %+v, %v", off, err)
	}
	if err := b.Preflight(off.YAML); err != nil {
		t.Fatal(err)
	}
	if err := b.Applied(off.YAML); err != nil {
		t.Fatal(err)
	}
	if b.Status().Address != "" || !b.Protected("tcp", "app.test:443") {
		t.Fatal("listener still running or lost guard")
	}
	if err := b.Preflight(original); !errors.Is(err, ErrStale) {
		t.Fatalf("uninstall guard stripped: %v", err)
	}
}

func TestBridgeDefaultDenyAndDeviceRevocation(t *testing.T) {
	g := &testGateway{id: "a", rules: []routing.Resource{resource("site", "app.test")}}
	s := openGateway(t, g)
	b := enabledBridge(t, s, nil)
	approve(t, b, nil)
	if _, err := b.DialDevice(t.Context(), "laptop", "tcp", "app.test:443"); !errors.Is(err, ErrDeviceDenied) {
		t.Fatal(err)
	}
	var granted atomic.Bool
	granted.Store(true)
	b.SetAuthorizer(func(id string) bool { return granted.Load() && id == "laptop" })
	for _, id := range []string{"", "   ", "phone"} {
		if _, err := b.DialDevice(t.Context(), id, "tcp", "app.test:443"); !errors.Is(err, ErrDeviceDenied) {
			t.Fatal(err)
		}
	}
	if g.calls.Load() != 0 {
		t.Fatal("unauthorized device reached VPN")
	}
	remote, err := b.DialDevice(t.Context(), "laptop", "tcp", "app.test:443")
	if err != nil {
		t.Fatal(err)
	}
	verifyGateway(t, remote, "a tcp app.test:443")
	local, err := b.DialContext(t.Context(), "tcp", "app.test:443")
	if err != nil {
		t.Fatal(err)
	}
	verifyGateway(t, local, "a tcp app.test:443")
	granted.Store(false)
	b.Refresh()
	verifyClosed(t, remote)
	if b.Status().Active != 1 || s.Stats().ActiveFlows != 1 {
		t.Fatal("revocation affected ordinary local flow")
	}
	if _, err := local.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
}

func TestBridgeCancelsPendingDeviceDial(t *testing.T) {
	started := make(chan struct{})
	g := &testGateway{id: "a", rules: []routing.Resource{resource("site", "app.test")}, dial: func(ctx context.Context, _ string) (net.Conn, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	s := openGateway(t, g)
	b := enabledBridge(t, s, nil)
	approve(t, b, nil)
	b.SetAuthorizer(func(id string) bool { return id == "laptop" })
	done := make(chan error, 1)
	go func() { _, err := b.DialDevice(t.Context(), "laptop", "tcp", "app.test:443"); done <- err }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("mock VPN not reached")
	}
	b.SetAuthorizer(nil)
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("pending dial: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pending VPN dial not cancelled")
	}
}

func TestBridgeFailedDialNeverAuthorizesFallback(t *testing.T) {
	for _, failure := range []error{routing.ErrUnmatched, vpn.ErrSessionExpired, errors.New("secret session value")} {
		g := &testGateway{id: "a", rules: []routing.Resource{resource("site", "app.test")}, dial: func(context.Context, string) (net.Conn, error) { return nil, failure }}
		s := openGateway(t, g)
		b := enabledBridge(t, s, nil)
		approve(t, b, nil)
		if _, err := b.DialContext(t.Context(), "tcp", "app.test:443"); err == nil || errors.Is(err, routing.ErrUnmatched) || strings.Contains(err.Error(), "secret") || strings.Contains(b.Status().LastDenied, "secret") {
			t.Fatalf("unsafe error or fallback: %v", err)
		}
		if !b.Protected("tcp", "app.test:443") {
			t.Fatal("lost guard")
		}
		if failure == vpn.ErrSessionExpired && b.Guard("tcp", "app.test:443").Allowed {
			t.Fatal("expired session still usable")
		}
	}
}

func TestBridgeOverlapAndScopeChanges(t *testing.T) {
	a := &testGateway{id: "atrust", rules: []routing.Resource{resource("a", "app.test")}}
	ec := &testGateway{id: "easyconnect", rules: []routing.Resource{resource("b", "app.test")}}
	s := openGateway(t, a, ec)
	b := enabledBridge(t, s, nil)
	active := approve(t, b, nil)
	dst := target(t, "app.test:443")
	if d := b.Guard("tcp", dst.Address()); !d.Protected || d.Allowed || s.State().Conflict != nil {
		t.Fatalf("guard produced side effects: %+v", d)
	}
	if _, err := b.DialContext(t.Context(), "tcp", dst.Address()); !errors.Is(err, ErrOverlap) || s.State().Conflict == nil {
		t.Fatalf("conflict not reported: %v", err)
	}
	if err := s.Choose(dst, a.id); err != nil {
		t.Fatal(err)
	}
	first, err := b.Candidate(active)
	if err != nil || !first.Changed || b.Guard("tcp", dst.Address()).Allowed {
		t.Fatalf("unchecked pin: %v", err)
	}
	if err := s.SetChoice(dst, ec.id); err != nil {
		t.Fatal(err)
	}
	if err := b.Preflight(first.YAML); !errors.Is(err, ErrStale) {
		t.Fatalf("accepted stale pin: %v", err)
	}
	if err := b.Applied(first.YAML); !errors.Is(err, ErrStale) {
		t.Fatalf("committed stale pin: %v", err)
	}
	active = approve(t, b, active)
	c, err := b.DialContext(t.Context(), "tcp", dst.Address())
	if err != nil {
		t.Fatal(err)
	}
	verifyGateway(t, c, "easyconnect tcp app.test:443")
	if err := s.Disconnect(ec.id, false); err != nil {
		t.Fatal(err)
	}
	verifyClosed(t, c)
	if _, err := b.DialContext(t.Context(), "tcp", dst.Address()); !errors.Is(err, routing.ErrOffline) || a.calls.Load() != 0 {
		t.Fatalf("switched gateway on disconnect: %v", err)
	}
	connect(t, s, ec.id)
	same, err := b.Candidate(active)
	if err != nil || same.Changed || !b.Guard("tcp", dst.Address()).Allowed {
		t.Fatalf("unchanged session required reapproval: %v", err)
	}
	if err := s.Disconnect(ec.id, false); err != nil {
		t.Fatal(err)
	}
	ec.rules = []routing.Resource{resource("replacement", "app.test"), resource("new", "new.test")}
	connect(t, s, ec.id)
	if b.Guard("tcp", dst.Address()).Allowed || !b.Protected("tcp", "new.test:443") || b.Guard("tcp", "new.test:443").Allowed {
		t.Fatal("new application gained access without review")
	}
	restored := approve(t, b, active)
	if bytes.Equal(restored, active) || !b.Guard("tcp", dst.Address()).Allowed || !b.Guard("tcp", "new.test:443").Allowed {
		t.Fatal("review failed to update scope")
	}
	if err := s.DeleteChoice(dst); err != nil {
		t.Fatal(err)
	}
	if b.Guard("tcp", dst.Address()).Allowed || !b.Protected("tcp", dst.Address()) {
		t.Fatal("clearing pin left target exposed")
	}
}

func TestBridgeRevokesWhenAnotherAppStillMatches(t *testing.T) {
	gateway := &testGateway{id: "a", rules: []routing.Resource{resource("one", "app.test"), resource("two", "*.test")}}
	s := openGateway(t, gateway)
	b := enabledBridge(t, s, nil)
	approve(t, b, nil)
	c, err := b.DialContext(t.Context(), "tcp", "app.test:443")
	if err != nil {
		t.Fatal(err)
	}
	verifyGateway(t, c, "a tcp app.test:443")
	// The service's selected profile and actual address are unchanged.
	// The bridge must still close the stream of the withdrawn application.
	if err := s.SetEnabled("a", "one", false); err != nil {
		t.Fatal(err)
	}
	verifyClosed(t, c)
	if b.Status().Active != 0 {
		t.Fatal("withdrawn application stream survived")
	}
}

func TestBridgeRestartAndOccupiedPortCorrection(t *testing.T) {
	g := &testGateway{id: "a", rules: []routing.Resource{resource("site", "app.test")}}
	s := openGateway(t, g)
	old := enabledBridge(t, s, nil)
	active := approve(t, old, []byte(baseConfig))
	replacement := enabledBridge(t, s, active)
	if old.Status().Address == replacement.Status().Address || !errors.Is(replacement.Preflight(active), ErrPort) {
		t.Fatal("reused another listener")
	}
	if replacement.Guard("tcp", "app.test:443").Allowed {
		t.Fatal("port change bypassed confirmation")
	}
	corrected := approve(t, replacement, active)
	if bytes.Equal(active, corrected) || !replacement.Guard("tcp", "app.test:443").Allowed {
		t.Fatal("port correction failed")
	}
	if err := replacement.Close(); err != nil {
		t.Fatal(err)
	}
	if err := replacement.Close(); err != nil {
		t.Fatal(err)
	}
	if err := replacement.SetEnabled(true); !errors.Is(err, net.ErrClosed) {
		t.Fatal(err)
	}

	// Fresh Service: before login there are no retained gateway resources.
	fresh := openGateway(t)
	restarted := enabledBridge(t, fresh, corrected)
	if err := restarted.Preflight(corrected); err != nil {
		t.Fatal(err)
	}
	if d := restarted.Guard("tcp", "app.test:443"); !d.Protected || d.Allowed {
		t.Fatalf("cold-start protection: %+v", d)
	}
	if err := restarted.Restore(nil); !errors.Is(err, ErrStale) {
		t.Fatalf("restore cleared a live guard: %v", err)
	}
	removed, err := restarted.Candidate([]byte("mode: rule\nrules: ['MATCH,DIRECT']\n"))
	if err != nil || removed.Blocked != 1 || removed.Forwarded != 0 {
		t.Fatalf("lost last guard: %+v, %v", removed, err)
	}
	if err := restarted.Preflight(removed.YAML); err != nil {
		t.Fatal(err)
	}
	if err := restarted.Applied(removed.YAML); err != nil {
		t.Fatal(err)
	}
	if !restarted.Protected("tcp", "app.test:443") {
		t.Fatal("forgot a deleted gateway")
	}
}

func TestBridgePreflightRejectsEditsAndPreservesRunningPolicy(t *testing.T) {
	g := &testGateway{id: "a", rules: []routing.Resource{resource("site", "app.test")}}
	s := openGateway(t, g)
	b := enabledBridge(t, s, nil)
	active := string(approve(t, b, []byte(baseConfig)))
	for _, changed := range []string{
		strings.ReplaceAll(active, "app.test", "other.test"),
		strings.ReplaceAll(active, "DST-PORT,443", "DST-PORT,1-65535"),
		strings.Replace(active, "rules:\n", "rules:\n  - MATCH,DIRECT\n", 1),
		strings.Replace(active, "mode: rule", "mode: global", 1),
		strings.Replace(active, "[other, DIRECT]", "[other, NELAN-ACCESS]", 1),
		baseConfig,
	} {
		if err := b.Preflight([]byte(changed)); err == nil {
			t.Fatalf("allowed edited policy\n%s", changed)
		}
		if !b.Guard("tcp", "app.test:443").Allowed || b.Guard("tcp", "other.test:443").Allowed {
			t.Fatal("preflight changed live approval")
		}
	}
	unrelated := strings.Replace(active, "ordinary.test", "public.test", 1)
	if err := b.Preflight([]byte(unrelated)); err != nil {
		t.Fatal(err)
	}
	if err := b.Applied([]byte(unrelated)); err != nil {
		t.Fatal(err)
	}
}

func TestBridgeCheckpointRestoresStaleBaselineAndRevokesNewFlows(t *testing.T) {
	g := &testGateway{id: "a", rules: []routing.Resource{resource("one", "one.test")}}
	s := openGateway(t, g)
	b := enabledBridge(t, s, nil)
	old := approve(t, b, []byte(baseConfig))
	// A gateway refresh added another app. Normal preflight can no longer
	// remove its guard after Applied has succeeded, even on a file error.
	if err := s.Disconnect("a", false); err != nil {
		t.Fatal(err)
	}
	g.rules = append(g.rules, resource("two", "two.test"))
	connect(t, s, "a")
	rollback := b.Checkpoint()
	next := approve(t, b, old)
	if bytes.Equal(old, next) || !errors.Is(b.Preflight(old), ErrStale) {
		t.Fatal("old file should be stale at this point")
	}
	kept, err := b.DialContext(t.Context(), "tcp", "one.test:443")
	if err != nil {
		t.Fatal(err)
	}
	verifyGateway(t, kept, "a tcp one.test:443")
	revoked, err := b.DialContext(t.Context(), "tcp", "two.test:443")
	if err != nil {
		t.Fatal(err)
	}
	verifyGateway(t, revoked, "a tcp two.test:443")
	if err := rollback(); err != nil {
		t.Fatal(err)
	}
	verifyClosed(t, revoked)
	if err := b.Preflight(old); err != nil {
		t.Fatalf("rollback did not restore baseline: %v", err)
	}
	if d := b.Guard("tcp", "two.test:443"); !d.Protected || d.Allowed {
		t.Fatalf("new app survived rollback: %+v", d)
	}
	if _, err := kept.Write([]byte{1}); err != nil {
		t.Fatalf("unrelated stream closed: %v", err)
	}
	if err := b.Applied(next); err != nil {
		t.Fatal(err)
	}
	if err := rollback(); err != nil || !b.Guard("tcp", "two.test:443").Allowed {
		t.Fatal("duplicate rollback clobbered a later transaction")
	}
}

func TestBridgeCheckpointAfterUninstallAndPortConflict(t *testing.T) {
	for _, occupied := range []bool{false, true} {
		g := &testGateway{id: "a", rules: []routing.Resource{resource("site", "app.test")}}
		s := openGateway(t, g)
		b := enabledBridge(t, s, nil)
		old := approve(t, b, []byte(baseConfig))
		address := b.Status().Address
		undo := b.Checkpoint()
		draft, err := b.Uninstall(old)
		if err != nil {
			t.Fatal(err)
		}
		if err := b.SetEnabled(false); err != nil {
			t.Fatal(err)
		}
		if err := b.Applied(draft.YAML); err != nil {
			t.Fatal(err)
		}
		if occupied {
			reserved, err := net.Listen("tcp", address)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = reserved.Close() })
			if err := undo(); !errors.Is(err, ErrPort) {
				t.Fatalf("lost conflict signal: %v", err)
			}
		} else {
			if err := undo(); err != nil {
				t.Fatal(err)
			}
			if status := b.Status(); !status.Guarding || status.Address != address {
				t.Fatalf("reservation not restored: %+v", status)
			}
		}
		if b.Status().Enabled || !b.Protected("tcp", "app.test:443") || b.Guard("tcp", "app.test:443").Allowed {
			t.Fatal("restored a revoked permission or lost a guard")
		}
	}
}

func TestBridgePlainYAMLWithAnchorsAndMerges(t *testing.T) {
	ordinary := []byte("defaults: &defaults\n  mode: rule\n  rules: &normal ['MATCH,DIRECT']\n<<: *defaults\nproxies: &nodes []\nproxy-groups: []\nrules: *normal\n")
	// Even an online gateway is not yet an approved access declaration.
	s := openGateway(t, &testGateway{id: "a", rules: []routing.Resource{resource("site", "app.test")}})
	b := New(s)
	t.Cleanup(func() { _ = b.Close() })
	if refs, err := References(ordinary); err != nil || len(refs) != 0 {
		t.Fatalf("foreign config has plugin refs: %+v, %v", refs, err)
	}
	if err := b.Restore(ordinary); err != nil {
		t.Fatal(err)
	}
	for _, enabled := range []bool{false, true} {
		if err := b.SetEnabled(enabled); err != nil {
			t.Fatal(err)
		}
		if err := b.Preflight(ordinary); err != nil {
			t.Fatal(err)
		}
		if err := b.Applied(ordinary); err != nil {
			t.Fatal(err)
		}
		if draft, err := b.Uninstall(ordinary); err != nil || draft.Changed || !bytes.Equal(draft.YAML, ordinary) {
			t.Fatalf("ordinary YAML mutated: %+v, %v", draft, err)
		}
	}
	if err := b.Preflight([]byte("rules: [\"MATCH,NELAN-\\x41CCESS\"]\n")); err == nil {
		t.Fatal("escaped unmanaged reference went undetected")
	}
}

func TestBridgeUninstallRetainsGuardsAfterMalformedGatewayUpdate(t *testing.T) {
	g := &testGateway{id: "a", rules: []routing.Resource{
		resource("site", "app.test"),
		{AppID: "zero", Domain: "zero.test", Protocol: "tcp"},
		{AppID: "other", Domain: "other.test", Protocol: "icmp", LastPort: 65535},
	}}
	s := openGateway(t, g)
	b := enabledBridge(t, s, nil)
	old := approve(t, b, nil)
	if b.Status().Forwarded != 1 || b.Protected("tcp", "zero.test:443") || b.Protected("tcp", "other.test:443") {
		t.Fatal("empty gateway ranges affected valid targets")
	}
	if err := s.Disconnect(g.id, false); err != nil {
		t.Fatal(err)
	}
	g.rules = []routing.Resource{resource("invalid", "bad.test,DIRECT"), resource("new", "next.test")}
	connect(t, s, g.id)
	if _, err := b.Candidate(old); err == nil {
		t.Fatal("malformed update approved for forwarding")
	}
	off, err := b.Uninstall(old)
	if err != nil || off.Blocked != 2 || off.Forwarded != 0 || bytes.Contains(off.YAML, []byte("bad.test")) {
		t.Fatalf("uninstall failed to keep valid old and new guards: %s, %v", off.YAML, err)
	}
	if err := b.Preflight(off.YAML); err != nil {
		t.Fatal(err)
	}
	if err := b.Applied(off.YAML); err != nil {
		t.Fatal(err)
	}
	for _, addr := range []string{"app.test:443", "next.test:443"} {
		if decision := b.Guard("tcp", addr); !decision.Protected || decision.Allowed {
			t.Fatalf("failed to block %s: %+v", addr, decision)
		}
	}
	if err := b.Preflight([]byte(baseConfig)); !errors.Is(err, ErrStale) {
		t.Fatalf("could remove a known guard after malformed update: %v", err)
	}
}

func TestBridgeUninstallWithUnavailableService(t *testing.T) {
	old := renderFixture(t, []byte(baseConfig), examplePolicy(t), false)
	b := New(nil)
	t.Cleanup(func() { _ = b.Close() })
	if err := b.Restore(old.YAML); err != nil {
		t.Fatal(err)
	}
	if err := b.SetEnabled(true); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	off, err := b.Uninstall(old.YAML)
	if err != nil || off.Forwarded != 0 || off.Blocked != old.Forwarded+old.Blocked {
		t.Fatalf("lost guard without service: %+v %v", off, err)
	}
	if err := b.Preflight(off.YAML); err != nil {
		t.Fatal(err)
	}
	if err := b.Applied(off.YAML); err != nil {
		t.Fatal(err)
	}
	if decision := b.Guard("tcp", "docs.corp.test:443"); !decision.Protected || decision.Allowed {
		t.Fatalf("unguarded target after offline uninstall: %+v", decision)
	}
}

func TestBridgeRechecksDeviceAfterHandshake(t *testing.T) {
	var allowed atomic.Bool
	allowed.Store(true)
	c, peer := net.Pipe()
	defer peer.Close()
	g := &testGateway{id: "a", rules: []routing.Resource{resource("site", "app.test")}, dial: func(context.Context, string) (net.Conn, error) {
		allowed.Store(false)
		return c, nil
	}}
	s := openGateway(t, g)
	b := enabledBridge(t, s, nil)
	approve(t, b, nil)
	b.SetAuthorizer(func(string) bool { return allowed.Load() })
	if conn, err := b.DialDevice(t.Context(), "laptop", "tcp", "app.test:443"); conn != nil || !errors.Is(err, ErrDeviceDenied) {
		t.Fatalf("late revoke let the connection escape: %v, %v", conn, err)
	}
	verifyClosed(t, peer)
	if s.Stats().ActiveFlows != 0 || b.Status().Active != 0 {
		t.Fatal("stale stream retained")
	}
}

func TestBridgeRejectsInvalidAndUnsupportedDestinations(t *testing.T) {
	r := resource("site", "app.test")
	r.Protocol = "all"
	g := &testGateway{id: "a", rules: []routing.Resource{r}}
	s := openGateway(t, g)
	b := enabledBridge(t, s, nil)
	approve(t, b, nil)
	for _, address := range []string{"app.test", "app.test:0", "*.test:443", "a,b.test:443", "app.test..:443"} {
		if !b.Protected("tcp", address) || b.Guard("tcp", address).Allowed {
			t.Fatalf("unsafe target: %s", address)
		}
		if _, err := b.DialContext(t.Context(), "tcp", address); !errors.Is(err, ErrInvalidTarget) {
			t.Fatalf("%s: %v", address, err)
		}
	}
	if !b.Protected("udp", "app.test:443") || b.Guard("udp", "app.test:443").Allowed {
		t.Fatal("UDP bypassed guard")
	}
	if _, err := b.DialContext(t.Context(), "udp", "app.test:443"); !errors.Is(err, ErrTCPOnly) {
		t.Fatal(err)
	}
	if g.calls.Load() != 0 {
		t.Fatal("invalid request reached VPN")
	}
}

func TestBridgeConcurrentRevocationsAndShutdown(t *testing.T) {
	g := &testGateway{id: "a", rules: []routing.Resource{resource("site", "app.test")}}
	s := openGateway(t, g)
	b := enabledBridge(t, s, nil)
	active := approve(t, b, nil)
	b.SetAuthorizer(func(id string) bool { return id == "laptop" })
	var work sync.WaitGroup
	start := make(chan struct{})
	for range 4 {
		work.Go(func() {
			<-start
			for range 32 {
				if c, err := b.DialDevice(t.Context(), "laptop", "tcp", "app.test:443"); err == nil {
					_ = c.Close()
				}
				if c, err := b.DialContext(t.Context(), "tcp", "app.test:443"); err == nil {
					_ = c.Close()
				}
				if !b.Protected("tcp", "app.test:443") {
					t.Error("guard lost during transition")
				}
				_ = b.Status()
			}
		})
	}
	work.Go(func() {
		<-start
		for range 5 {
			if err := s.SetEnabled("a", "site", false); err != nil {
				t.Error(err)
			}
			if err := s.SetEnabled("a", "site", true); err != nil {
				t.Error(err)
			}
		}
	})
	work.Go(func() {
		<-start
		for range 8 {
			b.SetAuthorizer(nil)
			if err := b.SetEnabled(false); err != nil {
				t.Error(err)
			}
			if err := b.SetEnabled(true); err != nil {
				t.Error(err)
			}
			b.SetAuthorizer(func(id string) bool { return id == "laptop" })
			_, _ = b.Candidate(active)
		}
		if err := b.Close(); err != nil {
			t.Error(err)
		}
	})
	close(start)
	work.Wait()
	if s.Stats().ActiveFlows != 0 || b.Status().Active != 0 || b.Status().Address != "" {
		t.Fatal("listener or flow survived shutdown")
	}
	if err := b.Preflight(active); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("restart after close: %v", err)
	}
}
