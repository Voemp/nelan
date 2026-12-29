package app

import (
	"context"
	"errors"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"

	"nelan/internal/network/routing"
	"nelan/internal/store"
	"nelan/internal/vpn"
)

type accessSession struct {
	resources []routing.Resource
	dial      func(context.Context, string, string) (net.Conn, error)
}

func (a *accessSession) Resources() []routing.Resource { return a.resources }
func (a *accessSession) Close() error                  { return nil }
func (a *accessSession) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return a.dial(ctx, network, address)
}

func openAccessService(t *testing.T, sessions ...Session) *Service {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.json"), nil, func(context.Context, vpn.Settings, func(context.Context, vpn.Challenge) (vpn.Answer, error)) (Session, error) {
		return nil, errors.New("unexpected login")
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	s.config.Settings.AutoReconnect = store.BoolPtr(false)
	for i, session := range sessions {
		id := string(rune('a' + i))
		s.config.Profiles = append(s.config.Profiles, store.Profile{
			ID: id, Name: id, Gateway: "https://" + id + ".test", Disabled: map[string]bool{"hidden": true},
			SSHJump: store.SSHJump{Enabled: true, Targets: []string{"jump.test:22"}},
		})
		s.connections[id] = &connection{status: Online, session: session, resources: session.Resources()}
	}
	s.rebuildLocked()
	return s
}

func TestAccessScopeAndPinnedDial(t *testing.T) {
	target := routing.Target{Host: "app.test", Port: 443, Network: "tcp"}
	resource := routing.Resource{AppID: "app", Domain: "app.test", FirstPort: 443, LastPort: 443, Protocol: "tcp"}
	hidden := resource
	hidden.AppID = "hidden"
	var called int
	a := &accessSession{resources: []routing.Resource{hidden, resource}, dial: func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("dial through unapproved owner")
		return nil, nil
	}}
	b := &accessSession{resources: []routing.Resource{resource}, dial: func(_ context.Context, network, address string) (net.Conn, error) {
		called++
		if network != "tcp" || address != target.Address() {
			t.Fatalf("wrong target %s %s", network, address)
		}
		c, peer := net.Pipe()
		t.Cleanup(func() { peer.Close() })
		return c, nil
	}}
	s := openAccessService(t, a, b)
	scope := s.AccessScope()
	if len(scope.Profiles) != 2 || len(scope.Profiles[0].Resources) != 2 || !scope.Profiles[0].Online {
		t.Fatalf("unexpected scope %+v", scope)
	}
	scope.Profiles[0].Resources[0] = routing.Resource{}
	scope.Profiles[0].Disabled["hidden"] = false
	if p := s.AccessScope().Profiles[0]; !p.Disabled["hidden"] || p.Resources[0] != hidden {
		t.Fatal("snapshot shared mutable resources or settings")
	}
	if !s.ProtectsAccess(target) {
		t.Fatal("ambiguous target must stay protected")
	}
	if _, err := s.DialAccess(t.Context(), target, AccessRoute{}); err == nil || s.State().Conflict == nil {
		t.Fatalf("conflict not surfaced: %v", err)
	}
	if err := s.Choose(target, "a"); err != nil {
		t.Fatal(err)
	}
	old, err := s.AccessRoute(target)
	if err != nil || !old.Chosen || old.Resource != resource || old.Key != scope.Profiles[0].Key {
		t.Fatalf("wrong selected application: %+v, %v", old, err)
	}
	if err := s.SetChoice(target, "b"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DialAccess(t.Context(), target, old); !errors.Is(err, errRouteChanged) || called != 0 {
		t.Fatalf("stale approval was used: %v", err)
	}
	route, err := s.AccessRoute(target)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := s.DialAccess(t.Context(), target, route)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if called != 1 || s.Stats().ActiveFlows != 1 {
		t.Fatal("VPN connection not tracked")
	}
	if err := s.SetEnabled("b", "app", false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AccessRoute(target); !errors.Is(err, routing.ErrDisabled) || !s.ProtectsAccess(target) || s.Stats().ActiveFlows != 0 {
		t.Fatalf("disabled target lost protection or retained a flow: %v", err)
	}
	if err := s.Disconnect("b", false); err != nil {
		t.Fatal(err)
	}
	if p := s.AccessScope().Profiles[1]; p.Online || len(p.Resources) != 1 {
		t.Fatal("offline destinations must survive disconnect")
	}
	if _, err := s.AccessRoute(routing.Target{Host: "jump.test", Port: 22, Network: "tcp"}); err == nil {
		t.Fatal("SSH-only route exposed")
	}
}

func TestAccessDialRevokedWhilePending(t *testing.T) {
	target := routing.Target{Host: "app.test", Port: 443, Network: "tcp"}
	session := &accessSession{resources: []routing.Resource{
		{AppID: "one", Domain: "*.test", FirstPort: 1, LastPort: 65535, Protocol: "all"},
		{AppID: "two", Domain: target.Host, FirstPort: 443, LastPort: 443, Protocol: "tcp"},
	}}
	s := openAccessService(t, session)
	approved, err := s.AccessRoute(target)
	if err != nil {
		t.Fatal(err)
	}
	c, peer := net.Pipe()
	defer peer.Close()
	session.dial = func(context.Context, string, string) (net.Conn, error) {
		if err := s.SetEnabled("a", "one", false); err != nil {
			t.Fatal(err)
		}
		return c, nil
	}
	if _, err := s.DialAccess(t.Context(), target, approved); !errors.Is(err, errRouteChanged) || s.Stats().TotalConnections != 0 {
		t.Fatalf("accepted replacement application during dial: %v", err)
	}
	_ = peer.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := peer.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("revoked dial not closed: %v", err)
	}
}

func TestAccessDialExpiredSession(t *testing.T) {
	target := routing.Target{Host: "app.test", Port: 443, Network: "tcp"}
	session := &expiredDialSession{res: []routing.Resource{
		{AppID: "one", Domain: target.Host, FirstPort: 443, LastPort: 443, Protocol: "tcp"},
	}}
	s := openAccessService(t, session)
	approved, err := s.AccessRoute(target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DialAccess(t.Context(), target, approved); !errors.Is(err, vpn.ErrSessionExpired) {
		t.Fatalf("lost expiry signal: %v", err)
	}
	if _, err := s.AccessRoute(target); !errors.Is(err, routing.ErrOffline) || !s.ProtectsAccess(target) {
		t.Fatalf("expired session available or unprotected: %v", err)
	}
	waitProfileStatus(t, s, "a", Offline)
}
