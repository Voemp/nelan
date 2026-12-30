package client

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nelan/internal/access"
	"nelan/internal/app"
	"nelan/internal/network/routing"
	"nelan/internal/profile"
	"nelan/internal/store"
	"nelan/internal/vpn"
	"nelan/tests/testutil"
)

type managedSession struct{ closeErr error }

func (s managedSession) Close() error { return s.closeErr }
func (managedSession) DialContext(context.Context, string, string) (net.Conn, error) {
	return nil, net.ErrClosed
}
func (managedSession) Resources() []routing.Resource {
	return []routing.Resource{
		{AppID: "one", Domain: "one.test", Protocol: "tcp", FirstPort: 443, LastPort: 443},
		{AppID: "two", Domain: "two.test", Protocol: "tcp", FirstPort: 443, LastPort: 443},
	}
}

func managedClient(t *testing.T, closeErr error) (*Manager, *fakeCore, []byte) {
	t.Helper()
	svc, err := app.Open(filepath.Join(t.TempDir(), "config.json"), nil,
		func(context.Context, vpn.Settings, func(context.Context, vpn.Challenge) (vpn.Answer, error)) (app.Session, error) {
			return managedSession{closeErr}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	m, core, _, _, raw := setup(t)
	m.service, m.access = svc, access.New(svc)
	if err := m.access.Restore(nil); err != nil {
		t.Fatal(err)
	}
	if err := m.SetAccess(true); err != nil {
		t.Fatal(err)
	}
	if err := svc.SaveProfile(store.Profile{ID: "office", Name: "测试", Protocol: store.ProtocolATrust, Gateway: "office.test", Username: "mock"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetEnabled("office", "two", false); err != nil {
		t.Fatal(err)
	}
	ch, unsubscribe := svc.Subscribe()
	defer unsubscribe()
	if err := svc.Connect("office", ""); err != nil {
		t.Fatal(err)
	}
	timeout := time.After(3 * time.Second)
	for svc.State().Profiles[0].Status != app.Online {
		select {
		case <-ch:
		case <-timeout:
			t.Fatal("mock gateway did not go online")
		}
	}
	draft, err := m.access.Candidate(raw)
	if err != nil || draft.Forwarded != 1 || draft.Blocked != 1 {
		t.Fatal("wrong initial access scope", err)
	}
	if err := apply(t, m, draft.YAML); err != nil {
		t.Fatal(err)
	}
	return m, core, draft.YAML
}

func TestManagedAccessRollbackWithProxyAndDisk(t *testing.T) {
	for _, stage := range []string{"scope-revoked", "canceled-after-grant", "uninstall-conflict"} {
		t.Run(stage, func(t *testing.T) {
			m, core, raw := managedClient(t, nil)
			proxy := new(partialTerminalProxy)
			m.proxy = app.NewProxyMode(proxy, nil)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if _, err := m.Switch(ctx, System, true, m.doc.Version, nil); err != nil {
				t.Fatal(err)
			}
			before, bridge := m.State(), m.access.Status()
			if err := m.SetAccess(false); err == nil || !m.service.AccessEnabled() {
				t.Fatal("disabled despite a live managed reference")
			}
			if err := m.service.SetEnabled("office", "two", true); err != nil {
				t.Fatal(err)
			}
			var draft access.Draft
			var err error
			if stage == "uninstall-conflict" {
				draft, err = m.access.Uninstall(raw)
			} else {
				draft, err = m.access.Candidate(raw)
			}
			if err != nil || !draft.Changed {
				t.Fatal("no managed change to review", err)
			}
			port := testutil.MixedLoopback(t).Port
			if port == m.doc.MixedPort {
				port = testutil.MixedLoopback(t).Port
			}
			candidate, err := profile.SetMixedPort(draft.YAML, port)
			if err != nil {
				t.Fatal(err)
			}
			r, err := m.Preview(ctx, "安全接入", m.doc.Version, candidate)
			if err != nil || len(r.Blockers) != 0 || m.access.Status() != bridge {
				t.Fatal("preview changed live access", err)
			}
			if stage == "scope-revoked" {
				m.core = &lifecycleCore{fakeCore: core, afterApply: func() error {
					return m.service.SetEnabled("office", "two", false)
				}}
			}
			observed := false
			proxy.onEnable = func(address string) {
				proxy.fail = address != before.ProxyTarget && stage == "uninstall-conflict"
				if address != before.ProxyTarget {
					observed = true
					if m.access.Status().Forwarded != draft.Forwarded {
						t.Error("fault was injected before committing the candidate scope")
					}
					if stage == "canceled-after-grant" {
						cancel()
					}
				}
			}
			err = m.Apply(ctx, r)
			if !errors.Is(err, profile.ErrApply) || errors.Is(err, profile.ErrRestore) ||
				stage == "scope-revoked" && !errors.Is(err, access.ErrStale) ||
				stage == "canceled-after-grant" && !errors.Is(err, context.Canceled) ||
				observed != (stage != "scope-revoked") {
				t.Fatal("unexpected failure stage", err, *core.events)
			}
			assertApproved(t, m, raw)
			if !m.State().Running || !bytes.Equal(core.raw, raw) || proxy.address != before.ProxyTarget || m.State().Change != before.Change || m.access.Status() != bridge {
				t.Fatal("partial rollback", err, *core.events)
			}
			if !m.access.Guard("tcp", "one.test:443").Allowed {
				t.Fatal("lost an unrelated grant")
			}
			if d := m.access.Guard("tcp", "two.test:443"); !d.Protected || d.Allowed {
				t.Fatal("unapproved target escaped the guard", d)
			}
			if conn, err := m.DialContext(t.Context(), "tcp", "two.test:443"); conn != nil || !errors.Is(err, access.ErrDeviceDenied) {
				t.Fatal("ordinary exit accepted a protected target", err)
			}
		})
	}
}

func TestAccessDisableKeepsGuardAfterSessionCloseFailure(t *testing.T) {
	closeErr := errors.New("mock disconnect failed")
	m, core, raw := managedClient(t, closeErr)
	off, err := m.access.Uninstall(raw)
	if err != nil || off.Blocked != 2 || off.Forwarded != 0 {
		t.Fatal("missing uninstall guards", err)
	}
	if err := apply(t, m, off.YAML); err != nil {
		t.Fatal(err)
	}
	if err := m.SetAccess(false); !errors.Is(err, closeErr) {
		t.Fatal("disconnect failure hidden", err)
	}
	if st := m.access.Status(); st.Enabled || st.Address != "" || m.service.AccessEnabled() || !m.State().Running || !bytes.Equal(core.raw, off.YAML) {
		t.Fatal("failed disconnect left the plugin enabled or stopped ordinary routing", st)
	}
	if err := m.SetAccess(false); err != nil {
		t.Fatal("disable did not converge", err)
	}
	if d := m.access.Guard("tcp", "one.test:443"); !d.Protected || d.Allowed {
		t.Fatal("uninstall lost the protected target", d)
	}
	assertApproved(t, m, off.YAML)
}

func TestAccessPreferenceFailurePreservesExistingListener(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	svc, err := app.Open(path, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	m, _, _, _, _ := setup(t)
	m.service, m.access = svc, access.New(svc)
	if err := m.access.Restore(nil); err != nil {
		t.Fatal(err)
	}
	if err := m.SetAccess(true); err != nil {
		t.Fatal(err)
	}
	before := m.access.Status()
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	for _, enabled := range []bool{false, true} {
		if err := m.SetAccess(enabled); err == nil || !svc.AccessEnabled() || m.access.Status() != before {
			t.Fatal("preference failure changed an existing listener", err)
		}
	}
}
