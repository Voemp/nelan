//go:build linux && !android && linuxnetcheck

package testutil

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// IsolatedNetwork re-execs a top-level test as the original non-root user in new user
// and network namespaces. There is no host-facing adapter. Never run the
// actual fixture in the caller's namespace, even if given a root shell.
func IsolatedNetwork(t *testing.T, run func(*testing.T, string)) {
	t.Helper()
	if strings.Contains(t.Name(), "/") {
		t.Fatal("call from a top-level test")
	}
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
			exe, "-test.v", "-test.run=^"+regexp.QuoteMeta(t.Name())+"$", "-test.timeout=80s")
		cmd.Env = []string{
			"HOME=" + t.TempDir(), "TMPDIR=" + os.TempDir(), "PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C", "TS_NO_LOGS_NO_SUPPORT=1",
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
	if out, err := exec.CommandContext(t.Context(), "ip", "link", "set", "lo", "up").CombinedOutput(); err != nil {
		t.Fatalf("enable isolated loopback: %v %s", err, bytes.TrimSpace(out))
	}
	run(t, bin)
}
