package client

import (
	"bytes"
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"

	"nelan/internal/app"
	"nelan/internal/profile"
)

func TestNetworkSwitchSequence(t *testing.T) {
	m, core, settings, _, raw := setup(t)
	if err := apply(t, m, raw); err != nil {
		t.Fatal(err)
	}
	draft := append(bytes.Clone(raw), "# editor only\n"...)
	var previous uint64
	for _, step := range []struct {
		mode              Mode
		enabled, sys, tun bool
		path              string
		events            []string
	}{
		{System, true, true, false, "mixed-port", []string{"proxy-on"}},
		{Tunnel, true, false, true, "tun.enable", []string{"proxy-off", "journal", "apply:true", "verify"}},
		{System, true, true, false, "tun.enable", []string{"apply:false", "recover", "proxy-on"}},
		{System, false, false, false, "mixed-port", []string{"proxy-off"}},
		{Tunnel, true, false, true, "tun.enable", []string{"journal", "apply:true", "verify"}},
		{Tunnel, false, false, false, "tun.enable", []string{"apply:false", "recover"}},
	} {
		*core.events = nil
		before := m.State()
		next, err := m.Switch(t.Context(), step.mode, step.enabled, before.Document.Version, draft)
		if err != nil {
			t.Fatal(err)
		}
		st := m.State()
		if !st.Running || st.Proxy != step.sys || st.Tun != step.tun || m.journal != step.tun || st.Document.Tun != step.tun ||
			(settings.address != "") != step.sys || settings.address != st.ProxyTarget || !slices.Equal(*core.events, step.events) {
			t.Fatal("wrong mode or operation order", step.mode, step.enabled, *core.events)
		}
		if st.Change.Revision <= previous || st.Change.Path != step.path ||
			st.Change.Before != setting(before.Proxy, before.Tun) || st.Change.After != setting(step.sys, step.tun) {
			t.Fatal("incorrect change feedback", st.Change)
		}
		if _, err := m.Undo(t.Context(), previous, next); !errors.Is(err, ErrUndo) {
			t.Fatal("stale undo accepted", err)
		}
		if !bytes.Contains(next, []byte("# editor only")) || bytes.Contains(core.raw, []byte("# editor only")) || !bytes.Equal(core.raw, st.Document.Raw) {
			t.Fatal("draft leaked or disappeared")
		}
		assertApproved(t, m, core.raw)
		previous, draft = st.Change.Revision, next
	}
}

func TestTunUndoRestoresOriginalDraftBytes(t *testing.T) {
	for _, typ := range []string{"absent", "draft-created-later", "flow", "spelling", "draft-options"} {
		t.Run(typ, func(t *testing.T) {
			m, core, _, _, raw := setup(t)
			switch typ {
			case "flow":
				raw = append(raw, "tun: {stack: mixed} # keep\n"...)
			case "spelling":
				raw = append(raw, "tun: {enable: FALSE} # keep\n"...)
			}
			raw = bytes.ReplaceAll(raw, []byte("\n"), []byte("\r\n"))
			if err := apply(t, m, raw); err != nil {
				t.Fatal(err)
			}
			draft := append(bytes.Clone(raw), "# unrelated draft\r\n"...)
			if typ == "draft-options" {
				draft = append(draft, "tun: {stack: mixed} # draft only\r\n"...)
			}
			if typ == "draft-created-later" {
				draft = nil
			}
			edited, err := m.Switch(t.Context(), Tunnel, true, m.doc.Version, draft)
			if err != nil {
				t.Fatal(err)
			}
			if draft == nil {
				draft, edited = raw, m.doc.Raw
			}
			rev := m.State().Change.Revision
			conflict := []byte(strings.Replace(string(edited), "enable: true", "enable: false", 1))
			if got, err := m.Undo(t.Context(), rev, conflict); !errors.Is(err, profile.ErrDraftConflict) || !bytes.Equal(got, conflict) || !m.State().Tun {
				t.Fatal("overwrote a same-field edit", err)
			}
			// Further typing may move the field. Neither comments that look
			// like the setting nor unrelated new fields belong to this undo.
			later := func(b []byte) []byte {
				return []byte("# enable: true\r\n" + string(b) + "log-level: info\r\n")
			}
			got, err := m.Undo(t.Context(), rev, later(edited))
			if err != nil || !bytes.Equal(got, later(draft)) || !bytes.Equal(core.raw, raw) || m.State().Change.Revision != 0 {
				t.Fatalf("undo rewrote unrelated bytes: %q (%v)", got, err)
			}
			assertApproved(t, m, raw)
			if _, err := m.Switch(t.Context(), Tunnel, true, m.doc.Version, got); err != nil {
				t.Fatal("undo left a false draft conflict", err)
			}
		})
	}
}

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

func TestUnconfirmedLocalProxyRequiresRelease(t *testing.T) {
	for _, origin := range []string{"off", "tun"} {
		t.Run(origin, func(t *testing.T) {
			m, core, _, _, raw := setup(t)
			ctx := t.Context()
			proxy := &partialTerminalProxy{fail: true, hold: true}
			m.proxy = app.NewProxyMode(proxy, nil)
			if origin == "tun" {
				var err error
				raw, err = profile.SetTun(raw, true)
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := apply(t, m, raw); err != nil {
				t.Fatal(err)
			}
			base := m.doc.Version
			review, err := m.Preview(ctx, "编辑", base, append(bytes.Clone(raw), "# pending\n"...))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := m.Switch(ctx, System, true, base, nil); err == nil {
				t.Fatal("unconfirmed installation reported success")
			}
			st := m.State()
			if !st.Proxy || st.ProxyTarget == "" || st.ProxyTarget != proxy.address || !st.Running || st.Problem == "" || st.Change.Revision != 0 {
				t.Fatal("lost the listener or failed to report pending recovery", st.Problem)
			}
			if origin == "tun" {
				if _, err := m.endpoint(); err == nil {
					t.Fatal("served an unapproved configuration")
				}
			}
			assertApproved(t, m, raw)
			*core.events = nil
			if _, err := m.Switch(ctx, System, true, base, nil); err == nil {
				t.Fatal("same target was treated as a successful installation")
			}
			if err := m.Start(ctx, false); err == nil {
				t.Fatal("resume ignored pending recovery")
			}
			if err := m.Apply(ctx, review); err == nil || len(*core.events) != 0 {
				t.Fatal("another change displaced pending recovery", err, *core.events)
			}
			if err := m.Stop(ctx); err == nil || !core.status.Running || proxy.address != st.ProxyTarget {
				t.Fatal("listener stopped before the proxy was restored", err)
			}
			proxy.hold, proxy.fail = false, false
			if origin == "off" {
				if _, err := m.Switch(ctx, System, false, base, nil); err != nil || m.State().Change.Revision != 0 || !m.State().Running {
					t.Fatal("recovery became an undoable proxy installation", err)
				}
			} else {
				if err := m.Stop(ctx); err != nil || core.status.Running {
					t.Fatal("could not stop after restoring the proxy", err)
				}
				if err := m.Start(ctx, false); err != nil || !m.State().Tun {
					t.Fatal("could not resume the approved TUN", err)
				}
			}
			if m.State().Proxy || proxy.address != "" || m.State().Problem != "" {
				t.Fatal("stale proxy recovery after retry", m.State().Problem)
			}
		})
	}
}

func TestLocalProxyCancellationAfterWrite(t *testing.T) {
	m, _, _, _, raw := setup(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	proxy := &partialTerminalProxy{onEnable: func(string) { cancel() }}
	m.proxy = app.NewProxyMode(proxy, nil)
	if err := apply(t, m, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Switch(ctx, System, true, m.doc.Version, nil); !errors.Is(err, context.Canceled) || proxy.address != "" || m.State().Proxy || m.State().Change.Revision != 0 {
		t.Fatal("uncommitted proxy survived cancellation", err)
	}
}

func TestCloseRetriesOnlyPendingNetworkCleanup(t *testing.T) {
	for _, mode := range []Mode{System, Tunnel} {
		t.Run(string(mode), func(t *testing.T) {
			m, core, settings, guard, raw := setup(t)
			ctx := t.Context()
			g := &journalGuard{guardTest: guard}
			m.guard = g
			if err := apply(t, m, raw); err != nil {
				t.Fatal(err)
			}
			if _, err := m.Switch(ctx, mode, true, m.doc.Version, nil); err != nil {
				t.Fatal(err)
			}
			settings.hold = true
			g.recoverFail = 2
			for range 2 {
				if err := m.Close(ctx); err == nil || m.State().Problem == "" || core.status.Running {
					t.Fatal("incomplete shutdown reported success", err, *core.events)
				}
				if err := m.Start(ctx, false); !errors.Is(err, net.ErrClosed) {
					t.Fatal("failed close allowed a restart", err)
				}
			}
			settings.hold = false
			*core.events = nil
			if err := m.Close(ctx); err != nil || m.journal || g.pending || settings.address != "" || m.State().Problem != "" {
				t.Fatal("shutdown did not finish recovery", err, *core.events)
			}
			if err := m.Close(ctx); err != nil || len(*core.events) != 1 {
				t.Fatal("shutdown repeated completed work", err, *core.events)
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
