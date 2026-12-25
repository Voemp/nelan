package updater

import (
	"context"
	"fmt"
	"hash/fnv"
	"strconv"
	"time"
)

const busyRetryDelay = time.Minute

// SchedulerOptions configures the background update check scheduler.
type SchedulerOptions struct {
	Manager *Manager
	// Interval returns the user's configured automatic check interval.
	Interval func() time.Duration
	Logger   func(level string, msg string)
	// Now overrides the clock for deterministic tests.
	Now func() time.Time
	// Jitter returns an extra delay added after check deadlines. Nil uses a
	// built-in deterministic jitter capped at min(interval/10, 10 minutes).
	Jitter func(due time.Time, interval time.Duration) time.Duration
}

// Scheduler triggers periodic and event-driven silent update checks.
type Scheduler struct {
	opts      SchedulerOptions
	triggerCh chan struct{}
	wakeCh    chan struct{}
}

// NewScheduler creates a Scheduler for mgr.
func NewScheduler(opts SchedulerOptions) *Scheduler {
	return &Scheduler{
		opts:      opts,
		triggerCh: make(chan struct{}, 1),
		wakeCh:    make(chan struct{}, 1),
	}
}

// Trigger asks the scheduler to check now if the configured interval has
// elapsed. It is safe to call from any goroutine and never blocks.
func (s *Scheduler) Trigger() {
	if s == nil {
		return
	}
	select {
	case s.triggerCh <- struct{}{}:
	default:
	}
}

// Wake asks the scheduler to recompute its next check time, for example after
// the interval setting changed. It is safe to call from any goroutine.
func (s *Scheduler) Wake() {
	if s == nil {
		return
	}
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}

func (s *Scheduler) logf(level, format string, args ...any) {
	if s.opts.Logger != nil {
		s.opts.Logger(level, fmt.Sprintf(format, args...))
	}
}

// Run blocks until ctx is canceled, performing silent checks when due.
func (s *Scheduler) Run(ctx context.Context) {
	if s == nil || s.opts.Manager == nil {
		return
	}
	mgr := s.opts.Manager
	notifyCh, unsub := mgr.Subscribe()
	defer unsub()

	nowFn := s.opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	intervalFn := s.opts.Interval
	if intervalFn == nil {
		intervalFn = func() time.Duration { return DefaultCheckInterval }
	}
	currentInterval := func() time.Duration {
		interval := intervalFn()
		if interval <= 0 {
			return DefaultCheckInterval
		}
		return interval
	}

	var (
		timer        *time.Timer
		timerC       <-chan time.Time
		scheduledFor time.Time
	)
	stopTimer := func() {
		if timer == nil {
			return
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer = nil
		timerC = nil
		scheduledFor = time.Time{}
	}
	defer stopTimer()

	for {
		now := nowFn()
		interval := currentInterval()
		status := mgr.State().Status
		due := mgr.nextAutoCheckAt(interval, now)
		if status == StatusReady || status == StatusInstalling {
			// An installed update is waiting for a restart; no check can
			// change what will run on next launch.
			due = now.Add(interval)
		} else if isBusyStatus(status) && !due.After(now) {
			due = now.Add(busyRetryDelay)
		}
		planned := due
		if planned.After(now) {
			planned = planned.Add(s.jitter(planned, interval))
		}
		if timer == nil || !planned.Equal(scheduledFor) {
			stopTimer()
			wait := planned.Sub(now)
			if wait < 0 {
				wait = 0
			}
			timer = time.NewTimer(wait)
			timerC = timer.C
			scheduledFor = planned
		}

		shouldCheck := false
		select {
		case <-ctx.Done():
			return
		case <-notifyCh:
			continue
		case <-s.wakeCh:
			continue
		case <-s.triggerCh:
			now2 := nowFn()
			due2 := mgr.nextAutoCheckAt(currentInterval(), now2)
			shouldCheck = !due2.After(now2)
		case <-timerC:
			timer = nil
			timerC = nil
			scheduledFor = time.Time{}
			now2 := nowFn()
			due2 := mgr.nextAutoCheckAt(currentInterval(), now2)
			shouldCheck = !due2.After(now2)
		}
		if !shouldCheck {
			continue
		}
		if isBusyStatus(mgr.State().Status) || mgr.State().Status == StatusReady || mgr.State().Status == StatusInstalling {
			continue
		}

		if err := mgr.CheckSilent(ctx); err != nil {
			s.logf("WARN", "自动检查更新失败：%v", err)
		}
	}
}

func (s *Scheduler) jitter(due time.Time, interval time.Duration) time.Duration {
	if s.opts.Jitter != nil {
		return s.opts.Jitter(due, interval)
	}
	maxJitter := interval / 10
	if maxJitter > 10*time.Minute {
		maxJitter = 10 * time.Minute
	}
	if maxJitter <= 0 {
		return 0
	}
	hasher := fnv.New64a()
	_, _ = hasher.Write([]byte(strconv.FormatInt(due.UnixNano(), 10)))
	return time.Duration(hasher.Sum64() % uint64(maxJitter))
}

func isBusyStatus(status Status) bool {
	return status == StatusChecking || status == StatusDownloading || status == StatusInstalling
}
