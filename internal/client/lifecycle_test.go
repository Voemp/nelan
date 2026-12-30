package client

import (
	"bytes"
	"context"
	"errors"
	"net"
	"path/filepath"
	"testing"

	"nelan/internal/app"
	"nelan/internal/mihomo"
)

// Hooks run synchronously under the manager lock at a specific lifecycle
// boundary. No child process, system setting or real route is involved.
type lifecycleCore struct {
	*fakeCore
	afterCheck   func()
	beforeReload func()
	afterApply   func() error
	stop         func(context.Context) error
}

func (c *lifecycleCore) Check(ctx context.Context, raw []byte) error {
	if err := c.fakeCore.Check(ctx, raw); err != nil {
		return err
	}
	if c.afterCheck != nil {
		c.afterCheck()
	}
	return nil
}

func (c *lifecycleCore) Apply(ctx context.Context, raw []byte) error {
	if err := c.fakeCore.Apply(ctx, raw); err != nil {
		return err
	}
	if c.afterApply != nil {
		return c.afterApply()
	}
	return nil
}

func (c *lifecycleCore) Reload(ctx context.Context, raw []byte) error {
	if c.beforeReload != nil {
		c.beforeReload()
	}
	if !c.status.Running {
		return mihomo.ErrNotRunning
	}
	return c.Apply(ctx, raw)
}

func (c *lifecycleCore) Stop(ctx context.Context) error {
	if c.stop != nil {
		return c.stop(ctx)
	}
	return c.fakeCore.Stop(ctx)
}

func assertApproved(t *testing.T, m *Manager, raw []byte) {
	t.Helper()
	disk, err := m.files.Load()
	if err != nil || !bytes.Equal(Raw(disk), raw) {
		t.Fatal("unexpected disk version", err)
	}
	good, err := m.files.LastGood()
	if err != nil || !bytes.Equal(Raw(good), raw) || !bytes.Equal(Raw(m.State().Document), raw) {
		t.Fatal("unexpected approved version", err)
	}
}

func TestApplyNeverRestartsExitedCore(t *testing.T) {
	for _, stage := range []string{"before-check", "during-check", "before-reload", "apply-error", "apply-success"} {
		t.Run(stage, func(t *testing.T) {
			m, core, settings, _, raw := setup(t)
			if err := apply(t, m, raw); err != nil {
				t.Fatal(err)
			}
			if _, err := m.Switch(t.Context(), System, true, m.doc.Version, nil); err != nil {
				t.Fatal(err)
			}
			probe := &lifecycleCore{fakeCore: core}
			m.core = probe
			exit := func() {
				core.status = mihomo.Status{LastError: mihomo.ErrExited.Error()}
				core.raw = nil
			}
			wantApplies := 0
			switch stage {
			case "before-check":
				exit()
			case "during-check":
				probe.afterCheck = exit
			case "before-reload":
				probe.beforeReload = exit
			default:
				wantApplies = 1
				probe.afterApply = func() error {
					probe.afterApply = nil
					exit()
					if stage == "apply-error" {
						return mihomo.ErrExited
					}
					return nil
				}
			}
			*core.events = nil
			err := apply(t, m, append(bytes.Clone(raw), "# candidate\n"...))
			if !errors.Is(err, mihomo.ErrExited) || core.status.Running || m.State().Proxy || settings.address != "" || m.State().Change.Revision != 0 {
				t.Fatal("failed reload revived the process or its proxy", err, *core.events)
			}
			n := 0
			for _, e := range *core.events {
				if e == "apply:false" {
					n++
				}
			}
			if n != wantApplies {
				t.Fatalf("got %d core applications, want %d: %v", n, wantApplies, *core.events)
			}
			assertApproved(t, m, raw)
			if err := m.Poll(t.Context()); err != nil || m.State().Running {
				t.Fatal("poll restarted the core", err)
			}
		})
	}
}

func TestStartRollbackAndStopVerification(t *testing.T) {
	m, core, settings, _, raw := setup(t)
	ctx := t.Context()
	svc, err := app.Open(filepath.Join(t.TempDir(), "config.json"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	m.service = svc
	if err := apply(t, m, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Switch(ctx, System, true, m.doc.Version, nil); err != nil {
		t.Fatal(err)
	}
	if err := svc.RememberNetworkMode(true, m.proxy, nil); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(ctx); err != nil {
		t.Fatal(err)
	}
	probe := &lifecycleCore{fakeCore: core}
	next, err := Open(Options{Dir: m.Dir(), Core: probe, Service: svc, Guard: m.guard, Proxy: m.proxy})
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close(ctx)
	settings.fail = true
	if err := next.Start(ctx, true); err == nil || next.State().Running || next.State().Proxy || next.State().Problem == "" {
		t.Fatal("a rejected automatic proxy left a partial start", err, *core.events)
	}
	settings.fail = false
	if err := next.Start(ctx, true); err != nil || !next.State().Running || !next.State().Proxy || next.State().Problem != "" {
		t.Fatal("automatic start could not retry", err)
	}
	probe.stop = func(context.Context) error { return nil }
	if err := next.Stop(ctx); err == nil || !next.State().Running || svc.CorePaused() {
		t.Fatal("reported a running core as stopped", err)
	}
	probe.stop = nil
	if err := next.Stop(ctx); err != nil || next.State().Running || !svc.CorePaused() {
		t.Fatal("stop retry failed", err)
	}
	interrupted, cancel := context.WithCancel(ctx)
	defer cancel()
	probe.afterApply = func() error { cancel(); return nil }
	if err := next.Start(interrupted, false); !errors.Is(err, context.Canceled) || next.State().Running || !svc.CorePaused() {
		t.Fatal("canceled activation survived", err)
	}
	assertApproved(t, next, raw)
}

func TestClosedManagerRejectsNetworkWork(t *testing.T) {
	m, core, _, _, raw := setup(t)
	ctx := t.Context()
	if err := apply(t, m, raw); err != nil {
		t.Fatal(err)
	}
	base := m.doc.Version
	r, err := m.Preview(ctx, "编辑", base, append(bytes.Clone(raw), "# pending\n"...))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Close(ctx); err != nil {
		t.Fatal(err)
	}
	*core.events = nil
	_, switchErr := m.Switch(ctx, Tunnel, true, base, nil)
	for _, err := range []error{m.Start(ctx, true), m.Start(ctx, false), m.Stop(ctx), m.Apply(ctx, r), m.Poll(ctx), switchErr} {
		if !errors.Is(err, net.ErrClosed) {
			t.Fatal("closed client accepted network work", err)
		}
	}
	if err := m.Close(ctx); err != nil || len(*core.events) != 0 || m.State().Running {
		t.Fatal("closed client resumed operations", err, *core.events)
	}
	assertApproved(t, m, raw)
}
