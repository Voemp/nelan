package device

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestNotificationBoundToOneOutage(t *testing.T) {
	ctx, n := t.Context(), newLoopNet()
	notices := make(chan Notification, 8)
	retired := make(chan uint64, 8)
	a := n.start(t, "A", newEcho(t).Options)
	c := n.start(t, "C", newEcho(t).Options)
	b := n.start(t, "B", Options{
		Notify:             func(ev Notification) { notices <- ev },
		RetireNotification: func(revision uint64) { retired <- revision },
	})
	expectRetired := func(exit ExitSelection) {
		t.Helper()
		select {
		case revision := <-retired:
			if revision != exit.Revision {
				t.Fatalf("withdrew outage %d instead of %d", revision, exit.Revision)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("outage %d remains visible", exit.Revision)
		}
	}
	for _, host := range []*Service{a, c} {
		must(t, host.SetPermissions("B", Permissions{Exit: true}))
		must(t, host.SetSharing(true))
	}
	pause := func(id string) ExitSelection {
		t.Helper()
		n.online(id, false)
		if err := b.Check(ctx); !errors.Is(err, ErrOffline) {
			t.Fatalf("offline check: %v", err)
		}
		select {
		case ev := <-notices:
			if ev.PeerID != id || !ev.Blocked || ev.Revision == 0 || ev.ExitSelection != b.Snapshot().Selection() {
				t.Fatalf("wrong outage %+v for %+v", ev, b.Snapshot())
			}
			return ev.ExitSelection
		case <-time.After(2 * time.Second):
			t.Fatal("missing outage notification")
			return ExitSelection{}
		}
	}
	stale := func(old ExitSelection) {
		t.Helper()
		before := b.Snapshot().Selection()
		if err := b.CheckExit(ctx, old); !errors.Is(err, ErrExitChanged) {
			t.Fatalf("accepted stale check %+v: %v", old, err)
		}
		if err := b.ConfirmDirectFor(ctx, old, func(context.Context, bool) error {
			t.Fatal("stale confirmation reached system capture")
			return nil
		}); !errors.Is(err, ErrExitChanged) || b.Snapshot().Selection() != before {
			t.Fatalf("accepted stale confirmation %+v: %v", old, err)
		}
	}
	must(t, b.UseRemote(ctx, "A", acceptSwitch))
	healthy := b.Snapshot().Selection()
	first := pause("A")
	stale(healthy)
	stale(ExitSelection{})
	stale(ExitSelection{PeerID: "C", Revision: first.Revision, Blocked: true})
	for range 3 {
		if err := b.CheckExit(ctx, first); !errors.Is(err, ErrOffline) {
			t.Fatalf("still offline: %v", err)
		}
	}
	n.online("A", true)
	must(t, a.SetPermissions("B", Permissions{}))
	if err := b.CheckExit(ctx, first); !errors.Is(err, ErrDenied) || b.Snapshot().Selection() != first {
		t.Fatalf("online without a grant changed the outage: %v", err)
	}
	if len(retired) != 0 {
		t.Fatal("outage dismissed before verifying the grant")
	}
	must(t, a.SetPermissions("B", Permissions{Exit: true}))
	must(t, b.CheckExit(ctx, first))
	expectRetired(first)
	if st := b.Snapshot(); st.Blocked || !st.Recovered || st.Exit.ID != "A" {
		t.Fatalf("did not verify and recover A: %+v", st)
	}
	stale(first)
	stale(healthy)
	second := pause("A")
	stale(first)
	must(t, b.UseRemote(ctx, "C", acceptSwitch))
	expectRetired(second)
	third := pause("C")
	stale(second)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := b.ConfirmDirectFor(canceled, third, acceptSwitch); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled confirmation: %v", err)
	}
	failure := errors.New("restore failed")
	if err := b.ConfirmDirectFor(ctx, third, func(context.Context, bool) error { return failure }); !errors.Is(err, failure) {
		t.Fatalf("failed release: %v", err)
	}
	if _, err := b.DialContext(ctx, "tcp", "blocked.test:443"); !errors.Is(err, ErrBlocked) || b.Snapshot().Selection() != third {
		t.Fatal("failed release did not preserve blocking")
	}
	if len(retired) != 0 {
		t.Fatal("failed release dismissed the outage")
	}
	must(t, b.ConfirmDirectFor(ctx, third, acceptSwitch))
	expectRetired(third)
	stale(third)
	n.online("C", true)
	must(t, b.Check(ctx))
	if b.Snapshot().Mode != Direct || len(notices) != 0 {
		t.Fatal("repeated a notification or replaced the explicit local choice")
	}
}

type notificationMesh struct {
	mesh
	checking, resume chan struct{}
}

func (m notificationMesh) status(ctx context.Context) (meshState, error) {
	close(m.checking)
	select {
	case <-m.resume:
		return meshState{state: "NeedsLogin"}, nil
	case <-ctx.Done():
		return meshState{}, ctx.Err()
	}
}

func TestNotificationCheckDiscardsLateNetworkStatus(t *testing.T) {
	m := notificationMesh{checking: make(chan struct{}), resume: make(chan struct{})}
	s := &Service{live: &session{mesh: m, ctx: t.Context()}}
	s.state.Mode = Remote
	exit := Exit{Node: Node{ID: "A"}}
	s.pauseLocked(exit, ErrOffline)
	first := s.Snapshot().Selection()
	done := make(chan error, 1)
	go func() { done <- s.CheckExit(t.Context(), first) }()
	<-m.checking
	// Simulate a new selection and loss while the old status call is in flight.
	s.mu.Lock()
	s.resumeLocked(exit)
	s.pauseLocked(exit, ErrOffline)
	s.mu.Unlock()
	next := s.Snapshot().Selection()
	close(m.resume)
	if err := <-done; !errors.Is(err, ErrExitChanged) {
		t.Fatalf("late status: %v", err)
	}
	if st := s.Snapshot(); st.Selection() != next || st.LoginRequired {
		t.Fatalf("late result changed the new outage: %+v", st)
	}
}
