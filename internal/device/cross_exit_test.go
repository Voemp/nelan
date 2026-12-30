package device

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"nelan/internal/app"
	"nelan/internal/client"
	"nelan/internal/mihomo"
	"nelan/internal/network"
	"nelan/internal/traffic"
	"nelan/tests/testutil"
)

// Only the system setting is in memory. The application connects to the
// actual HTTP listener installed by Manager.Takeover through app.ProxyMode.
type exitSettings struct {
	address            string
	installs, releases int
	restoreErr         error
}

func (s *exitSettings) Enable(_ context.Context, address string) error {
	s.installs++
	s.address = address
	return nil
}

func (s *exitSettings) Disable(context.Context) error {
	if s.restoreErr != nil {
		return s.restoreErr
	}
	s.releases++
	s.address = ""
	return nil
}

func exitManager(t *testing.T, dir, bin string, proxy *app.ProxyMode) (*client.Manager, *mihomo.Engine) {
	t.Helper()
	dir = filepath.Join(dir, "mihomo")
	engine := mihomo.New(filepath.Join(dir, "resources"), bin)
	m, err := client.Open(client.Options{Dir: dir, Core: engine, Proxy: proxy})
	must(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		must(t, m.Close(ctx))
	})
	return m, engine
}

func exitConnect(t *testing.T, entry, target string, want int) net.Conn {
	t.Helper()
	c, err := net.DialTimeout("tcp4", entry, 2*time.Second)
	must(t, err)
	t.Cleanup(func() { _ = c.Close() })
	must(t, c.SetDeadline(time.Now().Add(5*time.Second)))
	_, err = fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
	must(t, err)
	reader := bufio.NewReader(c)
	resp, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	must(t, err)
	if resp.StatusCode != want {
		t.Fatalf("CONNECT %s through %s: got %s, want %d", target, entry, resp.Status, want)
	}
	if want != http.StatusOK {
		must(t, resp.Body.Close())
		must(t, c.Close())
		return nil
	}
	// The target sends nothing until the test accepts the connection below.
	if reader.Buffered() != 0 {
		t.Fatal("unexpected bytes before the target replied")
	}
	return c
}

func exitHost(t *testing.T, ctx context.Context, dir, bin string) (Options, *client.Manager, *net.TCPListener) {
	t.Helper()
	origin, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	must(t, err)
	t.Cleanup(func() { _ = origin.Close() })
	// A's policy selects a SOCKS node. Even a malformed request can only
	// reach this one test listener. No host DNS or external dial is needed.
	node, err := network.ListenSOCKS("127.0.0.1:0", func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "tcp4", origin.Addr().String())
	})
	must(t, err)
	t.Cleanup(func() { _ = node.Close() })
	host, engine := exitManager(t, dir, bin, nil)
	raw := fmt.Appendf(nil, `mixed-port: %d
bind-address: 127.0.0.1
allow-lan: false
mode: rule
ipv6: false
geo-auto-update: false
find-process-mode: off
log-level: silent
dns: {enable: false}
tun: {enable: false}
hosts: {device-flow.test: 127.0.0.1}
proxies:
  - {name: private-node, type: socks5, server: 127.0.0.1, port: %d}
proxy-groups:
  - {name: private-group, type: select, proxies: [private-node]}
rules:
  - DOMAIN,device-flow.test,private-group
  - MATCH,REJECT
`, testutil.MixedLoopback(t).Port, node.Addr().(*net.TCPAddr).Port)
	review, err := host.Preview(ctx, "loopback", "", raw)
	must(t, err)
	must(t, host.Apply(ctx, review))
	return Options{
		Dir: dir, Ready: host.Ready, DialContext: host.DialContext,
		MihomoSnapshot: engine.Snapshot, IsProtected: func(string) bool { return false },
	}, host, origin
}

func checkExitRoute(t *testing.T, ctx context.Context, host *client.Manager, row Evidence) {
	t.Helper()
	must(t, host.Poll(ctx))
	state := host.State()
	for _, r := range state.Traffic.Records {
		if r.CoreID == row.Details.TrackerID && r.State == traffic.Active {
			rule, ok := state.Index.Match(r)
			if !ok || rule.Target != "private-group" || r.Group() != rule.Target || r.Node() != "private-node" ||
				r.Target() != row.Target || r.SourcePort != strconv.Itoa(int(row.Details.SourcePort)) ||
				int(row.Details.InboundPort) != state.Document.MixedPort {
				t.Fatalf("unverified A route: %+v for %+v", r, row)
			}
			return
		}
	}
	t.Fatalf("A has no live tracker for %+v", row)
}

func readExitData(t *testing.T, c net.Conn, want string) {
	t.Helper()
	data := make([]byte, len(want))
	_, err := io.ReadFull(c, data)
	must(t, err)
	if string(data) != want {
		t.Fatalf("received %q, want %q", data, want)
	}
}

func TestRealMihomoDeviceExitHTTPConnect(t *testing.T) {
	bin := os.Getenv("NELAN_MIHOMO_TEST_BINARY")
	if bin == "" {
		t.Skip("set NELAN_MIHOMO_TEST_BINARY to the verified local sidecar")
	}
	if !filepath.IsAbs(bin) {
		t.Fatal("an absolute sidecar path is required")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	root := t.TempDir()
	t.Setenv("NELAN_CONFIG_DIR", root)
	opts, host, origin := exitHost(t, ctx, filepath.Join(root, "A"), bin)
	target := net.JoinHostPort("device-flow.test", strconv.Itoa(origin.Addr().(*net.TCPAddr).Port))
	bDir := filepath.Join(root, "B")

	// The authenticated carrier is private to package device. Use the same
	// client callbacks as the desktop on both sides of that seam.
	mesh := newLoopNet()
	a := mesh.start(t, "A", opts)
	b := mesh.start(t, "B", Options{Dir: bDir})
	settings := new(exitSettings)
	terminal, _ := exitManager(t, bDir, bin, app.NewProxyMode(settings, nil))
	must(t, terminal.Start(ctx, true))
	takeover := func(ctx context.Context, remote bool) error {
		return terminal.Takeover(ctx, remote, b.DialContext)
	}
	must(t, a.SetSharing(true))
	if err := b.UseRemote(ctx, "A", takeover); !errors.Is(err, ErrDenied) || settings.installs != 0 {
		t.Fatalf("ungranted exit changed the system proxy: %+v, %v", settings, err)
	}
	grant := Permissions{Exit: true, Diagnostics: true}
	must(t, a.SetPermissions("B", grant))
	must(t, b.UseRemote(ctx, "A", takeover))
	entry := settings.address
	if ip, _, err := net.SplitHostPort(entry); err != nil || ip != "127.0.0.1" {
		t.Fatalf("unexpected proxy endpoint %q", entry)
	}
	checkCapture := func(blocked bool) {
		t.Helper()
		st, local := b.Snapshot(), terminal.State()
		if st.Mode != Remote || st.Exit.ID != "A" || st.Blocked != blocked || !st.Self.Online ||
			!local.Terminal || !local.Proxy || local.ProxyTarget != entry || settings.address != entry ||
			settings.installs != 1 || settings.releases != 0 {
			t.Fatalf("lost terminal takeover: %+v, proxy %q, settings %+v", st, local.ProxyTarget, settings)
		}
		if local.Document != nil || local.Running || local.Process.Running || local.Tun || st.Exit.Permissions.Config {
			t.Fatal("B acquired a local profile, core, TUN or configuration grant")
		}
		if _, err := os.Stat(filepath.Join(terminal.Dir(), "config.yaml")); !os.IsNotExist(err) {
			t.Fatalf("unexpected profile on B: %v", err)
		}
	}

	var previous Evidence
	openStream := func(request, reply string) (net.Conn, net.Conn) {
		t.Helper()
		checkCapture(false)
		if st := b.Snapshot(); !st.Exit.Ready || !st.Exit.Permissions.Exit || st.Recovered != (previous.SessionID != "") {
			t.Fatalf("A not ready or recovery missing: %+v", st)
		}
		appConn := exitConnect(t, entry, target, http.StatusOK)
		_, err := io.WriteString(appConn, request)
		must(t, err)
		must(t, origin.SetDeadline(time.Now().Add(5*time.Second)))
		server, err := origin.AcceptTCP()
		must(t, err)
		t.Cleanup(func() { _ = server.Close() })
		must(t, server.SetDeadline(time.Now().Add(5*time.Second)))
		readExitData(t, server, request)
		_, err = io.WriteString(server, reply)
		must(t, err)
		readExitData(t, appConn, reply)
		row := waitEvidence(t, a, func(st Snapshot) bool {
			return len(st.Hosted) == 1 && st.Hosted[0].Matched
		}).Hosted[0]
		must(t, b.Check(ctx))
		st := b.Snapshot()
		if len(st.Forwarded) != 1 {
			t.Fatalf("unexpected B sessions: %+v", st.Forwarded)
		}
		got := st.Forwarded[0]
		if !got.Verified() || got.Closed || row.Closed || got.HostID != "A" || got.TerminalID != "B" || got.Target != target ||
			got.AcceptedAt.IsZero() || !got.AcceptedAt.Equal(row.AcceptedAt) ||
			got.SessionID != row.SessionID || got.SessionID == previous.SessionID || got.Outcome != HostProxy ||
			got.Details != row.Details || got.Details.Rule != "Domain" || !exitRef.MatchString(got.Details.ExitRef) ||
			got.Details.TrackerID == previous.Details.TrackerID || got.HostBytes != int64(len(reply)) ||
			got.TerminalBytes != got.HostBytes || row.HostBytes != got.HostBytes || row.TerminalBytes != 0 {
			t.Fatalf("unrelated or incomplete evidence: A %+v, B %+v", row, got)
		}
		checkExitRoute(t, ctx, host, row)
		previous = got
		return appConn, server
	}
	blocked := func(want error) {
		t.Helper()
		if err := b.Check(ctx); !errors.Is(err, want) {
			t.Fatalf("expected %v, got %v", want, err)
		}
		checkCapture(true)
		exitConnect(t, entry, target, http.StatusBadGateway)
		if rows := b.Snapshot().Forwarded; len(rows) != 0 {
			t.Fatalf("blocked entry retained remote sessions: %+v", rows)
		}
	}

	first, firstTarget := openStream("request", "first reply")
	must(t, a.SetPermissions("B", Permissions{}))
	expectClosed(t, first)
	expectClosed(t, firstTarget)
	blocked(ErrDenied)
	must(t, a.SetPermissions("B", grant))
	must(t, b.Check(ctx))
	second, secondTarget := openStream("retry", "authorized again")
	mesh.online("A", false)
	blocked(ErrOffline)
	expectClosed(t, second)
	expectClosed(t, secondTarget)
	must(t, a.SetSharing(false))
	mesh.online("A", true)
	must(t, a.Check(ctx))
	blocked(ErrUnavailable)
	if exit := b.Snapshot().Exit; !exit.Online || !exit.Permissions.Exit || exit.Sharing || exit.Ready {
		t.Fatalf("return to the mesh changed the grant or restarted sharing: %+v", exit)
	}
	must(t, a.SetSharing(true))
	must(t, b.Check(ctx))
	third, thirdTarget := openStream("after outage", "reconnected")

	settings.restoreErr = errors.New("restore failed")
	if err := b.ConfirmDirect(ctx, takeover); !errors.Is(err, settings.restoreErr) {
		t.Fatalf("failed restore was ignored: %v", err)
	}
	checkCapture(false)
	_, err := io.WriteString(third, "still captured")
	must(t, err)
	readExitData(t, thirdTarget, "still captured")
	settings.restoreErr = nil
	must(t, b.ConfirmDirect(ctx, takeover))
	expectClosed(t, third)
	expectClosed(t, thirdTarget)
	must(t, b.Check(ctx))
	if st := b.Snapshot(); st.Mode != Direct || st.Blocked || len(st.Forwarded) != 0 || st.Exit.ID != "" {
		t.Fatalf("explicit direct selection lost: %+v", st)
	}
	if st := terminal.State(); st.Terminal || st.Proxy || st.ProxyTarget != "" || settings.address != "" || settings.releases != 1 {
		t.Fatalf("system proxy still captured: %+v", settings)
	}
	rebound, err := net.Listen("tcp4", entry)
	must(t, err)
	must(t, rebound.Close())
}
