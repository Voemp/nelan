package client

import (
	"bytes"
	"context"
	"errors"
	"net"
	"testing"

	"nelan/internal/app"
)

func TestLocalActionsLeaveReplacedProxyAlone(t *testing.T) {
	for _, owner := range []string{"access", "other-target"} {
		t.Run(owner, func(t *testing.T) {
			m, core, settings, _, raw := setup(t)
			ctx := t.Context()
			m.proxy = app.NewProxyMode(settings, func(context.Context, string, string) (net.Conn, error) {
				return nil, net.ErrClosed
			})
			t.Cleanup(func() { _ = m.proxy.Close(context.Background()) })
			if err := apply(t, m, raw); err != nil {
				t.Fatal(err)
			}
			base := m.State().Document.Version
			if _, err := m.Switch(ctx, System, true, base, nil); err != nil {
				t.Fatal(err)
			}
			rev := m.State().Change.Revision
			review, err := m.Preview(ctx, "编辑", base, append(bytes.Clone(raw), "# edit\n"...))
			if err != nil {
				t.Fatal(err)
			}
			if err := m.proxy.Set(ctx, false); err != nil {
				t.Fatal(err)
			}
			if owner == "access" {
				err = m.proxy.Set(ctx, true)
			} else {
				err = m.proxy.PointAt(ctx, "127.0.0.1:1")
			}
			if err != nil {
				t.Fatal(err)
			}
			replacement := settings.address
			*core.events = nil
			if _, err := m.Undo(ctx, rev, nil); !errors.Is(err, ErrUndo) {
				t.Fatal("stale undo accepted", err)
			}
			if _, err := m.Switch(ctx, System, false, base, nil); err == nil {
				t.Fatal("disabled another entry")
			}
			if err := m.Apply(ctx, review); err == nil || len(*core.events) != 0 {
				t.Fatal("approval displaced a newer entry", err, *core.events)
			}
			if err := m.Stop(ctx); err != nil {
				t.Fatal(err)
			}
			if err := m.Close(ctx); err != nil {
				t.Fatal(err)
			}
			if !m.proxy.Active() || settings.address != replacement || !m.State().Proxy || m.State().ProxyTarget != m.proxy.Target() {
				t.Fatal("cleanup released another entry", *core.events)
			}
		})
	}
}

func TestLocalNetworkCancellationBeforeMutation(t *testing.T) {
	m, core, settings, _, raw := setup(t)
	ctx := t.Context()
	if err := apply(t, m, raw); err != nil {
		t.Fatal(err)
	}
	base := m.State().Document.Version
	r, err := m.Preview(ctx, "编辑", base, append(bytes.Clone(raw), "# edit\n"...))
	if err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	*core.events = nil
	if _, err := m.Switch(canceled, System, true, base, raw); !errors.Is(err, context.Canceled) || len(*core.events) != 0 {
		t.Fatal("enabled after cancellation", err, *core.events)
	}
	if _, err := m.Switch(ctx, System, true, base, nil); err != nil {
		t.Fatal(err)
	}
	active := m.State()
	*core.events = nil
	if _, err := m.Switch(canceled, System, false, base, raw); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := m.Switch(canceled, Tunnel, true, base, raw); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := m.Undo(canceled, active.Change.Revision, raw); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := m.Apply(canceled, r); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := m.Stop(canceled); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if len(*core.events) != 0 || settings.address != active.ProxyTarget || m.State().Change != active.Change || !m.State().Running {
		t.Fatal("canceled request mutated the live state", *core.events)
	}
	if err := m.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	*core.events = nil
	if err := m.Start(canceled, false); !errors.Is(err, context.Canceled) || len(*core.events) != 0 {
		t.Fatal("canceled start triggered recovery", err, *core.events)
	}
}
