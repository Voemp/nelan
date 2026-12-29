package integration_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nelan/internal/app"
	"nelan/internal/client"
	"nelan/internal/diagnosis"
	"nelan/internal/mihomo"
	"nelan/internal/traffic"
)

// This test never instantiates a system proxy backend, a route controller or
// a login service. Only the opted-in executable and loopback addresses are used.
type testCapture struct{ address string }

func (c *testCapture) Enable(_ context.Context, a string) error { c.address = a; return nil }
func (c *testCapture) Disable(context.Context) error            { c.address = ""; return nil }

func TestClientThroughMihomo(t *testing.T) {
	bin := os.Getenv("NELAN_MIHOMO_TEST_BINARY")
	if bin == "" {
		t.Skip("set NELAN_MIHOMO_TEST_BINARY to run against a local sidecar")
	}
	if !filepath.IsAbs(bin) {
		t.Fatal("need an absolute executable path")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	osProxy := new(testCapture)
	options := client.Options{Dir: t.TempDir(), Core: mihomo.New(t.TempDir(), bin), Proxy: app.NewProxyMode(osProxy, nil)}
	open := func() *client.Manager {
		m, err := client.Open(options)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := m.Close(context.Background()); err != nil {
				t.Error(err)
			}
		})
		if err := m.Start(ctx, true); err != nil {
			t.Fatal(err)
		}
		return m
	}
	m := open()
	if m.State().Running || m.State().Document != nil {
		t.Fatal("created unsolicited profile")
	}
	server, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	go func() {
		for {
			c, err := server.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(20 * time.Second))
				if _, err := c.Write([]byte("ready")); err == nil {
					_, _ = io.Copy(c, c)
				}
			}()
		}
	}()
	addr := server.Addr().String()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	raw := []byte(fmt.Sprintf(`# 审阅后的原文
mixed-port: %d
allow-lan: false
bind-address: 127.0.0.1
mode: rule
ipv6: false
geo-auto-update: false
log-level: silent
find-process-mode: off
dns: {enable: false}
tun: {enable: false}
proxy-groups:
  - name: Test
    type: select
    proxies: [DIRECT, REJECT]
rules:
  - MATCH,Test
`, port))
	apply := func(data []byte) string {
		t.Helper()
		review, err := m.Preview(ctx, "本机导入", client.Version(m.State().Document), data)
		if err != nil {
			t.Fatal(err)
		}
		if len(review.Blockers) != 0 {
			t.Fatal(review.Blockers)
		}
		if err = m.Apply(ctx, review); err != nil {
			t.Fatal(err)
		}
		current := m.State()
		if !current.Running || !bytes.Equal(current.Document.Raw, data) || !m.Ready(ctx) {
			t.Fatal("not running as approved")
		}
		return current.Document.Version
	}
	v1 := apply(raw)
	if _, err := m.Switch(ctx, client.System, true, v1, nil); err != nil || osProxy.address != client.Loopback(port) {
		t.Fatal(osProxy.address, err)
	}
	if _, err := m.DialContext(ctx, "tcp", osProxy.address); err == nil {
		t.Fatal("allowed self loop")
	}
	newStream := func() (net.Conn, traffic.Record) {
		t.Helper()
		var c net.Conn
		var err error
		data := make([]byte, 5)
		for range 12 {
			c, err = m.DialContext(ctx, "tcp", addr)
			if err == nil {
				_ = c.SetDeadline(time.Now().Add(2 * time.Second))
				if _, err = io.ReadFull(c, data); err == nil && string(data) == "ready" {
					break
				}
				_ = c.Close()
			}
			time.Sleep(40 * time.Millisecond)
		}
		if err != nil || string(data) != "ready" {
			t.Fatal("local target did not answer", err)
		}
		t.Cleanup(func() { _ = c.Close() })
		if err := m.Poll(ctx); err != nil {
			t.Fatal(err)
		}
		snap, err := options.Core.Snapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		track, ok := mihomo.MatchSOCKS(snap, c, addr)
		if !ok {
			t.Fatalf("no unique tracker for %v -> %v: %+v", c.LocalAddr(), c.RemoteAddr(), snap.Connections)
		}
		if _, ok := mihomo.MatchSOCKS(snap, c, "another.invalid:80"); ok {
			t.Fatal("wrong target matched")
		}
		snap.Connections = append(snap.Connections, track)
		if _, ok := mihomo.MatchSOCKS(snap, c, addr); ok {
			t.Fatal("ambiguous socket matched")
		}
		for _, r := range m.State().Traffic.Records {
			if r.CoreID == track.ID && r.State == traffic.Active {
				if r.Node() != "DIRECT" || r.Group() != "Test" || r.Version != m.State().Document.Version {
					t.Fatalf("route: %+v", r)
				}
				if _, ok := m.State().Index.Match(r); !ok {
					t.Fatalf("could not locate rule for %+v", r)
				}
				return c, r
			}
		}
		t.Fatal("stream not correlated")
		return nil, traffic.Record{}
	}
	old, r := newStream()
	defer old.Close()
	result, err := m.Check(ctx, r)
	v := diagnosis.Verify(r, "Test", result)
	if err != nil || v.Source.ID == "" || v.Reachability != diagnosis.Responded || result.Record.ID == r.ID || !result.Record.Touches("Test") {
		t.Fatal(result, v, err)
	}
	if err := m.Select(ctx, v1, "Test", "REJECT"); err != nil {
		t.Fatal(err)
	}
	if m.State().Proxies["Test"].Now != "REJECT" {
		t.Fatal("core did not select")
	}
	if _, err := m.Undo(ctx, m.State().Change.Revision, nil); err != nil || m.State().Proxies["Test"].Now != "DIRECT" {
		t.Fatal(err)
	}
	v2 := apply([]byte(strings.Replace(string(raw), "  - MATCH,Test", "  - DOMAIN,changed.invalid,REJECT\n  - MATCH,Test", 1)))
	if v2 == v1 {
		t.Fatal("revision did not change")
	}
	fresh, r2 := newStream()
	defer fresh.Close()
	if prev, ok := m.State().Traffic.Find(r.ID); !ok || prev.Version != v1 || r2.Version != v2 {
		t.Fatalf("history rewritten: %+v %+v", prev, r2)
	}
	if err := m.Disconnect(ctx, r2); err != nil {
		t.Fatal(err)
	}
	rb, err := m.Rollback(v1)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Apply(ctx, rb); err != nil || !bytes.Equal(m.State().Document.Raw, raw) {
		t.Fatal(err)
	}
	if err := m.Close(ctx); err != nil || osProxy.address != "" {
		t.Fatal(err, osProxy.address)
	}
	m = open()
	if client.Version(m.State().Document) != v1 || !m.State().Running || m.State().Proxy {
		t.Fatal("restart did not honor last good version")
	}
	last, _ := newStream()
	_ = last.Close()
}
