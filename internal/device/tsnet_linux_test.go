//go:build linux && !android && linuxnetcheck

package device

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"tailscale.com/derp/derpserver"
	"tailscale.com/net/netns"
	"tailscale.com/net/stun/stuntest"
	"tailscale.com/tailcfg"
	"tailscale.com/tsnet"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/types/key"
	"tailscale.com/types/logger"
	"tailscale.com/types/nettype"

	"nelan/internal/app"
	"nelan/internal/store"
	"nelan/tests/testutil"
)

// TestIsolatedTSNetExit runs two real userspace nodes, a local control
// service and a loopback DERP in a private namespace. No host Tailscale
// profile, gateway, machine proxy, credential store or public login is used.
func TestIsolatedTSNetExit(t *testing.T) {
	testutil.IsolatedNetwork(t, tsnetExitFixture)
}

func loopbackDERP(t *testing.T) *tailcfg.DERPMap {
	t.Helper()
	d := derpserver.New(key.NewNode(), logger.Discard)
	t.Cleanup(func() { d.Close() })
	srv := httptest.NewTLSServer(derpserver.Handler(d))
	t.Cleanup(srv.Close)
	addr, stop := stuntest.ServeWithPacketListener(t, nettype.Std{})
	t.Cleanup(stop)
	node := &tailcfg.DERPNode{
		Name: "lab-1", RegionID: 1, HostName: "127.0.0.1", IPv4: "127.0.0.1", IPv6: "none",
		DERPPort: srv.Listener.Addr().(*net.TCPAddr).Port, STUNPort: addr.Port,
		STUNTestIP: "127.0.0.1", InsecureForTests: true,
	}
	return &tailcfg.DERPMap{Regions: map[tailcfg.DERPRegionID]*tailcfg.DERPRegion{
		1: {RegionID: 1, RegionCode: "lab", Nodes: []*tailcfg.DERPNode{node}},
	}}
}

func newIsolatedNode(t *testing.T, control, name string, opts Options) *Service {
	t.Helper()
	opts.Secrets = store.NewSecretStore(fakeSecrets{}, filepath.Join(opts.Dir, "secrets"))
	opts.Hostname = name
	s, err := New(opts)
	must(t, err)
	t.Cleanup(func() { must(t, s.Close()) })
	s.open = func(dir, host string, secrets store.Secrets) (mesh, error) {
		root := filepath.Join(dir, "tsnet")
		srv := &tsnet.Server{Dir: root, Hostname: host, Store: &secretState{secrets, root}, ControlURL: control, UserLogf: logger.Discard, Logf: logger.Discard}
		client, err := srv.LocalClient()
		if err != nil {
			_ = srv.Close()
			return nil, err
		}
		return &tailnet{srv, client}, nil
	}
	must(t, s.SetEnabled(true))
	return s
}

func isolatedControl(t *testing.T, login bool) *testcontrol.Server {
	t.Helper()
	t.Setenv("NELAN_CONFIG_DIR", t.TempDir())
	netns.SetEnabled(false)
	t.Cleanup(func() { netns.SetEnabled(true) })
	ctrl := &testcontrol.Server{
		AllOnline: true, DERPMap: loopbackDERP(t),
		RequireAuth: login, RequireMachineAuth: login, Logf: logger.Discard,
	}
	ctrl.HTTPTestServer = httptest.NewUnstartedServer(ctrl)
	ctrl.HTTPTestServer.Start()
	t.Cleanup(ctrl.HTTPTestServer.Close)
	return ctrl
}

func TestIsolatedTSNetApproval(t *testing.T) {
	testutil.IsolatedNetwork(t, func(t *testing.T, _ string) {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		ctrl := isolatedControl(t, true)
		url := ctrl.HTTPTestServer.URL
		node := newIsolatedNode(t, url, "approval", Options{Dir: t.TempDir()})
		// The test control service alone consumes its own loopback URL.
		// It is deliberately excluded from the user's login link.
		var loggedIn, approved bool
		for {
			node.mu.Lock()
			client := node.live.mesh.(*tailnet).client
			node.mu.Unlock()
			status, err := client.Status(ctx)
			must(t, err)
			_ = node.Check(ctx)
			st := node.Snapshot()
			if node.LoginURL() != "" || st.Sharing || len(st.Peers) != 0 {
				t.Fatal("unexpected public link or access before approval")
			}
			if st.Self.Online {
				if !approved || !loggedIn || !st.CanReconnect || st.LoginRequired || st.ApprovalRequired {
					t.Fatal("incorrect approval sequence")
				}
				t.Log("local login and device approval confirmed")
				return
			}
			if st.CanReconnect || st.Self.ID != "" {
				t.Fatal("premature identity")
			}
			if !loggedIn && st.LoginRequired && strings.HasPrefix(status.AuthURL, url+"/auth/") {
				if !ctrl.CompleteAuth(status.AuthURL) {
					t.Fatal("test login unavailable")
				}
				loggedIn = true
			}
			if loggedIn && !approved && st.ApprovalRequired && status.Self != nil && !status.Self.PublicKey.IsZero() {
				if !ctrl.CompleteDeviceApproval(url, url+"/admin", &status.Self.PublicKey) {
					t.Fatal("local approval failed")
				}
				approved = true
			}
			select {
			case <-ctx.Done():
				t.Fatalf("login=%t approval=%t backend=%s", loggedIn, approved, status.BackendState)
			case <-time.After(50 * time.Millisecond):
			}
		}
	})
}

func tsnetExitFixture(t *testing.T, bin string) {
	ctx, cancel := context.WithTimeout(t.Context(), 55*time.Second)
	defer cancel()
	url := isolatedControl(t, false).HTTPTestServer.URL
	opts, host, origin := exitHost(t, ctx, t.TempDir(), bin)
	target := net.JoinHostPort("device-flow.test", strconv.Itoa(origin.Addr().(*net.TCPAddr).Port))
	a := newIsolatedNode(t, url, "exit-a", opts)
	bdir := t.TempDir()
	b := newIsolatedNode(t, url, "terminal-b", Options{Dir: bdir})
	aid, bid := awaitPeers(t, ctx, a, b)
	t.Log("both tsnet peers online with distinct identities")
	settings := new(exitSettings)
	terminal, _ := exitManager(t, bdir, bin, app.NewProxyMode(settings, nil))
	must(t, terminal.Start(ctx, true))
	takeover := func(ctx context.Context, on bool) error { return terminal.Takeover(ctx, on, b.DialContext) }
	must(t, a.SetSharing(true))
	if err := b.UseRemote(ctx, aid, takeover); !errors.Is(err, ErrDenied) || settings.installs != 0 {
		t.Fatal("first contact did not enforce denial", err)
	}
	grant := Permissions{Exit: true, Diagnostics: true}
	must(t, a.SetPermissions(bid, grant))
	must(t, b.UseRemote(ctx, aid, takeover))
	entry := settings.address
	if terminal.State().Document != nil || terminal.State().Running || !terminal.State().Terminal || entry == "" {
		t.Fatal("B must use A without a local core or profile")
	}
	t.Log("explicit grant activated the remote entry")
	conn := exitConnect(t, entry, target, http.StatusOK)
	_, err := io.WriteString(conn, "request")
	must(t, err)
	must(t, origin.SetDeadline(time.Now().Add(5*time.Second)))
	server, err := origin.AcceptTCP()
	must(t, err)
	defer server.Close()
	must(t, server.SetDeadline(time.Now().Add(5*time.Second)))
	readExitData(t, server, "request")
	_, err = io.WriteString(server, "reply")
	must(t, err)
	readExitData(t, conn, "reply")
	row := waitEvidence(t, a, func(st Snapshot) bool {
		return len(st.Hosted) == 1 && st.Hosted[0].Matched && st.Hosted[0].HostBytes == 5
	}).Hosted[0]
	must(t, b.Check(ctx))
	got := b.Snapshot().Forwarded
	if len(got) != 1 || !got[0].Verified() || got[0].TerminalID != bid || got[0].HostID != aid || got[0].SessionID != row.SessionID || got[0].Details != row.Details || got[0].TerminalBytes != 5 || got[0].Target != target || got[0].Outcome != HostProxy {
		t.Fatal("mismatched cross-device relay evidence", got)
	}
	checkExitRoute(t, ctx, host, row)
	t.Log("B HTTP CONNECT -> tsnet -> A Mihomo -> selected SOCKS -> echo, verified session and return bytes")
	must(t, a.SetPermissions(bid, Permissions{}))
	expectClosed(t, conn)
	expectClosed(t, server)
	if err := b.Check(ctx); !errors.Is(err, ErrDenied) || !b.Snapshot().Blocked {
		t.Fatal("revoked connection still usable", err)
	}
	exitConnect(t, entry, target, http.StatusBadGateway)
	must(t, a.SetPermissions(bid, grant))
	must(t, b.Check(ctx))
	if b.Snapshot().Blocked || !b.Snapshot().Recovered || entry != settings.address {
		t.Fatal("approved service did not resume")
	}
	must(t, b.ConfirmDirectFor(ctx, b.Snapshot().Selection(), takeover))
	if terminal.State().Terminal || settings.releases != 1 {
		t.Fatal("terminal takeover not released")
	}
}

func awaitPeers(t *testing.T, ctx context.Context, a, b *Service) (string, string) {
	t.Helper()
	for {
		_ = a.Check(ctx)
		_ = b.Check(ctx)
		left, right := a.Snapshot(), b.Snapshot()
		aid, bid := left.Self.ID, right.Self.ID
		pa, oka := right.Peer(aid)
		pb, okb := left.Peer(bid)
		if left.Self.Online && right.Self.Online && aid != "" && bid != "" && aid != bid && oka && okb && pa.Online && pb.Online {
			return aid, bid
		}
		select {
		case <-ctx.Done():
			t.Fatalf("nodes not ready: self=%v/%v peers=%d/%d", left.Self.Online, right.Self.Online, len(left.Peers), len(right.Peers))
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func TestIsolatedTSNetRenewal(t *testing.T) {
	testutil.IsolatedNetwork(t, func(t *testing.T, _ string) {
		ctx, cancel := context.WithTimeout(t.Context(), 55*time.Second)
		defer cancel()
		ctrl := isolatedControl(t, false)
		url := ctrl.HTTPTestServer.URL
		echo := newEcho(t)
		opts := echo.Options
		opts.Dir = t.TempDir()
		opts.Config = func(context.Context) ([]byte, error) { return []byte("mode: rule\nrules: []\n"), nil }
		opts.Diagnostics = func(context.Context) ([]byte, error) { return []byte("redacted"), nil }
		a := newIsolatedNode(t, url, "host", opts)
		notices := make(chan Notification, 8)
		b := newIsolatedNode(t, url, "peer", Options{Dir: t.TempDir(), Notify: func(n Notification) { notices <- n }})
		aid, bid := awaitPeers(t, ctx, a, b)
		must(t, a.SetPermissions(bid, Permissions{Config: true}))
		cfg, err := b.DownloadConfig(ctx, aid)
		must(t, err)
		if string(cfg) != "mode: rule\nrules: []\n" {
			t.Fatal("download changed bytes")
		}
		if _, err := b.Diagnostics(ctx, aid); !errors.Is(err, ErrDenied) {
			t.Fatal("config grant exposed diagnostics", err)
		}
		grant := Permissions{Exit: true, Diagnostics: true}
		must(t, a.SetPermissions(bid, grant))
		if _, err := b.DownloadConfig(ctx, aid); !errors.Is(err, ErrDenied) {
			t.Fatal("diagnostics grant exposed config", err)
		}
		data, err := b.Diagnostics(ctx, aid)
		must(t, err)
		if string(data) != "redacted" {
			t.Fatal("diagnostics changed")
		}
		must(t, a.SetSharing(true))
		must(t, b.UseRemote(ctx, aid, acceptSwitch))
		public, err := b.DialContext(ctx, "tcp", "public.test:443")
		must(t, err)
		defer public.Close()
		transferred(t, public)
		if _, err := b.DialContext(ctx, "tcp", "protected.test:443"); !errors.Is(err, ErrProtected) {
			t.Fatal("ungranted resource", err)
		}
		must(t, a.SetPermissions(bid, Permissions{Exit: true, Diagnostics: true, Secure: true}))
		private, err := b.DialContext(ctx, "tcp", "protected.test:443")
		must(t, err)
		defer private.Close()
		transferred(t, private)
		must(t, a.SetPermissions(bid, grant))
		expectClosed(t, private)
		transferred(t, public)
		echo.expect(t, []string{"public.test:443"}, []string{"protected.test:443"})
		t.Log("config, diagnosis and protected resource grants isolated over tsnet")

		must(t, b.SetEnabled(false))
		expectClosed(t, public)
		if st := b.Snapshot(); st.Mode != Remote || !st.Blocked || !st.CanReconnect || st.Self.ID != "" {
			t.Fatal("terminal failed to hold capture")
		}
		var outage Notification
		select {
		case outage = <-notices:
			if outage.ExitSelection != b.Snapshot().Selection() {
				t.Fatal("wrong outage")
			}
		case <-ctx.Done():
			t.Fatal("no notification")
		}
		// Wait for the service's own checks, without calling Check on B.
		events, stop := b.Subscribe()
		defer stop()
		must(t, b.SetEnabled(true))
		timer := time.NewTimer(18 * time.Second)
		defer timer.Stop()
		for b.Snapshot().Blocked {
			select {
			case <-events:
			case <-timer.C:
				t.Fatal("terminal did not recover automatically")
			}
		}
		if st := b.Snapshot(); st.Self.ID != bid || st.Exit.ID != aid || !st.Recovered || st.Mode != Remote || st.Exit.Permissions != grant || !st.Exit.Ready {
			t.Fatal("reconnect did not revalidate the approved exit")
		}
		if err := b.ConfirmDirectFor(ctx, outage.ExitSelection, acceptSwitch); !errors.Is(err, ErrExitChanged) {
			t.Fatal("obsolete notification changed capture", err)
		}
		fresh, err := b.DialContext(ctx, "tcp", "public.test:443")
		must(t, err)
		defer fresh.Close()
		transferred(t, fresh)
		select {
		case <-notices:
			t.Fatal("repeated notification")
		default:
		}
		must(t, b.ConfirmDirectFor(ctx, b.Snapshot().Selection(), acceptSwitch))
		must(t, a.SetEnabled(false))
		must(t, a.SetEnabled(true))
		afterA, afterB := awaitPeers(t, ctx, a, b)
		p, ok := a.Snapshot().Peer(bid)
		if afterA != aid || afterB != bid || !ok || p.Permissions != grant || a.Snapshot().Sharing || b.Snapshot().Mode != Direct {
			t.Fatal("reconnect changed sharing, grants or explicit local choice")
		}
		t.Log("both identities resumed without stale confirmation or automatic sharing")
	})
}
