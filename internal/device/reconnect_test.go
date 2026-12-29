package device

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"nelan/internal/store"
)

type reconnectMesh struct {
	*loopMesh
	override atomic.Pointer[meshState]
}

func (m *reconnectMesh) status(ctx context.Context) (meshState, error) {
	if next := m.override.Load(); next != nil {
		return *next, nil
	}
	return m.loopMesh.status(ctx)
}

func TestReconnectRequiresVerifiedIdentity(t *testing.T) {
	ctx := t.Context()
	s, err := New(Options{Dir: t.TempDir(), Secrets: fakeSecrets{}})
	must(t, err)
	t.Cleanup(func() { must(t, s.Close()) })
	m := &reconnectMesh{loopMesh: &loopMesh{newLoopNet(), "B"}}
	s.open = func(string, string, store.Secrets) (mesh, error) { return m, nil }
	if s.Snapshot().CanReconnect {
		t.Fatal("first use skipped device setup")
	}
	m.override.Store(&meshState{state: "NeedsLogin"})
	must(t, s.SetEnabled(true))
	if err := s.Check(ctx); !errors.Is(err, ErrOffline) || s.Snapshot().CanReconnect {
		t.Fatal("a login prompt was mistaken for a verified identity", err)
	}
	must(t, s.SetEnabled(false))
	if s.Snapshot().CanReconnect {
		t.Fatal("incomplete login allowed a shortcut")
	}
	for _, bad := range []meshState{
		{state: "NeedsLogin"},
		{state: "NeedsMachineAuth"},
		{state: "Running", self: Node{ID: "B", Online: false}},
		{state: "Running"},
	} {
		m.override.Store(nil)
		must(t, s.SetEnabled(true))
		must(t, s.Check(ctx))
		if st := s.Snapshot(); !st.CanReconnect || !st.Self.Online {
			t.Fatalf("verified identity not recognized: %+v", st)
		}
		must(t, s.SetEnabled(false))
		if st := s.Snapshot(); !st.CanReconnect || st.Enabled || st.Self != (Node{}) || len(st.Peers) != 0 || st.Sharing {
			t.Fatalf("shutdown lost the shortcut or retained live data: %+v", st)
		}
		must(t, s.SetEnabled(true))
		must(t, s.Check(ctx))
		m.override.Store(&bad)
		if err := s.Check(ctx); !errors.Is(err, ErrOffline) || s.Snapshot().CanReconnect {
			t.Fatalf("%q did not invalidate the shortcut: %v", bad.state, err)
		}
		must(t, s.SetEnabled(false))
		if s.Snapshot().CanReconnect {
			t.Fatalf("stopping after %q restored a stale shortcut", bad.state)
		}
	}
}
