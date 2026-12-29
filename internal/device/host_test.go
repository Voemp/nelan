package device

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/proxy"
)

func TestLoopbackSOCKSUsesHostPolicyAndRevokesLiveAccess(t *testing.T) {
	n, h := newLoopNet(), newEcho(t)
	a := n.start(t, "A", h.Options)
	b := n.start(t, "B", Options{}) // no YAML, node material, or local dialer
	c := n.start(t, "C", Options{})
	must(t, a.SetSharing(true))
	if err := b.UseRemote(t.Context(), "A", acceptSwitch); !errors.Is(err, ErrDenied) {
		t.Fatal("new peer acquired exit", err)
	}
	if err := a.SetPermissions("unknown", Permissions{Exit: true}); !errors.Is(err, ErrIdentity) {
		t.Fatal("granted unknown node", err)
	}
	must(t, a.SetPermissions("B", Permissions{Exit: true}))
	if _, err := c.exchange(t.Context(), "A", opConnect, "public.test:443"); !errors.Is(err, ErrDenied) {
		t.Fatal("another peer inherited B's grant", err)
	}
	must(t, b.UseRemote(t.Context(), "A", acceptSwitch))
	if _, err := b.ListenSOCKS("0.0.0.0:0"); err == nil {
		t.Fatal("opened a non-loopback entry")
	}
	socks, err := b.ListenSOCKS("127.0.0.1:0")
	must(t, err)
	defer socks.Close()
	dialer, err := proxy.SOCKS5("tcp", socks.Addr().String(), nil, proxy.Direct)
	must(t, err)
	ordinary, err := dialer.Dial("tcp", "public.test:443")
	must(t, err)
	defer ordinary.Close()
	transferred(t, ordinary)
	for _, addr := range []string{"PrOtEcTeD.test.:443", "10.1.1.1:80", "192.168.1.1:443"} {
		if _, err := b.DialContext(t.Context(), "tcp", addr); !errors.Is(err, ErrProtected) {
			t.Errorf("ungranted target %s: %v", addr, err)
		}
	}
	h.expect(t, []string{"public.test:443"}, nil)
	must(t, a.SetPermissions("B", Permissions{Exit: true, Secure: true}))
	protected, err := b.DialContext(t.Context(), "tcp", "PrOtEcTeD.test.:443")
	must(t, err)
	defer protected.Close()
	transferred(t, protected)
	h.expect(t, []string{"public.test:443"}, []string{"protected.test:443"})
	peer, ok := a.Snapshot().Peer("B")
	if !ok || peer.Connections != 2 || peer.Secure != 1 {
		t.Fatalf("wrong host counters %+v", peer)
	}
	must(t, a.SetPermissions("B", Permissions{Exit: true}))
	expectClosed(t, protected)
	transferred(t, ordinary)
	must(t, a.SetPermissions("B", Permissions{Exit: true, Secure: true}))
	second, err := b.DialContext(t.Context(), "tcp", "10.1.1.1:80")
	must(t, err)
	defer second.Close()
	transferred(t, second)
	a.InvalidateAccess()
	expectClosed(t, second)
	transferred(t, ordinary)
	must(t, a.SetPermissions("B", Permissions{Secure: true}))
	expectClosed(t, ordinary)
	if p, _ := a.Snapshot().Peer("B"); p.Permissions.Secure {
		t.Fatal("secure grant survived exit revocation")
	}
	if _, err := dialer.Dial("tcp", "public.test:443"); err == nil || !b.Snapshot().Blocked {
		t.Fatal("SOCKS did not block after revocation", err)
	}
}

func TestProtectedDialBindsAuthenticatedPeerWithoutFallback(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		name := "peer only"
		if legacy {
			name = "peer takes precedence"
		}
		t.Run(name, func(t *testing.T) {
			n, h := newLoopNet(), newEcho(t)
			dial := h.DialProtected
			h.DialProtected = nil
			if legacy {
				h.DialProtected = func(context.Context, string, string) (net.Conn, error) {
					t.Error("protected request fell back to the legacy dialer")
					return nil, ErrProtected
				}
			}
			h.DialPeer = func(ctx context.Context, id, network, address string) (net.Conn, error) {
				if id != "B" || network != "tcp" || address != "protected.test:443" {
					return nil, errors.New("private provider rejection")
				}
				return dial(ctx, network, address)
			}
			a := n.start(t, "A", h.Options)
			must(t, a.SetSharing(true))
			b, c := n.start(t, "B", Options{}), n.start(t, "C", Options{})
			for _, terminal := range []*Service{b, c} {
				must(t, a.SetPermissions(terminal.Snapshot().Self.ID, Permissions{Exit: true, Secure: true}))
				must(t, terminal.UseRemote(t.Context(), "A", acceptSwitch))
				if !terminal.Snapshot().Exit.SecureReady {
					t.Fatal("peer-aware provider was not advertised")
				}
			}
			conn, err := b.DialContext(t.Context(), "tcp", "PrOtEcTeD.test.:443")
			must(t, err)
			defer conn.Close()
			transferred(t, conn)
			if _, err := c.DialContext(t.Context(), "tcp", "protected.test:443"); err != ErrProtected {
				t.Fatalf("other terminal obtained access or a private error: %v", err)
			}
			must(t, a.SetPermissions("B", Permissions{Exit: true}))
			expectClosed(t, conn)
			h.expect(t, nil, []string{"protected.test:443"})
		})
	}
}

func TestSeparateReadOnlyExportsAndPersistentScope(t *testing.T) {
	n := newLoopNet()
	var cfg, diag atomic.Int32
	opts := Options{Dir: t.TempDir(), Config: func(ctx context.Context) ([]byte, error) {
		cfg.Add(1)
		return []byte("rules: []\n"), nil
	}, Diagnostics: func(ctx context.Context) ([]byte, error) {
		diag.Add(1)
		return []byte("redacted"), nil
	}}
	a := n.start(t, "A", opts)
	b := n.start(t, "B", Options{})
	if _, err := b.DownloadConfig(t.Context(), "A"); !errors.Is(err, ErrDenied) {
		t.Fatal("config allowed by default", err)
	}
	must(t, a.SetPermissions("B", Permissions{Config: true}))
	ex, err := b.Probe(t.Context(), "A")
	must(t, err)
	if !ex.Permissions.Config || ex.Sharing || ex.Ready || cfg.Load() != 0 {
		t.Fatalf("probe exposed extra state or started download %+v", ex)
	}
	if _, err := b.Diagnostics(t.Context(), "A"); !errors.Is(err, ErrDenied) {
		t.Fatal("config grant gave diagnostics", err)
	}
	data, err := b.DownloadConfig(t.Context(), "A")
	must(t, err)
	if string(data) != "rules: []\n" || cfg.Load() != 1 || diag.Load() != 0 {
		t.Fatal("wrong export")
	}
	must(t, a.SetPermissions("B", Permissions{Diagnostics: true}))
	must(t, a.Close())
	a = n.start(t, "A", opts)
	if a.Snapshot().Sharing {
		t.Fatal("restarted with sharing on")
	}
	data, err = b.Diagnostics(t.Context(), "A")
	must(t, err)
	if string(data) != "redacted" || diag.Load() != 1 {
		t.Fatal("missing diagnostics")
	}
	if _, err := b.DownloadConfig(t.Context(), "A"); !errors.Is(err, ErrDenied) || cfg.Load() != 1 {
		t.Fatal("revoked config grant still in effect", err)
	}
	n.start(t, "C", opts) // same app directory, different host identity
	if _, err := b.Diagnostics(t.Context(), "C"); !errors.Is(err, ErrDenied) || diag.Load() != 1 {
		t.Fatal("grants crossed host identity", err)
	}
	saved, err := os.ReadFile(filepath.Join(opts.Dir, grantsName))
	must(t, err)
	if bytes.Contains(saved, data) || bytes.Contains(saved, []byte("rules:")) {
		t.Fatal("stored export in grants file")
	}
}

func TestUnavailableExportsAreNotAdvertisedOrServed(t *testing.T) {
	n := newLoopNet()
	a := n.start(t, "A", Options{})
	b := n.start(t, "B", Options{})
	must(t, a.SetPermissions("B", Permissions{Config: true, Diagnostics: true}))
	exit, err := b.Probe(t.Context(), "A")
	must(t, err)
	if exit.Permissions.Config || exit.Permissions.Diagnostics {
		t.Fatal("advertised a missing export provider")
	}
	for _, fetch := range []func(context.Context, string) ([]byte, error){b.DownloadConfig, b.Diagnostics} {
		if data, err := fetch(t.Context(), "A"); len(data) != 0 || !errors.Is(err, ErrDenied) {
			t.Fatal("missing provider was not denied", err)
		}
	}
}

func TestRevocationCancelsPendingRequests(t *testing.T) {
	n, h := newLoopNet(), newEcho(t)
	started := make(chan struct{})
	h.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	a := n.start(t, "A", h.Options)
	b := n.start(t, "B", Options{})
	must(t, a.SetSharing(true))
	must(t, a.SetPermissions("B", Permissions{Exit: true}))
	must(t, b.UseRemote(t.Context(), "A", acceptSwitch))
	result := make(chan error, 1)
	go func() {
		_, err := b.DialContext(t.Context(), "tcp", "public.test:443")
		result <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("no upstream request")
	}
	must(t, a.SetPermissions("B", Permissions{}))
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("completed a revoked request")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("revocation failed to interrupt pending dial")
	}
}

func TestUnknownOrSelfReportedIdentityCannotAuthorize(t *testing.T) {
	n, h := newLoopNet(), newEcho(t)
	a := n.start(t, "A", h.Options)
	must(t, a.SetSharing(true))
	must(t, a.SetPermissions("B", Permissions{Exit: true}))
	unverified, err := net.Dial("tcp", n.services["A"].Addr().String())
	must(t, err)
	defer unverified.Close()
	_ = writeFrame(unverified, request{Version: 1, Op: opConnect, Address: "public.test:443"})
	expectClosed(t, unverified)
	c := &loopMesh{n, "C"}
	client, err := c.dial(t.Context(), n.nodes["A"])
	must(t, err)
	defer client.Close()
	must(t, writeFrame(client, map[string]any{"Version": 1, "ID": "B", "Op": opConnect, "Address": "public.test:443"}))
	expectClosed(t, client)
	h.expect(t, nil, nil)
}

func TestValidationAndMalformedFrames(t *testing.T) {
	for _, addr := range []string{
		"localhost:1080", "[::1]:80", "[::ffff:127.0.0.1]:80", "100.90.0.1:80", "169.254.169.254:80",
		"bad\x00.test:80", "bad\n.test:80", "bad..test:80", ":80", "10.0.0.1:0", "host:65536",
		"[fe80::1%local]:80", "127.1:443", "127.0.0.1.:443", "host.test:http",
	} {
		if _, err := canonicalTarget(addr); !errors.Is(err, ErrTarget) {
			t.Errorf("accepted %q", addr)
		}
	}
	for _, raw := range [][]byte{{0xff, 0xff}, {0, 0}, {0, 2, '{'}, {0, 4, '{', '}', '{', '}'}} {
		if readFrame(bytes.NewReader(raw), new(request)) == nil {
			t.Fatalf("accepted invalid frame %v", raw)
		}
	}
}
