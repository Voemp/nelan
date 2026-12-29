package client

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nelan/internal/access"
	"nelan/internal/app"
	"nelan/internal/profile"
)

func TestTerminalBlockedWithoutLocalYAML(t *testing.T) {
	m, _, system, _, raw := setup(t)
	ctx := t.Context()
	targets := make(chan string, 2)
	blocked := func(_ context.Context, network, addr string) (net.Conn, error) {
		targets <- network + " " + addr
		return nil, errors.New("offline")
	}
	if err := m.Takeover(ctx, true, blocked); err != nil {
		t.Fatal(err)
	}
	if !m.State().Terminal || !m.State().Proxy || m.State().Document != nil {
		t.Fatal("needed a local profile")
	}
	installed := system.address
	probe := func() {
		t.Helper()
		c, err := net.DialTimeout("tcp", installed, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(2 * time.Second))
		fmt.Fprint(c, "CONNECT original.invalid:443 HTTP/1.1\r\nHost: original.invalid:443\r\n\r\n")
		status, err := bufio.NewReader(c).ReadString('\n')
		if err != nil || !strings.Contains(status, " 502 ") {
			t.Fatal(status, err)
		}
		select {
		case got := <-targets:
			if got != "tcp original.invalid:443" {
				t.Fatal(got)
			}
		default:
			t.Fatal("did not use the authenticated exit")
		}
	}
	probe()
	if err := apply(t, m, []byte("tun: {enable: true}\n")); err == nil || !m.State().Terminal || m.State().Running {
		t.Fatal("left remote mode")
	}
	if err := apply(t, m, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Switch(ctx, System, false, m.State().Document.Version, nil); !errors.Is(err, ErrTerminal) {
		t.Fatal(err)
	}
	if err := m.Stop(ctx); err != nil || system.address != installed {
		t.Fatal(err)
	}
	system.hold = true
	if err := m.Takeover(ctx, false, nil); err == nil || system.address != installed {
		t.Fatal("dropped capture after restore failure")
	}
	probe()
	system.hold = false
	if err := m.Takeover(ctx, false, nil); err != nil || system.address != "" || m.State().Terminal {
		t.Fatal(err)
	}
	if c, err := net.DialTimeout("tcp", installed, time.Second); err == nil {
		c.Close()
		t.Fatal("listener survived release")
	}
}

func TestPartialApprovalKeepsFileIdentity(t *testing.T) {
	m, _, _, _, raw := setup(t)
	if err := apply(t, m, raw); err != nil {
		t.Fatal(err)
	}
	r, err := m.Preview(t.Context(), "编辑器", m.State().Document.Version, append(raw, []byte("# edit\n")...))
	if err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(m.Dir(), "other.yaml")
	if err = os.WriteFile(tmp, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(tmp, m.files.Path()); err != nil {
		t.Fatal(err)
	}
	part, err := m.Partial(r, 1)
	if err == nil {
		err = m.Apply(t.Context(), part)
	}
	if !errors.Is(err, profile.ErrStale) {
		t.Fatalf("replacement silently approved: %v", err)
	}
}

func TestRemoveControllerTiedToReview(t *testing.T) {
	m, _, _, _, raw := setup(t)
	if err := apply(t, m, raw); err != nil {
		t.Fatal(err)
	}
	candidate := append(raw, "external-controller: 127.0.0.1:9200\n"...)
	r, err := m.Preview(t.Context(), "导入", m.State().Document.Version, candidate)
	if err != nil || len(r.Blockers) == 0 {
		t.Fatal(err)
	}
	after, err := m.WithoutControllers(r)
	if err != nil || len(after.Blockers) != 0 || len(after.Warnings) == 0 || string(after.Next.Raw) != string(raw) {
		t.Fatal(err)
	}
	tmp := filepath.Join(m.Dir(), "another.yaml")
	if err = os.WriteFile(tmp, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(tmp, m.files.Path()); err != nil {
		t.Fatal(err)
	}
	if _, err = m.WithoutControllers(r); !errors.Is(err, profile.ErrStale) {
		t.Fatal("changed file re-approved", err)
	}
}

func TestPluginIndependentAndRememberedProxy(t *testing.T) {
	m, _, settings, _, raw := setup(t)
	svc, err := app.Open(filepath.Join(t.TempDir(), "config.json"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	m.service = svc
	m.access = access.New(svc)
	if err = m.access.Restore(nil); err != nil {
		t.Fatal(err)
	}
	if err = m.SetAccess(true); err != nil || !svc.AccessEnabled() || m.access.Status().Address == "" {
		t.Fatal("enable standalone", err)
	}
	if err = m.SetAccess(false); err != nil || svc.AccessEnabled() || m.access.Status().Enabled {
		t.Fatal("disable standalone", err)
	}
	if err = apply(t, m, raw); err != nil {
		t.Fatal(err)
	}
	if err = svc.RememberNetworkMode(true, m.proxy, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = m.Switch(t.Context(), System, true, m.doc.Version, nil); err != nil {
		t.Fatal(err)
	}
	if err = m.Close(t.Context()); err != nil || settings.address != "" {
		t.Fatal(err)
	}
	next, err := Open(Options{Dir: m.Dir(), Core: m.core, Service: svc, Proxy: m.proxy, Access: access.New(svc)})
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close(t.Context())
	if err = next.Start(t.Context(), true); err != nil || !next.State().Proxy || settings.address != Loopback(m.doc.MixedPort) {
		t.Fatal("remember", err)
	}
}
