//go:build linux && !android && linuxnetcheck

package integration_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"nelan/internal/client"
	"nelan/internal/mihomo"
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
	t.Log(namespaceIP(t, "-br", "addr"), rules())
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
