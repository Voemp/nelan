package access

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/proxy"
	"nelan/internal/network"
	"nelan/internal/network/routing"
	"nelan/tests/testutil"
)

// Run the real core only when the caller supplies a local binary. Both
// outbounds are loopback SOCKS servers terminating at in-memory mock sessions.
// There is no direct route, DNS lookup, provider, TUN or system proxy.
func TestBridgeThroughMihomo(t *testing.T) {
	exe := os.Getenv("NELAN_TEST_MIHOMO")
	if exe == "" {
		t.Skip("local Mihomo executable not set")
	}
	fallback := &testGateway{id: "ordinary"}
	ln, err := network.ListenSOCKS("127.0.0.1:0", fallback.DialContext)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	held, err := net.ListenTCP("tcp4", testutil.MixedLoopback(t))
	if err != nil {
		t.Fatal(err)
	}
	inbound := held.Addr().String()
	config := fmt.Sprintf(`socks-port: %d
bind-address: 127.0.0.1
allow-lan: false
mode: rule
log-level: error
find-process-mode: off
geo-auto-update: false
dns: {enable: false}
proxies:
  - {name: ordinary, type: socks5, server: 127.0.0.1, port: %d}
proxy-groups:
  - {name: general, type: select, include-all-proxies: true}
rules:
  - MATCH,general
`,
		held.Addr().(*net.TCPAddr).Port, ln.Addr().(*net.TCPAddr).Port)
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	g := &testGateway{id: "vpn", rules: []routing.Resource{
		resource("site", "app.test"), resource("wild", "*.wild.test"), resource("disabled", "off.test"),
		{AppID: "ip", First: netip.MustParseAddr("192.0.2.5"), Last: netip.MustParseAddr("192.0.2.18"), FirstPort: 5000, LastPort: 5002, Protocol: "all"},
		{AppID: "v6", First: netip.MustParseAddr("2001:db8::"), Last: netip.MustParseAddr("2001:db8::f"), FirstPort: 443, LastPort: 443, Protocol: "tcp"},
	}}
	s := openGateway(t, g)
	if err := s.SetEnabled("vpn", "disabled", false); err != nil {
		t.Fatal(err)
	}
	b := enabledBridge(t, s, nil)
	draft, err := b.Candidate([]byte(config))
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Preflight(draft.YAML); err != nil {
		t.Fatal(err)
	}
	stop := startLocalCore(t, exe, inbound, draft.YAML)
	if err := b.Applied(draft.YAML); err != nil {
		t.Fatal(err)
	}
	d := socksDial(t, inbound)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("bridge: %+v, vpn=%d, ordinary=%d", b.Status(), g.calls.Load(), fallback.calls.Load())
		}
	})
	route := func(address, via string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		c, err := d.DialContext(ctx, "tcp", address)
		if err != nil {
			t.Fatalf("dial %s: %v", address, err)
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(3 * time.Second))
		if _, err := c.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
		verifyGateway(t, c, via+" tcp "+target(t, address).Address())
	}
	route("APP.TEST.:443", "vpn")
	route("deep.node.wild.test:443", "vpn")
	route("192.0.2.5:5000", "vpn")
	route("192.0.2.18:5002", "vpn")
	route("[2001:db8::a]:443", "vpn")
	route("app.test:80", "ordinary")
	route("wild.test:443", "ordinary")
	route("192.0.2.4:5000", "ordinary")
	route("192.0.2.18:5003", "ordinary")
	route("public.test:443", "ordinary")
	before := fallback.calls.Load()
	expectCoreBlock(t, d, "off.test:443")
	if err := s.Disconnect("vpn", false); err != nil {
		t.Fatal(err)
	}
	expectCoreBlock(t, d, "app.test:443")
	if err := b.SetEnabled(false); err != nil {
		t.Fatal(err)
	}
	expectCoreBlock(t, d, "192.0.2.5:5000")
	if fallback.calls.Load() != before {
		t.Fatal("unexpected fallback after a disconnect or disable")
	}
	off, err := b.Uninstall(draft.YAML)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Preflight(off.YAML); err != nil {
		t.Fatal(err)
	}
	stop()
	stop = startLocalCore(t, exe, inbound, off.YAML)
	defer stop()
	before = fallback.calls.Load()
	if err := b.Applied(off.YAML); err != nil {
		t.Fatal(err)
	}
	expectCoreBlock(t, d, "app.test:443")
	expectCoreBlock(t, d, "192.0.2.5:5001")
	expectCoreBlock(t, d, "child.wild.test:443")
	if fallback.calls.Load() != before || g.calls.Load() != 5 {
		t.Fatalf("unexpected fallback or extra tunnel: %d / %d", fallback.calls.Load(), g.calls.Load())
	}
	route("public.test:443", "ordinary")
}

func expectCoreBlock(t *testing.T, d proxy.ContextDialer, address string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	c, err := d.DialContext(ctx, "tcp", address)
	if err != nil {
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		return
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(4 * time.Second))
	_, _ = c.Write([]byte("x"))
	n, err := c.Read(make([]byte, 1))
	var ne net.Error
	if n != 0 || err == nil || errors.As(err, &ne) && ne.Timeout() {
		t.Fatalf("expected %s to be rejected, got %d byte(s), %v", address, n, err)
	}
}

func startLocalCore(t *testing.T, exe, inbound string, raw []byte) func() {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	cmd := exec.CommandContext(ctx, exe, "-d", dir, "-f", file)
	var out bytes.Buffer
	cmd.Stderr, cmd.Stdout = &out, &out
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	stop := sync.OnceFunc(func() {
		cancel()
		<-done
		if t.Failed() {
			t.Log(out.String())
		}
	})
	t.Cleanup(stop)
	timeout := time.After(5 * time.Second)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	dialer := socksDial(t, inbound)
	const want = "ordinary tcp ready.test:443"
	for {
		select {
		case <-done:
			t.Fatalf("local core stopped: %s", out.String())
		case <-timeout:
			t.Fatal("local core did not start")
		case <-tick.C:
			// The core may bind its inbound before it starts processing
			// routes. Require the mock ordinary endpoint's reply.
			probe, end := context.WithTimeout(ctx, 300*time.Millisecond)
			c, err := dialer.DialContext(probe, "tcp", "ready.test:443")
			end()
			if err != nil {
				continue
			}
			_ = c.SetDeadline(time.Now().Add(300 * time.Millisecond))
			_, _ = c.Write([]byte("x"))
			var got [len(want)]byte
			_, err = io.ReadFull(c, got[:])
			_ = c.Close()
			if err == nil && string(got[:]) == want {
				return stop
			}
		}
	}
}
