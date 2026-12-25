package updater

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func waitScheduler(t *testing.T, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("scheduler timeout waiting for %s", desc)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestSchedulerImmediateTriggerRespectsIntervalWithFakeClock(t *testing.T) {
	t0 := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	clock := &fakeClock{now: t0}
	var checks atomic.Int32
	mgr := NewManager(Options{
		CurrentVersion: "0.1.0",
		Now:            clock.Now,
		Backend: &fakeBackend{
			enabled: true,
			checkFn: func(context.Context) (*Release, error) {
				checks.Add(1)
				return nil, nil
			},
		},
	})
	var interval atomic.Int64
	interval.Store(int64(time.Hour))
	sched := NewScheduler(SchedulerOptions{
		Manager:  mgr,
		Interval: func() time.Duration { return time.Duration(interval.Load()) },
		Now:      clock.Now,
		Jitter:   func(time.Time, time.Duration) time.Duration { return 0 },
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go sched.Run(ctx)

	waitScheduler(t, "initial check", func() bool { return checks.Load() == 1 })
	if st := mgr.State(); st.Status != StatusUpToDate {
		t.Fatalf("unexpected state after initial check: %+v", st)
	}

	// Trigger before the interval elapses does nothing.
	sched.Trigger()
	time.Sleep(40 * time.Millisecond)
	if got := checks.Load(); got != 1 {
		t.Fatalf("early trigger ran check: checks=%d", got)
	}

	clock.Advance(time.Hour)
	sched.Trigger()
	waitScheduler(t, "due trigger check", func() bool { return checks.Load() == 2 })
}

func TestSchedulerPeriodicAndSettingWakeWithRealClock(t *testing.T) {
	var checks atomic.Int32
	mgr := NewManager(Options{
		CurrentVersion: "0.1.0",
		Backend: &fakeBackend{
			enabled: true,
			checkFn: func(context.Context) (*Release, error) {
				checks.Add(1)
				return nil, nil
			},
		},
	})
	var interval atomic.Int64
	interval.Store(int64(time.Hour))
	sched := NewScheduler(SchedulerOptions{
		Manager:  mgr,
		Interval: func() time.Duration { return time.Duration(interval.Load()) },
		Jitter:   func(time.Time, time.Duration) time.Duration { return 0 },
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go sched.Run(ctx)

	waitScheduler(t, "initial check", func() bool { return checks.Load() == 1 })

	// Shorten the interval and wake the scheduler: it should check again soon.
	interval.Store(int64(30 * time.Millisecond))
	sched.Wake()
	waitScheduler(t, "second check after Wake", func() bool { return checks.Load() >= 2 })
	waitScheduler(t, "periodic check", func() bool { return checks.Load() >= 3 })
}

func TestSchedulerRetriesFailedCheckAfterBackoff(t *testing.T) {
	t0 := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	clock := &fakeClock{now: t0}
	var checks atomic.Int32
	mgr := NewManager(Options{
		CurrentVersion: "0.1.0",
		Now:            clock.Now,
		Backend: &fakeBackend{
			enabled: true,
			checkFn: func(context.Context) (*Release, error) {
				checks.Add(1)
				return nil, errors.New("offline")
			},
		},
	})
	sched := NewScheduler(SchedulerOptions{
		Manager:  mgr,
		Interval: func() time.Duration { return 24 * time.Hour },
		Now:      clock.Now,
		Jitter:   func(time.Time, time.Duration) time.Duration { return 0 },
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go sched.Run(ctx)

	waitScheduler(t, "initial failing check", func() bool { return checks.Load() == 1 })

	// Still inside 15m backoff: trigger must not retry.
	clock.Advance(5 * time.Minute)
	sched.Trigger()
	time.Sleep(40 * time.Millisecond)
	if got := checks.Load(); got != 1 {
		t.Fatalf("failed check retried before backoff elapsed: checks=%d", got)
	}

	clock.Advance(10 * time.Minute)
	sched.Trigger()
	waitScheduler(t, "retry after backoff", func() bool { return checks.Load() == 2 })
}

func TestSchedulerStopsOnCancel(t *testing.T) {
	var checks atomic.Int32
	mgr := NewManager(Options{
		CurrentVersion: "0.1.0",
		Backend: &fakeBackend{
			enabled: true,
			checkFn: func(context.Context) (*Release, error) {
				checks.Add(1)
				return nil, nil
			},
		},
	})
	sched := NewScheduler(SchedulerOptions{
		Manager:  mgr,
		Interval: func() time.Duration { return 30 * time.Millisecond },
		Jitter:   func(time.Time, time.Duration) time.Duration { return 0 },
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		sched.Run(ctx)
	}()
	waitScheduler(t, "initial check", func() bool { return checks.Load() == 1 })
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("scheduler did not stop after context cancellation")
	}
}
