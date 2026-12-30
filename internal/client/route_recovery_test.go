package client

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"nelan/internal/app"
	"nelan/internal/platform/tunguard"
	"nelan/internal/profile"
	"nelan/internal/store"
)

// Like the platform guard, refuse a fresh plan until the previous journal
// has been recovered. Cancellation can arrive just after the durable write.
type journalGuard struct {
	*guardTest
	pending     bool
	afterWrite  context.CancelFunc
	recoverFail int
}

func TestApplyTunUsesJournalAndForgetsDisplacedProxy(t *testing.T) {
	m, core, settings, _, raw := setup(t)
	ctx := t.Context()
	svc, err := app.Open(filepath.Join(t.TempDir(), "config.json"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	m.service = svc
	// Only this injected host snapshot changes. The actual guard writes a
	// journal under the temporary workspace and never reads host routes.
	path := filepath.Join(m.Dir(), "test-tun.json")
	conflict := true
	g := tunguard.New(path, func(context.Context) (tunguard.Snapshot, error) {
		s := tunguard.Snapshot{Platform: "windows", CanConfigure: true,
			Interfaces: []tunguard.Interface{{Name: "Ethernet", Index: 1, Up: true}}}
		if conflict {
			s.Interfaces = append(s.Interfaces, tunguard.Interface{Name: "Meta", Index: 2, Up: true})
		} else if core.status.Running && parse(t, string(core.raw)).Tun {
			s.Interfaces = append(s.Interfaces, tunguard.Interface{Name: "Meta", Index: 3, Identity: 99, Up: true, Tunnel: true,
				Addresses: []netip.Prefix{netip.MustParsePrefix("198.18.0.1/30")}})
			s.Routes = []tunguard.Route{{Index: 3, Identity: 99, Prefix: netip.MustParsePrefix("0.0.0.0/0"), Gateway: netip.MustParseAddr("198.18.0.2")}}
		}
		return s, nil
	})
	m.guard = RouteGuard{Guard: g}
	if err := apply(t, m, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Switch(ctx, System, true, m.doc.Version, nil); err != nil {
		t.Fatal(err)
	}
	if err := svc.RememberNetworkMode(true, m.proxy, nil); err != nil {
		t.Fatal(err)
	}
	tun, err := profile.SetTun(raw, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := apply(t, m, tun); !errors.Is(err, tunguard.ErrConflict) || !m.State().Proxy || svc.LastNetworkMode() != store.ModeProxy {
		t.Fatal("conflict displaced the existing proxy", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("journal written for another owner's interface", err)
	}
	conflict = false
	m.core = &lifecycleCore{fakeCore: core, afterApply: func() error {
		if _, err := os.Stat(path); err != nil {
			t.Fatal("missing write-ahead journal during takeover", err)
		}
		return nil
	}}
	if err := apply(t, m, tun); err != nil || !m.State().Tun || settings.address != "" {
		t.Fatal("TUN activation", err)
	}
	if e, ok := g.Evidence(); !ok || e.Index != 3 || len(e.Routes) != 1 {
		t.Fatal("missing TUN evidence", e)
	}
	*core.events = nil
	changed := bytes.Replace(tun, []byte("enable: true"), []byte("enable: true\n  device: other"), 1)
	if err := apply(t, m, changed); err == nil || len(*core.events) != 0 || !m.State().Tun {
		t.Fatal("replaced a live plan", err, *core.events)
	}
	if err := apply(t, m, raw); err != nil || m.State().Proxy || m.State().Tun || svc.LastNetworkMode() != store.ModeOff {
		t.Fatal("disabled TUN retained a stale automatic proxy", err, svc.LastNetworkMode())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("completed TUN recovery retained the journal", err)
	}
	assertApproved(t, m, raw)
	if err := m.Close(ctx); err != nil {
		t.Fatal(err)
	}
	next, err := Open(Options{Dir: m.Dir(), Core: core, Guard: m.guard, Proxy: m.proxy, Service: svc})
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close(ctx)
	if err := next.Start(ctx, true); err != nil || !next.State().Running || next.State().Proxy || next.State().Tun {
		t.Fatal("automatic restart did not preserve both modes off", err)
	}
}

func TestAutomaticRecoveryWithoutProfileClearsPendingWarning(t *testing.T) {
	m, core, _, guard, _ := setup(t)
	m.guard = &journalGuard{guardTest: guard, pending: true, recoverFail: 1}
	if err := m.Start(t.Context(), true); !errors.Is(err, tunguard.ErrPending) || m.State().Problem == "" {
		t.Fatal("missing recovery warning", err)
	}
	if err := m.Start(t.Context(), true); err != nil || m.State().Problem != "" || m.journal || core.status.Running {
		t.Fatal("successful recovery left a stale warning or started a core", err, m.State().Problem)
	}
}

func (g *journalGuard) Prepare(ctx context.Context, d, prev *profile.Document) error {
	if err := g.guardTest.Prepare(ctx, d, prev); err != nil {
		return err
	}
	if g.pending && (prev == nil || !prev.Tun) {
		return tunguard.ErrPending
	}
	g.pending = true
	if g.afterWrite != nil {
		g.afterWrite()
	}
	return ctx.Err()
}

func (g *journalGuard) Recover(ctx context.Context) error {
	if err := g.guardTest.Recover(ctx); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if g.recoverFail > 0 {
		g.recoverFail--
		return tunguard.ErrPending
	}
	g.pending = false
	return nil
}

func TestRoutePreparationOnlyCompensatesChangedResources(t *testing.T) {
	for _, stage := range []string{"conflict", "canceled-after-journal", "proxy-replaced"} {
		t.Run(stage, func(t *testing.T) {
			m, core, settings, guard, raw := setup(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if err := apply(t, m, raw); err != nil {
				t.Fatal(err)
			}
			if _, err := m.Switch(ctx, System, true, m.doc.Version, nil); err != nil {
				t.Fatal(err)
			}
			previous := m.State()
			g := &journalGuard{guardTest: guard}
			m.guard = g
			want := []string{"proxy-off", "journal", "proxy-on"}
			target := previous.ProxyTarget
			switch stage {
			case "conflict":
				g.refuse = true
			case "canceled-after-journal":
				g.afterWrite = cancel
				want = []string{"proxy-off", "journal", "recover", "proxy-on"}
			case "proxy-replaced":
				target = "127.0.0.1:1"
				m.core = &lifecycleCore{fakeCore: core, afterCheck: func() {
					if err := m.proxy.Set(ctx, false); err != nil {
						t.Fatal(err)
					}
					if err := m.proxy.PointAt(ctx, target); err != nil {
						t.Fatal(err)
					}
				}}
				want = []string{"proxy-off", "proxy-on"}
			}
			*core.events = nil
			got, err := m.Switch(ctx, Tunnel, true, m.doc.Version, raw)
			if err == nil || stage == "canceled-after-journal" && !errors.Is(err, context.Canceled) || !bytes.Equal(got, raw) {
				t.Fatal("unexpected switch result", err)
			}
			if !slices.Equal(*core.events, want) || settings.address != target || g.pending || m.journal || !m.State().Running || m.State().Tun {
				t.Fatal("preparation changed a resource it did not own", err, *core.events)
			}
			if stage != "proxy-replaced" && m.State().Change != previous.Change {
				t.Fatal("lost the previous undo after a compensated failure")
			}
			assertApproved(t, m, raw)
		})
	}
}

func TestTunRecoveryBeforeRestoringPlan(t *testing.T) {
	for _, stage := range []string{"transient", "persistent"} {
		t.Run(stage, func(t *testing.T) {
			m, core, settings, guard, raw := setup(t)
			g := &journalGuard{guardTest: guard}
			m.guard = g
			ctx := t.Context()
			tun, err := profile.SetTun(raw, true)
			if err != nil {
				t.Fatal(err)
			}
			if err := apply(t, m, tun); err != nil {
				t.Fatal(err)
			}
			g.recoverFail = 1
			if stage == "persistent" {
				g.recoverFail = 10
			}
			*core.events = nil
			_, err = m.Switch(ctx, System, true, m.doc.Version, nil)
			if !errors.Is(err, tunguard.ErrPending) || m.State().Proxy || settings.address != "" || !m.journal || !g.pending {
				t.Fatal("unverified release enabled the proxy or lost the journal", err, *core.events)
			}
			assertApproved(t, m, tun)
			if stage == "transient" {
				if errors.Is(err, profile.ErrRestore) || !m.State().Tun || !bytes.Equal(core.raw, tun) {
					t.Fatal("did not recover before preparing the previous plan", err, *core.events)
				}
			} else {
				if !errors.Is(err, profile.ErrRestore) || m.State().Running || m.State().Problem == "" {
					t.Fatal("ambiguous routes reported as restored", err, *core.events)
				}
				if err := m.Stop(ctx); !errors.Is(err, tunguard.ErrPending) || !m.journal {
					t.Fatal("retry lost recovery", err)
				}
				g.recoverFail = 0
			}
			if err := m.Stop(ctx); err != nil || m.journal || g.pending || m.State().Running {
				t.Fatal("retry failed", err, *core.events)
			}
			*core.events = nil
			if err := m.Stop(ctx); err != nil || slices.Contains(*core.events, "recover") {
				t.Fatal("repeated a completed recovery", err, *core.events)
			}
		})
	}
}
