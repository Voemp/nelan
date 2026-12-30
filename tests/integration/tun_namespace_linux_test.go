//go:build linux && !android && linuxnetcheck

package integration_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"nelan/internal/client"
	"nelan/internal/mihomo"
	"nelan/internal/platform/ruleowner"
	"nelan/internal/platform/tunguard"
	"nelan/tests/testutil"
)

// This opt-in test re-execs itself as the same non-root user in NEW user
// and network namespaces. There is no host-facing adapter. Never run the
// actual fixture in the caller's namespace, even if given a root shell.
func TestMihomoIsolatedLinuxTUN(t *testing.T) {
	const child = "NELAN_NETNS_PARENT"
	bin := os.Getenv("NELAN_MIHOMO_TEST_BINARY")
	if bin == "" {
		t.Skip("set NELAN_MIHOMO_TEST_BINARY to a local Linux core")
	}
	if !filepath.IsAbs(bin) || os.Getuid() == 0 || os.Geteuid() != os.Getuid() {
		t.Fatal("run as an ordinary user with an absolute path to the test binary")
	}
	if os.Getenv(child) == "" {
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "unshare", "--user", "--map-current-user", "--net", "--keep-caps", "--",
			exe, "-test.v", "-test.run=^TestMihomoIsolatedLinuxTUN$", "-test.timeout=80s")
		cmd.Env = []string{
			"HOME=" + t.TempDir(), "TMPDIR=" + os.TempDir(), "PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C",
			"NELAN_MIHOMO_TEST_BINARY=" + bin, child + "=" + strconv.Itoa(os.Getpid()),
		}
		// The child is deliberately unable to inspect the outer user's
		// /proc entries. Pass the namespace identities before isolation.
		for _, ns := range []string{"net", "user"} {
			id, err := os.Readlink("/proc/self/ns/" + ns)
			if err != nil {
				t.Fatal(err)
			}
			cmd.Env = append(cmd.Env, child+"_"+ns+"="+id)
		}
		data, err := cmd.CombinedOutput()
		t.Logf("%s", data)
		if err != nil {
			t.Fatal("isolated run", err)
		}
		return
	}
	parent := strconv.Itoa(os.Getppid())
	if os.Getenv(child) != parent || parent == "1" {
		t.Fatal("unexpected launcher")
	}
	for _, ns := range []string{"net", "user"} {
		self, err := os.Readlink("/proc/self/ns/" + ns)
		outer := os.Getenv(child + "_" + ns)
		if err != nil || !strings.HasPrefix(outer, ns+":[") || self == outer {
			t.Fatalf("%s namespace was not isolated (%v)", ns, err)
		}
	}
	data, err := os.ReadFile("/proc/self/uid_map")
	if err != nil || strings.Join(strings.Fields(string(data)), " ") != fmt.Sprintf("%d %d 1", os.Getuid(), os.Getuid()) {
		t.Fatal("unexpected user mapping", err)
	}
	ifaces, err := net.Interfaces()
	if err != nil || len(ifaces) != 1 || ifaces[0].Name != "lo" || ifaces[0].Flags&net.FlagUp != 0 {
		t.Fatal("expected an empty namespace with only an inactive loopback interface", err)
	}
	tunFixture(t, bin)
	// Last: leave an intentionally ambiguous set in this disposable
	// namespace. The OS discards it when the isolated process exits.
	replacedPolicyFixture(t, bin)
}

func replacedPolicyFixture(t *testing.T, bin string) {
	t.Helper()
	ctx := t.Context()
	raw := []byte(strings.Replace(fmt.Sprintf(namespaceProfile, testutil.MixedLoopback(t).Port), "  enable: false", "  enable: true", 1))
	p, err := tunguard.ParsePlan(raw)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "replaced.json")
	g := tunguard.New(path, nil)
	if err := g.Prepare(ctx, p); err != nil {
		t.Fatal(err)
	}
	core := mihomo.New(t.TempDir(), bin)
	defer core.Stop(context.Background())
	if err := core.Apply(ctx, raw); err != nil {
		t.Fatal(err)
	}
	if err := (client.RouteGuard{Guard: g}).Verify(ctx); err != nil {
		t.Fatal(err)
	}
	interruptTunCore(t, bin, core, syscall.SIGKILL)
	rules := func() string { return namespaceIP(t, "-4", "-d", "rule") + "\n" + namespaceIP(t, "-6", "-d", "rule") }
	original := rules()
	protocol := strconv.Itoa(int(ruleowner.Protocol()))
	for _, verb := range []string{"del", "add"} {
		namespaceIP(t, "-4", "rule", verb, "priority", "9010", "protocol", protocol, "nop")
	}
	if now := rules(); now != original {
		t.Fatal("replacement must be indistinguishable in a static dump", original, now)
	}
	for range 2 {
		if err := g.Recover(ctx); !errors.Is(err, tunguard.ErrPending) || rules() != original {
			t.Fatal("a snapshot alone allowed deleting a recreated entry", err, rules())
		}
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("lost evidence for pending recovery", err)
	}
}

func namespaceIP(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "ip", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ip %q: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func tunFixture(t *testing.T, bin string) {
	ctx := t.Context()
	namespaceIP(t, "link", "set", "lo", "up")
	namespaceIP(t, "link", "add", "nl-dummy0", "type", "dummy")
	namespaceIP(t, "link", "set", "nl-dummy0", "up")
	namespaceIP(t, "addr", "add", "192.0.2.10/24", "dev", "nl-dummy0")
	namespaceIP(t, "route", "add", "default", "via", "192.0.2.1", "dev", "nl-dummy0")
	namespaceIP(t, "-6", "addr", "add", "2001:db8:1::10/64", "dev", "nl-dummy0", "nodad")
	namespaceIP(t, "-6", "route", "add", "default", "via", "2001:db8:1::1", "dev", "nl-dummy0")
	before := namespaceIP(t, "-4", "route", "show", "table", "main") + "\n" + namespaceIP(t, "-6", "route", "show", "table", "main")
	rules := func() string { return namespaceIP(t, "-4", "rule") + "\n" + namespaceIP(t, "-6", "rule") }
	baseline := rules()
	journal := filepath.Join(t.TempDir(), "mihomo-tun.json")
	g := tunguard.New(journal, nil)
	core := mihomo.New(t.TempDir(), bin)
	manager, err := client.Open(client.Options{Dir: t.TempDir(), Core: core, Guard: client.RouteGuard{Guard: g}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := manager.Close(cleanup); err != nil {
			t.Error("cleanup", err)
		}
	}()
	if err := manager.Start(ctx, true); err != nil {
		t.Fatal(err)
	}
	raw := []byte(fmt.Sprintf(namespaceProfile, testutil.MixedLoopback(t).Port))
	preview, err := manager.Preview(ctx, "isolated TUN", "", raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Blockers) != 0 {
		t.Fatal(preview.Blockers)
	}
	if err := manager.Apply(ctx, preview); err != nil {
		t.Fatal(err)
	}
	switchTun := func(enabled bool) error {
		_, err := manager.Switch(ctx, client.Tunnel, enabled, client.Version(manager.State().Document), nil)
		return err
	}
	// Refuse a pre-existing policy. Never ask the child to apply it.
	namespaceIP(t, "rule", "add", "priority", "9001", "to", "203.0.113.0/24", "lookup", "main")
	conflict := rules()
	if err := switchTun(true); !errors.Is(err, tunguard.ErrConflict) || manager.State().Tun || rules() != conflict || !bytes.Equal(raw, manager.State().Document.Raw) {
		t.Fatal("policy conflict not preserved", err)
	}
	namespaceIP(t, "rule", "del", "priority", "9001", "to", "203.0.113.0/24", "lookup", "main")
	if err := switchTun(true); err != nil {
		t.Fatal("TUN enable", err, manager.State().Problem)
	}
	e, ok := g.Evidence()
	if !ok || !manager.State().Tun || e.Device != "nl-tun0" || len(e.Routes) == 0 || len(e.Rules) == 0 {
		t.Fatal("missing observed TUN", e)
	}
	if _, err := os.Stat(journal); err != nil {
		t.Fatal(err)
	}
	t.Logf("TUN %s index %d, %d routes, %d policy rules", e.Device, e.Index, len(e.Routes), len(e.Rules))
	if i, err := net.InterfaceByName(e.Device); err != nil || i.MTU != 1400 {
		t.Fatal("TUN MTU", i, err)
	}
	for _, dest := range []string{"192.0.2.33", "2001:db8:1::33"} {
		if route := namespaceIP(t, "route", "get", dest); !strings.Contains(route, "dev nl-dummy0") {
			t.Fatal("local segment was captured", route)
		}
	}
	for _, family := range []string{"4", "6"} {
		t.Run("IPv"+family, func(t *testing.T) {
			tunRoundTrip(t, core, family)
		})
	}
	if err := switchTun(false); err != nil {
		t.Fatal("TUN disable", err)
	}
	if _, err := net.InterfaceByName("nl-tun0"); err == nil {
		t.Fatal("TUN survived release")
	}
	if _, err := os.Stat(journal); !os.IsNotExist(err) {
		t.Fatal("pending journal after verified recovery", err)
	}
	after := namespaceIP(t, "-4", "route", "show", "table", "main") + "\n" + namespaceIP(t, "-6", "route", "show", "table", "main")
	if after != before || rules() != baseline {
		t.Fatal("routes or rules not restored", before, after, baseline, rules())
	}
	// Also exercise the default routes and a full shutdown while TUN is
	// active, without a prior API request to disable it.
	full := strings.Replace(string(raw), "  route-address: [198.18.0.0/16, \"fd42:beef::/96\"]\n", "", 1)
	if len(full) == len(raw) {
		t.Fatal("full route test has no change")
	}
	v, err := manager.Preview(ctx, "dual stack default", client.Version(manager.State().Document), []byte(full))
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Apply(ctx, v); err != nil {
		t.Fatal(err)
	}
	if err := switchTun(true); err != nil {
		t.Fatal("default routes", err)
	}
	for _, test := range []struct{ target, device string }{
		{"192.0.2.33", "nl-dummy0"}, {"2001:db8:1::33", "nl-dummy0"},
		{"203.0.113.33", "nl-tun0"}, {"2001:db8:42::33", "nl-tun0"},
	} {
		if route := namespaceIP(t, "route", "get", test.target); !strings.Contains(route, "dev "+test.device) {
			t.Fatalf("expected %s for %s: %s", test.device, test.target, route)
		}
	}
	for _, family := range []string{"4", "6"} {
		t.Run("default-IPv"+family, func(t *testing.T) { tunRoundTrip(t, core, family) })
	}
	if err := manager.Stop(ctx); err != nil || manager.State().Running || rules() != baseline {
		t.Fatal("TUN shutdown", err, rules())
	}
	if err := manager.Start(ctx, false); err != nil || !manager.State().Tun {
		t.Fatal("approved TUN restart", err)
	}
	interruptTunCore(t, bin, core, syscall.SIGTERM)
	if err := manager.Poll(ctx); !errors.Is(err, mihomo.ErrExited) || manager.State().Running || manager.State().NetworkRecovery != 0 || rules() != baseline {
		t.Fatal("SIGTERM", err, rules())
	}
	if err := manager.Start(ctx, false); err != nil || !manager.State().Tun {
		t.Fatal("restart after termination", err)
	}
	// Late additions in the same priority band must survive a graceful
	// shutdown. The journal remains until that conflict is resolved.
	namespaceIP(t, "rule", "add", "priority", "9001", "to", "203.0.113.0/24", "lookup", "main")
	if err := manager.Stop(ctx); !errors.Is(err, tunguard.ErrPending) || rules() != conflict {
		t.Fatal("late third-party rule was not preserved", err, rules())
	}
	namespaceIP(t, "rule", "del", "priority", "9001", "to", "203.0.113.0/24", "lookup", "main")
	if err := manager.RetryNetworkRecovery(ctx, manager.State().NetworkRecovery); err != nil || rules() != baseline {
		t.Fatal("retry after third-party conflict", err, rules())
	}
	if err := manager.Start(ctx, false); err != nil || !manager.State().Tun {
		t.Fatal("restart after termination", err)
	}
	interruptTunCore(t, bin, core, syscall.SIGKILL)
	orphans := rules()
	if orphans == baseline {
		t.Fatal("unexpectedly no orphan policy entries")
	}
	if err := tunguard.New(journal, nil).Recover(ctx); !errors.Is(err, tunguard.ErrPending) || rules() != orphans {
		t.Fatal("a new controller must not adopt orphan entries from disk", err)
	}
	proof, err := os.ReadFile(journal)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(journal, append(bytes.Clone(proof), '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	if err := g.Recover(ctx); !errors.Is(err, tunguard.ErrPending) || rules() != orphans {
		t.Fatal("changed journal allowed recovery", err, rules())
	}
	if err := os.WriteFile(journal, proof, 0600); err != nil {
		t.Fatal(err)
	}
	if err := manager.Poll(ctx); !errors.Is(err, mihomo.ErrExited) || manager.State().Running || manager.State().NetworkRecovery != 0 || rules() != baseline {
		t.Fatal("SIGKILL", err, rules())
	}
	if err := manager.Start(ctx, false); err != nil || !manager.State().Tun {
		t.Fatal("restart after SIGKILL", err)
	}
	interruptTunCore(t, bin, core, syscall.SIGKILL)
	namespaceIP(t, "rule", "add", "priority", "9001", "to", "203.0.113.0/24", "lookup", "main")
	withConflict := rules()
	if err := manager.Poll(ctx); !errors.Is(err, tunguard.ErrPending) || !errors.Is(err, mihomo.ErrExited) || rules() != withConflict {
		t.Fatal("unexpected changes following a conflict", err, rules())
	}
	namespaceIP(t, "rule", "del", "priority", "9001", "to", "203.0.113.0/24", "lookup", "main")
	if err := manager.RetryNetworkRecovery(ctx, manager.State().NetworkRecovery); err != nil || rules() != baseline {
		t.Fatal("failed to finish scoped recovery", err, rules())
	}
	if _, err := os.Stat(journal); !os.IsNotExist(err) {
		t.Fatal("journal survived verified recovery", err)
	}
}

func interruptTunCore(t *testing.T, bin string, core *mihomo.Engine, sig syscall.Signal) {
	t.Helper()
	done := core.Done()
	st := core.Status()
	if !st.Running || st.PID <= 1 || done == nil {
		t.Fatal("no test child")
	}
	proc, err := os.FindProcess(st.PID)
	if err != nil {
		t.Fatal(err)
	}
	defer proc.Release()
	self, err := os.Stat("/proc/self/ns/net")
	exe, binErr := os.Stat(bin)
	child := fmt.Sprintf("/proc/%d/", st.PID)
	other, netErr := os.Stat(child + "ns/net")
	processExe, exeErr := os.Stat(child + "exe")
	if err != nil || binErr != nil || netErr != nil || exeErr != nil || !os.SameFile(self, other) || !os.SameFile(exe, processExe) {
		t.Fatal("test process identity changed")
	}
	if err := proc.Signal(sig); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(7 * time.Second):
		t.Fatal("test child did not exit")
	}
}

func tunDNS(t *testing.T, proto, resolver, name string, kind dnsmessage.Type) netip.Addr {
	t.Helper()
	c, err := net.DialTimeout(proto, resolver, 3*time.Second)
	if err != nil {
		t.Fatal(proto, resolver, err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(4 * time.Second))
	q := dnsmessage.Message{Header: dnsmessage.Header{ID: 934, RecursionDesired: true}, Questions: []dnsmessage.Question{{
		Name: dnsmessage.MustNewName(name + "."), Type: kind, Class: dnsmessage.ClassINET,
	}}}
	wire, err := q.Pack()
	if err != nil {
		t.Fatal(err)
	}
	stream := strings.HasPrefix(proto, "tcp")
	if stream {
		wire = append(binary.BigEndian.AppendUint16(nil, uint16(len(wire))), wire...)
	}
	if _, err := c.Write(wire); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4096)
	var n int
	if stream {
		if _, err := io.ReadFull(c, buf[:2]); err != nil {
			t.Fatal(err)
		}
		n = int(binary.BigEndian.Uint16(buf))
		if n > len(buf) {
			t.Fatal("unexpected DNS size", n)
		}
		_, err = io.ReadFull(c, buf[:n])
	} else {
		n, err = c.Read(buf)
	}
	if err != nil {
		t.Fatal(proto, resolver, err)
	}
	var msg dnsmessage.Message
	if err := msg.Unpack(buf[:n]); err != nil || msg.ID != q.ID || !msg.Response || msg.RCode != dnsmessage.RCodeSuccess || len(msg.Answers) != 1 || msg.Answers[0].Header.Type != kind {
		t.Fatalf("unexpected response %s %s %v %+v", proto, resolver, err, msg)
	}
	switch r := msg.Answers[0].Body.(type) {
	case *dnsmessage.AResource:
		return netip.AddrFrom4(r.A)
	case *dnsmessage.AAAAResource:
		return netip.AddrFrom16(r.AAAA)
	default:
		t.Fatal("unexpected answer type")
		return netip.Addr{}
	}
}

func tunRoundTrip(t *testing.T, core *mihomo.Engine, family string) {
	host := "echo" + family + ".test"
	resolver, loop, prefix, kind := "198.18.0.2:53", "127.0.0.1", "198.18.0.0/16", dnsmessage.TypeA
	if family == "6" {
		resolver, loop, prefix, kind = "[fdfe:dcba:9876::2]:53", "::1", "fd42:beef::/96", dnsmessage.TypeAAAA
	}
	ip := tunDNS(t, "udp"+family, resolver, host, kind)
	if !netip.MustParsePrefix(prefix).Contains(ip) || tunDNS(t, "tcp"+family, resolver, host, kind) != ip {
		t.Fatal("DNS transports returned inconsistent fake IP", ip)
	}
	if route := namespaceIP(t, "route", "get", ip.String()); !strings.Contains(route, "dev nl-tun0") {
		t.Fatal("virtual destination not routed to the TUN", route)
	}
	// Direct outbounds terminate only at the loopback servers below.
	// The applications address the virtual IP, never the echo listeners.
	deadline := time.Now().Add(6 * time.Second)
	tcp, err := net.ListenTCP("tcp"+family, &net.TCPAddr{IP: net.ParseIP(loop)})
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	_ = tcp.SetDeadline(deadline)
	udp, err := net.ListenUDP("udp"+family, &net.UDPAddr{IP: net.ParseIP(loop)})
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	_ = udp.SetDeadline(deadline)
	for _, proto := range []string{"tcp", "udp"} {
		port := tcp.Addr().(*net.TCPAddr).Port
		if proto == "udp" {
			port = udp.LocalAddr().(*net.UDPAddr).Port
		}
		addr := net.JoinHostPort(ip.String(), strconv.Itoa(port))
		c, err := net.DialTimeout(proto+family, addr, 3*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_ = c.SetDeadline(deadline)
		payload := bytes.Repeat([]byte("nelan"+proto), 100)
		if _, err := c.Write(payload); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len(payload))
		if proto == "tcp" {
			peer, acceptErr := tcp.AcceptTCP()
			if acceptErr != nil {
				t.Fatal("loopback accept", acceptErr)
			}
			defer peer.Close()
			_ = peer.SetDeadline(deadline)
			if _, err = io.ReadFull(peer, got); err == nil {
				_, err = peer.Write(got)
			}
		} else {
			var src *net.UDPAddr
			var n int
			if n, src, err = udp.ReadFromUDP(got); err == nil {
				_, err = udp.WriteToUDP(got[:n], src)
			}
		}
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatal(proto, "outbound", err)
		}
		clear(got)
		if _, err := io.ReadFull(c, got); err != nil || !bytes.Equal(got, payload) {
			t.Fatal(proto, "return", err)
		}
		snap, err := core.Snapshot(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, row := range snap.Connections {
			md := row.Metadata
			if md.Host == host && md.Network == proto && md.DestinationPort == strconv.Itoa(port) &&
				strings.EqualFold(md.Type, "tun") && row.Rule == "Domain" && row.RulePayload == host &&
				len(row.Chains) == 1 && row.Chains[0] == "DIRECT" {
				found = true
			}
		}
		if !found {
			t.Fatal("missing exact rule or ingress", proto, host, snap.Connections)
		}
		t.Logf("%s%s %s via %s, %d bytes returned, TUN -> Domain -> DIRECT", proto, family, host, ip, len(got))
	}
}

// The only default gateway is on a dummy interface. No external resolvers,
// automatic resource loads or changes to the system DNS manager are used.
const namespaceProfile = `mixed-port: %d
mode: rule
log-level: warning
ipv6: true
allow-lan: false
find-process-mode: off
geo-auto-update: false
dns:
  enable: true
  ipv6: true
  use-hosts: false
  use-system-hosts: false
  nameserver: [rcode://refused]
  enhanced-mode: fake-ip
  fake-ip-range: 198.18.0.1/16
  fake-ip-range6: fd42:beef::1/96
hosts:
  echo4.test: 127.0.0.1
  echo6.test: "::1"
tun:
  enable: false
  device: nl-tun0
  mtu: 1400
  stack: gvisor
  auto-route: true
  auto-detect-interface: false
  dns-mode: disabled
  dns-hijack: ["any:53"]
  route-address: [198.18.0.0/16, "fd42:beef::/96"]
rules:
  - DOMAIN,echo4.test,DIRECT
  - DOMAIN,echo6.test,DIRECT
  - MATCH,REJECT
`
