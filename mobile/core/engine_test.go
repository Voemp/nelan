package core

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/metacubex/mihomo/component/dialer"
	"github.com/metacubex/mihomo/transport/socks5"
	"github.com/metacubex/mihomo/tunnel"
	"github.com/metacubex/mihomo/tunnel/statistic"
	"golang.org/x/net/proxy"
)

// Even a configuration regression must not cause a test to dial an external
// service. UDP listeners have wildcard bind addresses and an ephemeral port.
func TestMain(m *testing.M) {
	dialer.DefaultSocketHook = func(network, address string, c syscall.RawConn) error {
		host, port, _ := net.SplitHostPort(address)
		ip, _ := netip.ParseAddr(host)
		if !ip.IsLoopback() && !(strings.HasPrefix(network, "udp") && (port == "0" || address == "")) {
			return errors.New("non-loopback dial refused in test")
		}
		return protectSocket(network, address, c)
	}
	os.Exit(m.Run())
}

func control(t *testing.T, req Request) Response {
	t.Helper()
	out := Call(req)
	if !out.OK {
		t.Fatalf("%s: %s", req.Op, out.Error)
	}
	return out
}

func startLoopback(t *testing.T, source string) string {
	t.Helper()
	home := t.TempDir()
	p := control(t, Request{Op: "review", YAML: source})
	out := control(t, Request{Op: "start", Mode: "loopback", YAML: source, Home: home, Revision: p.Revision})
	t.Cleanup(func() { Call(Request{Op: "stop"}); SetProtect(nil) })
	if !out.Running || out.Revision != p.Revision || tunnel.Status() != tunnel.Running {
		t.Fatal("not running")
	}
	return home
}

func listener(t *testing.T) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}
func freePort(t *testing.T) int {
	l := listener(t)
	p := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	return p
}
func echoServer(t *testing.T) int {
	l := listener(t)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

func loopYAML(port int) string {
	return fmt.Sprintf(`# Keep order, including the nested reference
mixed-port: %d
mode: rule
ipv6: false
hosts: {echo.test: 127.0.0.1}
proxy-groups:
  - {name: Path, type: select, proxies: [Choice, REJECT]}
  - {name: Choice, type: select, proxies: [DIRECT, REJECT]}
rules:
  - DOMAIN,echo.test,Path
  - MATCH,REJECT
`, port)
}

func socksDial(t *testing.T, port, target int) net.Conn {
	t.Helper()
	d, err := proxy.SOCKS5("tcp", fmt.Sprintf("127.0.0.1:%d", port), nil, &net.Dialer{Timeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	c, err := d.Dial("tcp", fmt.Sprintf("echo.test:%d", target))
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	t.Cleanup(func() { _ = c.Close() })
	return c
}
func roundTrip(c net.Conn) error {
	sent := []byte("nelan-loopback")
	if _, err := c.Write(sent); err != nil {
		return err
	}
	got := make([]byte, len(sent))
	if _, err := io.ReadFull(c, got); err != nil {
		return err
	}
	if !bytes.Equal(sent, got) {
		return errors.New("payload mismatch")
	}
	return nil
}
func mustEcho(t *testing.T, c net.Conn) {
	t.Helper()
	if err := roundTrip(c); err != nil {
		t.Fatal(err)
	}
}

// An echo may reach the client just before the upstream relay publishes
// its accounting callback. Wait for evidence, never synthesize the counts.
func awaitSnapshot(t *testing.T, ready func(Response) bool) Response {
	t.Helper()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(3 * time.Millisecond)
	defer tick.Stop()
	for {
		out := control(t, Request{Op: "snapshot"})
		if ready(out) {
			return out
		}
		select {
		case <-deadline.C:
			t.Fatalf("missing tracker evidence, connections=%d up=%d down=%d", len(out.Connections), out.UploadTotal, out.DownloadTotal)
		case <-tick.C:
		}
	}
}

func TestRealMihomoSelectionAndTracker(t *testing.T) {
	target, port := echoServer(t), freePort(t)
	source := loopYAML(port)
	home := startLoopback(t, source)
	c := socksDial(t, port, target)
	mustEcho(t, c)
	out := awaitSnapshot(t, func(out Response) bool {
		return len(out.Connections) == 1 && out.Connections[0].Upload > 0 && out.Connections[0].Download > 0
	})
	conn := out.Connections[0]
	if conn.ID == "" || conn.Host != "echo.test" || int(conn.DestinationPort) != target || conn.Rule != "Domain" || conn.RulePayload != "echo.test" ||
		conn.Revision != digest(source) || conn.Upload == 0 || conn.Download == 0 ||
		!slices.Equal(conn.Chains, []string{"DIRECT", "Choice", "Path"}) {
		t.Fatalf("unexpected projection %+v", conn)
	}
	if out.Rules[0].Hits != 1 || out.Rules[1].Hits != 0 || out.UploadTotal == 0 || out.DownloadTotal == 0 {
		t.Fatal("missing live match/byte counters")
	}
	out = control(t, Request{Op: "select", Group: "Choice", Node: "REJECT", Base: digest(source)})
	if out.Groups[1].Now != "REJECT" || out.Revision != digest(source) || out.Connections[0].ID != conn.ID {
		t.Fatal("select changed YAML or old tracker")
	}
	mustEcho(t, c)
	rejected := socksDial(t, port, target)
	if err := roundTrip(rejected); err == nil {
		t.Fatal("new stream used old selection")
	}
	if out := Call(Request{Op: "select", Group: "Choice", Node: "unknown"}); out.OK || out.Groups[1].Now != "REJECT" {
		t.Fatal("invalid choice changed runtime")
	}
	control(t, Request{Op: "select", Group: "Choice", Node: "DIRECT"})
	mustEcho(t, socksDial(t, port, target))
	if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
		t.Fatal("core created a second persisted configuration")
	}
	if out := control(t, Request{Op: "stop"}); out.Running || tunnel.Status() != tunnel.Suspend || statistic.DefaultManager.Get(conn.ID) != nil {
		t.Fatal("resources survived stop")
	}
	if err := roundTrip(c); err == nil {
		t.Fatal("stopped connection still usable")
	}
	control(t, Request{Op: "stop"})
	control(t, Request{Op: "recover", Mode: "loopback", YAML: source, Home: home, Revision: digest(source)})
	mustEcho(t, socksDial(t, port, target))
}

func TestSelectionBoundToLiveChoices(t *testing.T) {
	raw := loopYAML(freePort(t))
	home := startLoopback(t, raw)
	snapshot := func() Response { return control(t, Request{Op: "snapshot"}) }
	before := snapshot()
	if before.SelectionID == "" || snapshot().SelectionID != before.SelectionID {
		t.Fatal("selection ID missing or changed on read")
	}
	choose := Request{Op: "select", Group: "Choice", Node: "REJECT", Base: before.Revision, SelectionID: before.SelectionID}
	first := control(t, choose)
	if first.SelectionID == before.SelectionID || first.Groups[1].Now != "REJECT" {
		t.Fatal("selection was not confirmed")
	}
	undo := choose
	undo.Node, undo.SelectionID = "DIRECT", first.SelectionID
	restored := control(t, undo)
	assertStale := func(current Response) {
		t.Helper()
		got := Call(choose)
		if got.OK || !got.Running || got.SelectionID != current.SelectionID || got.Revision != before.Revision || got.Groups[1].Now != "DIRECT" {
			t.Fatal("accepted a stale selection or mutated state on rejection")
		}
	}
	assertStale(restored)
	choose.SelectionID = restored.SelectionID
	other := raw + "# changed\n"
	next := control(t, Request{Op: "reload", Base: before.Revision, YAML: other, Revision: digest(other)})
	back := control(t, Request{Op: "reload", Base: next.Revision, YAML: raw, Revision: before.Revision})
	assertStale(back)
	choose.SelectionID = back.SelectionID
	control(t, Request{Op: "stop"})
	restarted := control(t, Request{Op: "recover", Mode: "loopback", YAML: raw, Home: home, Revision: before.Revision})
	assertStale(restarted)
	choose.SelectionID = restarted.SelectionID
	control(t, choose)
}

func TestReviewMismatchAndFailedReloadKeepApprovedRevision(t *testing.T) {
	target, port := echoServer(t), freePort(t)
	source := loopYAML(port)
	req := Request{Op: "start", Mode: "loopback", YAML: source + "# edited", Revision: digest(source), Home: t.TempDir()}
	if out := Call(req); out.OK || out.Running || out.Error != errRevision.Error() {
		t.Fatal("started unreviewed bytes")
	}
	startLoopback(t, source)
	baseline := socksDial(t, port, target)
	mustEcho(t, baseline)
	blocked := listener(t)
	invalidPort := loopYAML(blocked.Addr().(*net.TCPAddr).Port)
	for _, bad := range []string{"rules: [", invalidPort, "allow-lan: true\n" + source} {
		out := Call(Request{Op: "reload", Base: digest(source), Revision: digest(bad), YAML: bad})
		if out.OK || out.Revision != digest(source) || !out.Running {
			t.Fatal("failed validation replaced known-good service")
		}
		mustEcho(t, baseline)
	}
	// Valid static document, invalid option detected by the pinned compiler.
	bad := strings.Replace(source, "type: select", "type: select, expected-status: broken", 1)
	out := Call(Request{Op: "reload", Base: digest(source), Revision: digest(bad), YAML: bad})
	if out.OK || !out.Running || out.Revision != digest(source) {
		t.Fatal("upstream parse failure did not restore service")
	}
	mustEcho(t, socksDial(t, port, target))
	next := loopYAML(freePort(t)) + "# new\n"
	out = control(t, Request{Op: "reload", Base: digest(source), Revision: digest(next), YAML: next})
	if out.Revision != digest(next) || out.Rules[0].Hits != 0 || out.MixedPort == port {
		t.Fatal("wrong generation")
	}
	mustEcho(t, socksDial(t, out.MixedPort, target))
	if Call(Request{Op: "reload", Base: digest(source), Revision: digest(source), YAML: source}).OK {
		t.Fatal("stale reload succeeded")
	}
	if Call(Request{Op: "select", Base: digest(source), Group: "Choice", Node: "REJECT"}).OK {
		t.Fatal("stale selection succeeded")
	}
}

func TestStopClosesPendingHandshakeAndProtectionFailsClosed(t *testing.T) {
	var called atomic.Bool
	SetProtect(func(int) bool { called.Store(true); return false })
	target, port := echoServer(t), freePort(t)
	startLoopback(t, loopYAML(port))
	c := socksDial(t, port, target)
	if err := roundTrip(c); err == nil || !called.Load() {
		t.Fatal("denied protection still dialed")
	}
	if out := control(t, Request{Op: "snapshot"}); out.BlockedSockets == 0 {
		t.Fatal("denied socket was not reported")
	}
	pending, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer pending.Close()
	_ = pending.SetDeadline(time.Now().Add(time.Second))
	_, _ = pending.Write([]byte{5, 1, 0})
	if _, err := io.ReadFull(pending, make([]byte, 2)); err != nil {
		t.Fatal(err)
	}
	control(t, Request{Op: "stop"})
	if _, err := pending.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("pending handshake not closed")
	}
}

func TestSelectionConcurrentWithTraffic(t *testing.T) {
	target, port := echoServer(t), freePort(t)
	source := strings.Replace(loopYAML(port), "[DIRECT, REJECT]", "[DIRECT, alt]", 1) + "proxies: [{name: alt, type: direct}]\n"
	startLoopback(t, source)
	var wg sync.WaitGroup
	wg.Go(func() {
		for i := range 80 {
			out := Call(Request{Op: "select", Group: "Choice", Node: []string{"DIRECT", "alt"}[i%2]})
			if !out.OK {
				t.Error(out.Error)
				return
			}
		}
	})
	for range 12 {
		c := socksDial(t, port, target)
		mustEcho(t, c)
		_ = c.Close()
	}
	wg.Wait()
}

func TestStopJoinsNativeSocketCallbacks(t *testing.T) {
	l := listener(t)
	raw, err := l.(*net.TCPListener).SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	SetProtect(func(int) bool {
		close(entered)
		<-release
		return true
	})
	startLoopback(t, loopYAML(freePort(t)))
	defer resume()
	// A background worker can be in a callback without owning an inbound
	// connection. It must still be joined before the service releases JNI.
	dialed := make(chan error, 1)
	go func() { dialed <- protectSocket("tcp", l.Addr().String(), raw) }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("callback not invoked")
	}
	done := make(chan Response, 1)
	go func() { done <- Call(Request{Op: "stop"}) }()
	deadline := time.Now().Add(2 * time.Second)
	for egress.Load() != nil {
		if time.Now().After(deadline) {
			t.Fatal("socket guard was not revoked")
		}
		runtime.Gosched()
	}
	select {
	case <-done:
		t.Fatal("stop returned while the JNI callback was still running")
	default:
	}
	resume()
	if err := <-dialed; err == nil {
		t.Fatal("socket allowed after revocation")
	}
	if out := <-done; !out.OK || out.Running {
		t.Fatal("stop failed")
	}
	if err := protectSocket("tcp", l.Addr().String(), raw); err == nil {
		t.Fatal("post-stop dial accepted")
	}
}

func TestSOCKSOutboundPreservesDomainAndProtectsSocket(t *testing.T) {
	relay := listener(t)
	target := make(chan string, 1)
	go func() {
		c, err := relay.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(3 * time.Second))
		dst, cmd, _, err := socks5.ServerHandshake(c, nil)
		if err != nil || cmd != socks5.CmdConnect {
			return
		}
		target <- dst.String()
		_, _ = io.Copy(c, c)
	}()
	var protected atomic.Int32
	SetProtect(func(int) bool { protected.Add(1); return true })
	port := freePort(t)
	source := fmt.Sprintf(`mixed-port: %d
ipv6: false
dns: {enable: true, nameserver: [rcode://refused]}
proxies:
  - {name: relay, type: socks5, server: 127.0.0.1, port: %d}
proxy-groups:
  - {name: choice, type: select, proxies: [relay, REJECT]}
rules: ["DOMAIN,echo.test,choice", "MATCH,REJECT"]
`, port, relay.Addr().(*net.TCPAddr).Port)
	startLoopback(t, source)
	mustEcho(t, socksDial(t, port, 32123))
	if dst := <-target; dst != "echo.test:32123" || protected.Load() != 1 {
		t.Fatalf("relay target=%q protected=%d", dst, protected.Load())
	}
	out := control(t, Request{Op: "snapshot"})
	if len(out.Connections) != 1 || !slices.Equal(out.Connections[0].Chains, []string{"relay", "choice"}) || out.Rules[0].Hits != 1 {
		t.Fatal("relay or group missing from live tunnel snapshot")
	}
}

func TestHTTPConnectAndRecursiveMixedPortRejection(t *testing.T) {
	target, port := echoServer(t), freePort(t)
	startLoopback(t, loopYAML(port))
	c, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	_, err = fmt.Fprintf(c, "CONNECT echo.test:%d HTTP/1.1\r\nHost: echo.test:%d\r\n\r\n", target, target)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: http.MethodConnect})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT response %v", err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	mustEcho(t, c)
	if out := control(t, Request{Op: "snapshot"}); len(out.Connections) != 1 || out.Connections[0].Host != "echo.test" {
		t.Fatal("CONNECT lost its target name")
	}
	// echo.test resolves to loopback. A dial to this very listener must be
	// rejected before another mixed-port handshake can start.
	if err := roundTrip(socksDial(t, port, port)); err == nil {
		t.Fatal("accepted a recursive proxy connection")
	}
	if out := control(t, Request{Op: "snapshot"}); out.BlockedSockets == 0 {
		t.Fatal("recursive dial was not blocked in the socket hook")
	}
}

func autoYAML(port int, url string) string {
	return fmt.Sprintf(`mixed-port: %d
ipv6: false
hosts: {echo.test: 127.0.0.1}
proxy-groups:
  - {name: auto, type: fallback, url: '%s', interval: 60, proxies: [REJECT, DIRECT]}
rules: ["DOMAIN,echo.test,auto", "MATCH,REJECT"]
`, port, url)
}

func TestRealFallbackGroupHealth(t *testing.T) {
	var probes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "HEAD" {
			probes.Add(1)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	target, port := echoServer(t), freePort(t)
	source := autoYAML(port, srv.URL)
	control(t, Request{Op: "review", YAML: source})
	if probes.Load() != 0 {
		t.Fatal("review dialed health URL")
	}
	startLoopback(t, source)
	awaitSnapshot(t, func(out Response) bool {
		return probes.Load() > 0 && out.Groups[0].Now == "DIRECT"
	})
	mustEcho(t, socksDial(t, port, target))
	out := Call(Request{Op: "select", Group: "auto", Node: "REJECT"})
	if out.OK || out.Groups[0].Now != "DIRECT" || out.Rules[0].Hits != 1 || len(out.Connections) != 1 ||
		!slices.Equal(out.Connections[0].Chains, []string{"DIRECT", "auto"}) {
		t.Fatal("automatic fallback was overridden or did not use a live node")
	}
}

func TestImmediateStopWithPendingHealthCheck(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()
	startLoopback(t, autoYAML(freePort(t), srv.URL))
	control(t, Request{Op: "stop"})
}
