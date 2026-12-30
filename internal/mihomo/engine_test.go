package mihomo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nelan/tests/testutil"
)

func TestInspectRejectsIncompatibleDocuments(t *testing.T) {
	for _, raw := range []string{"", "# just comments", "---", "null", "[]", "a: [", "a: 1\na: 2", "a: 1\n---\nb: 2", "mixed-port: \xff"} {
		if _, err := inspect([]byte(raw)); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("%q: %v", raw, err)
		}
	}
	for _, raw := range []string{
		"external-controller: '127.0.0.1:1234'",
		"external-controller-tls: '0.0.0.0:443'",
		"external-controller-pipe: private",
		"external-controller-unix: /tmp/another",
		"defaults: &ctrl {external-controller: ':9999'}\n<<: *ctrl",
	} {
		if _, err := inspect([]byte(raw)); !errors.Is(err, ErrControllerConflict) {
			t.Errorf("%q: %v", raw, err)
		}
	}
	if got, err := inspect([]byte("p: &port 7680\nmixed-port: *port\nexternal-controller: ''\ntun: {enable: true}")); err != nil || got.Mixed != 7680 || !got.Tun.Enable {
		t.Fatal(got, err)
	}
}

func TestCommandIsolated(t *testing.T) {
	t.Setenv("CLASH_POST_UP", "do-not-execute")
	t.Setenv("CLASH_CONFIG_STRING", "do-not-inherit")
	t.Setenv("SKIP_SAFE_PATH_CHECK", "true")
	t.Setenv("HTTP_PROXY", "http://do-not-inherit")
	e := New(t.TempDir(), "does-not-exist")
	cmd, err := e.command(t.Context(), "-t", "-f", "-")
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(cmd.Path) || !filepath.IsAbs(cmd.Dir) {
		t.Fatal("relative command path")
	}
	for _, v := range cmd.Env {
		if strings.Contains(v, "do-not-") || strings.HasPrefix(v, "SKIP_SAFE_PATH_CHECK=") {
			t.Fatal("unexpected ambient environment")
		}
	}
	if err := e.Apply(t.Context(), []byte("mode: rule")); !errors.Is(err, ErrExecutable) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := e.Check(ctx, []byte("mode: rule")); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := e.Stop(ctx); err != nil {
		t.Fatal(err)
	}
}

func realEngine(t *testing.T) *Engine {
	t.Helper()
	bin := os.Getenv("NELAN_MIHOMO_TEST_BINARY")
	if bin == "" {
		t.Skip("set NELAN_MIHOMO_TEST_BINARY to a verified local sidecar")
	}
	if !filepath.IsAbs(bin) {
		t.Fatal("NELAN_MIHOMO_TEST_BINARY must be an absolute path")
	}
	e := New(t.TempDir(), bin)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		if err := e.Stop(ctx); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})
	return e
}

func listenLocal(t *testing.T) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l
}

func localPort(t *testing.T) int {
	t.Helper()
	return testutil.MixedLoopback(t).Port
}

func localConfig(port int) []byte {
	return []byte(fmt.Sprintf(`# 测试配置仅使用回环地址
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
  - name: "本地 / Test"
    type: select
    proxies: [DIRECT, REJECT]
rules:
  - MATCH,本地 / Test
`, port))
}

func TestRealLifecycle(t *testing.T) {
	e := realEngine(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	v, err := e.Version(ctx)
	if err != nil || v == "" {
		t.Fatal(v, err)
	}
	raw := localConfig(localPort(t))
	original := bytes.Clone(raw)
	if err := e.Check(ctx, raw); err != nil {
		t.Fatal(err)
	}
	if e.Status().Running {
		t.Fatal("-t started a persistent process")
	}
	if err := e.Apply(ctx, raw); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, original) {
		t.Fatal("input mutated")
	}
	started := e.Status()
	if !started.Running || started.PID == 0 || started.Version != v || started.StartedAt.IsZero() {
		t.Fatalf("status %+v", started)
	}
	t.Logf("started Mihomo %s with private controller", v)
	e.mu.Lock()
	socket := e.current.socket
	e.mu.Unlock()
	if _, err := os.Stat(socket); err != nil {
		t.Fatal(err)
	}

	bad := []byte("rules: [\"MATCH,DO-NOT-LEAK\"]\n")
	if err := e.Apply(ctx, bad); !errors.Is(err, ErrInvalidConfig) || strings.Contains(err.Error(), "DO-NOT-LEAK") {
		t.Fatal(err)
	}
	if e.Status() != started {
		t.Fatal("invalid config displaced working sidecar")
	}
	next := localConfig(localPort(t))
	if err := e.Reload(ctx, next); err != nil {
		t.Fatal(err)
	}
	if e.Status() != started {
		t.Fatal("hot reload restarted the sidecar")
	}

	occupied := listenLocal(t)
	if err := e.Apply(ctx, localConfig(occupied.Addr().(*net.TCPAddr).Port)); !errors.Is(err, ErrListener) {
		t.Fatalf("port conflict: %v", err)
	}
	want, _ := inspect(next)
	e.mu.Lock()
	current := e.current
	e.mu.Unlock()
	if current == nil || current.verify(ctx, want) != nil || e.Status() != started {
		t.Fatal("failed reload did not roll back")
	}
	if err := e.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if err := e.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if s := e.Status(); s.Running || s.LastError != "" {
		t.Fatalf("after Stop: %+v", s)
	}
	if _, err := os.Stat(filepath.Dir(socket)); !os.IsNotExist(err) {
		t.Fatal("control directory still present")
	}
	entries, err := os.ReadDir(e.dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".yaml") || strings.HasSuffix(entry.Name(), ".yml") {
			t.Fatal("second configuration written")
		}
	}
}

func TestRealUnexpectedExitAndRestart(t *testing.T) {
	e := realEngine(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	raw := localConfig(localPort(t))
	if err := e.Apply(ctx, raw); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	s := e.current
	e.mu.Unlock()
	done := e.Done()
	if err := s.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("sidecar was not reaped")
	}
	if got := e.Status(); got.Running || got.LastError != ErrExited.Error() || e.Done() != nil {
		t.Fatalf("exit status %+v", got)
	}
	if err := e.Reload(ctx, raw); !errors.Is(err, ErrNotRunning) || e.Status().Running || e.Done() != nil {
		t.Fatal("reload attempted to revive a stopped sidecar", err)
	}
	if err := e.Apply(ctx, raw); err != nil {
		t.Fatal(err)
	}
	if got := e.Status(); !got.Running || got.LastError != "" {
		t.Fatalf("restart status %+v", got)
	}
}

func TestReloadNeverRunsPreflightWhenStopped(t *testing.T) {
	e := New(t.TempDir(), "")
	if err := e.Reload(t.Context(), nil); !errors.Is(err, ErrNotRunning) || e.pending != nil {
		t.Fatal("reload attempted validation or left an operation pending", err)
	}
}
