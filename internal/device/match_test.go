package device

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"golang.org/x/net/proxy"

	"nelan/internal/mihomo"
	"nelan/internal/network"
	"nelan/tests/testutil"
)

func socksDialer(t *testing.T, inbound string) network.Dial {
	t.Helper()
	d, err := proxy.SOCKS5("tcp", inbound, nil, proxy.Direct)
	must(t, err)
	return d.(proxy.ContextDialer).DialContext
}

func loopbackPolicy(t *testing.T, dial network.Dial) network.Dial {
	t.Helper()
	inbound, err := network.ListenSOCKS("127.0.0.1:0", dial)
	must(t, err)
	t.Cleanup(func() { _ = inbound.Close() })
	return socksDialer(t, inbound.Addr().String())
}

func tracker(c net.Conn, target, id string) mihomo.Connection {
	host, port, _ := net.SplitHostPort(target)
	src, in := c.LocalAddr().(*net.TCPAddr), c.RemoteAddr().(*net.TCPAddr)
	m := mihomo.Metadata{
		Network: "tcp", Type: "Socks5", Host: host, DestinationPort: port,
		SourceIP: src.IP.String(), SourcePort: strconv.Itoa(src.Port),
		InboundIP: in.IP.String(), InboundPort: strconv.Itoa(in.Port),
	}
	if net.ParseIP(host) != nil {
		m.Host, m.DestinationIP = "", host
	}
	return mihomo.Connection{ID: id, Metadata: m, Chains: []string{"DIRECT", "group"}, Rule: "Match"}
}

func TestMatchSOCKSRequiresUniqueSocketAndOriginalTarget(t *testing.T) {
	const addr = "shared.test:443"
	dial := loopbackPolicy(t, newEcho(t).DialContext)
	c, err := dial(t.Context(), "tcp", addr)
	must(t, err)
	defer c.Close()
	other, err := dial(t.Context(), "tcp", addr)
	must(t, err)
	defer other.Close()
	exact, unrelated := tracker(c, addr, "A"), tracker(other, addr, "B")
	snap := mihomo.Snapshot{Connections: []mihomo.Connection{unrelated, exact}}
	if got, ok := matchSOCKS(snap, c, "Shared.test.:443"); !ok || got.ID != exact.ID {
		t.Fatal("did not bind the right loopback connection")
	}
	for name, change := range map[string]func(*mihomo.Connection){
		"missing ID":        func(c *mihomo.Connection) { c.ID = "" },
		"same ID elsewhere": func(c *mihomo.Connection) { c.ID = unrelated.ID },
		"source IP":         func(c *mihomo.Connection) { c.Metadata.SourceIP = "127.0.0.2" },
		"source port":       func(c *mihomo.Connection) { c.Metadata.SourcePort = unrelated.Metadata.SourcePort },
		"inbound IP":        func(c *mihomo.Connection) { c.Metadata.InboundIP = "127.0.0.2" },
		"inbound port":      func(c *mihomo.Connection) { c.Metadata.InboundPort = "" },
		"protocol":          func(c *mihomo.Connection) { c.Metadata.Network = "udp" },
		"inbound type":      func(c *mihomo.Connection) { c.Metadata.Type = "HTTP" },
		"host":              func(c *mihomo.Connection) { c.Metadata.Host = "other.test" },
		"port":              func(c *mihomo.Connection) { c.Metadata.DestinationPort = "8443" },
	} {
		t.Run(name, func(t *testing.T) {
			bad := exact
			change(&bad)
			snap := mihomo.Snapshot{Connections: []mihomo.Connection{unrelated, bad}}
			if _, ok := matchSOCKS(snap, c, addr); ok {
				t.Fatal("accepted unbound tracker")
			}
		})
	}
	duplicate := exact
	duplicate.ID = "another"
	snap.Connections = append(snap.Connections, duplicate)
	if _, ok := matchSOCKS(snap, c, addr); ok {
		t.Fatal("accepted ambiguous trackers for one socket")
	}
	for _, ip := range []string{"192.0.2.2:443", "[2001:db8::2]:443"} {
		c, err := dial(t.Context(), "tcp", ip)
		must(t, err)
		snap.Connections = []mihomo.Connection{tracker(c, ip, "ip")}
		if _, ok := matchSOCKS(snap, c, ip); !ok {
			t.Fatalf("missed literal %s", ip)
		}
		snap.Connections[0].Metadata.DestinationIP = "192.0.2.3"
		if _, ok := matchSOCKS(snap, c, ip); ok {
			t.Fatalf("accepted rewritten IP for %s", ip)
		}
		_ = c.Close()
	}
}

// localCore runs the pinned sidecar against one static loopback target.
// All other destinations are rejected. No DNS, TUN or system proxy is used.
func localCore(t *testing.T) (Options, string) {
	t.Helper()
	return coreWithExit(t, false)
}

func coreWithExit(t *testing.T, useProxy bool) (Options, string) {
	t.Helper()
	bin := os.Getenv("NELAN_MIHOMO_TEST_BINARY")
	if bin == "" {
		t.Skip("set NELAN_MIHOMO_TEST_BINARY to the verified local sidecar")
	}
	if !filepath.IsAbs(bin) {
		t.Fatal("an absolute sidecar path is required")
	}
	echo, err := net.Listen("tcp4", "127.0.0.1:0")
	must(t, err)
	t.Cleanup(func() { _ = echo.Close() })
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}()
		}
	}()
	in := testutil.MixedLoopback(t)
	exit, outbound := "DIRECT", ""
	if useProxy {
		// A second SOCKS server simulates a proxy node. Its dialer is fixed
		// to the same temporary echo, regardless of the requested address.
		node, err := network.ListenSOCKS("127.0.0.1:0", func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "tcp4", echo.Addr().String())
		})
		must(t, err)
		t.Cleanup(func() { _ = node.Close() })
		exit = "private-group"
		outbound = fmt.Sprintf(`proxies:
  - {name: private-node, type: socks5, server: 127.0.0.1, port: %d}
proxy-groups:
  - {name: private-group, type: select, proxies: [private-node, DIRECT]}
`, node.Addr().(*net.TCPAddr).Port)
	}
	engine := mihomo.New(t.TempDir(), bin)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		must(t, engine.Stop(ctx))
	})
	must(t, engine.Apply(t.Context(), fmt.Appendf(nil, `mixed-port: %d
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
%srules:
  - DOMAIN,device-flow.test,%s
  - MATCH,REJECT
`, in.Port, outbound, exit)))
	return Options{
		DialContext: socksDialer(t, in.String()), MihomoSnapshot: engine.Snapshot,
		Ready:       func(context.Context) bool { return engine.Status().Running },
		IsProtected: func(string) bool { return false },
	}, net.JoinHostPort("device-flow.test", strconv.Itoa(echo.Addr().(*net.TCPAddr).Port))
}

func TestRealMihomoIdentifiesSOCKSByBothEndpoints(t *testing.T) {
	opts, target := localCore(t)
	a, err := opts.DialContext(t.Context(), "tcp", target)
	must(t, err)
	defer a.Close()
	b, err := opts.DialContext(t.Context(), "tcp", target)
	must(t, err)
	defer b.Close()
	transferred(t, a)
	transferred(t, b)
	snapshot, err := opts.MihomoSnapshot(t.Context())
	must(t, err)
	first, ok := matchSOCKS(snapshot, a, target)
	second, other := matchSOCKS(snapshot, b, target)
	if !ok || !other || first.ID == second.ID || first.Rule != "Domain" || second.Rule != "Domain" ||
		len(first.Chains) == 0 || first.Chains[0] != "DIRECT" || first.Download == 0 {
		t.Fatalf("missed actual SOCKS5 trackers: %+v", snapshot.Connections)
	}
}
