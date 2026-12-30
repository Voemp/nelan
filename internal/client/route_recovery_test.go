package client

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"

	"nelan/internal/platform/tunguard"
	"nelan/internal/profile"
)

// Like the platform guard, refuse a fresh plan until the previous journal
// has been recovered. Cancellation can arrive just after the durable write.
type journalGuard struct {
	*guardTest
	pending     bool
	afterWrite  context.CancelFunc
	recoverFail int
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
