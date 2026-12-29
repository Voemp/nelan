package diagnosis

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// Application identifies one process lifetime, including in case of PID reuse.
// Created is the OS creation timestamp in milliseconds since the Unix epoch.
type Application struct {
	Name    string
	PID     int32
	Created int64
}

// Scope is one TCP peer, never a hostname, address range, or process tree.
// A process can be connected to a local proxy instead of the ultimate target.
type Scope struct {
	App      Application
	Target   netip.AddrPort
	Duration time.Duration
}

const (
	DefaultDuration = 30 * time.Second
	MaxDuration     = time.Minute
)

var (
	ErrConsent     = errors.New("需要明确授权本次观察")
	ErrInstance    = errors.New("应用已退出、实例变化或无法核实身份")
	ErrUnavailable = errors.New("系统未提供所需权限或连接信息")
)

func (s Scope) Validate() error {
	if s.App.PID <= 0 || s.App.Created <= 0 || strings.TrimSpace(s.App.Name) == "" {
		return ErrInstance
	}
	ip := s.Target.Addr()
	if !ip.IsValid() || ip.IsUnspecified() || ip.IsMulticast() || ip.Is4In6() || ip.Zone() != "" || s.Target.Port() == 0 {
		return errors.New("请指定一个 TCP 目标 IP 和端口，IPv6 地址需加方括号")
	}
	if s.Duration < time.Second || s.Duration > MaxDuration {
		return errors.New("观察时长限 1 至 60 秒")
	}
	return nil
}

type SocketState string

const (
	NoSocket    SocketState = ""
	SocketSeen  SocketState = "发现套接字"
	Connecting  SocketState = "正在建连"
	Established SocketState = "连接已建立"
	Closing     SocketState = "连接正在关闭"
)

type Phase string

const (
	Running         Phase = "观察中"
	Stopped         Phase = "已停止"
	Expired         Phase = "已到时"
	Unavailable     Phase = "无法继续观察"
	InstanceChanged Phase = "无法核实原实例"
)

// Observation is the entire retained result. Hits counts matching samples,
// not distinct requests. No raw socket table, request data or logs are kept.
type Observation struct {
	Scope                     Scope
	Phase                     Phase
	Started, Until, StoppedAt time.Time
	Samples, Hits             int
	FirstHit, LastHit         time.Time
	LastState                 SocketState
}

// SampleFunc may be injected by a platform adapter. It must return only the
// selected instance's state for the single peer in scope and honor cancellation.
type SampleFunc func(context.Context, Scope) (SocketState, error)

// Session holds a single grant in memory. Stop and Delete also take effect
// while an OS call is outstanding: late samples cannot revive a closed grant.
type Session struct {
	mu     sync.Mutex
	value  Observation
	cancel context.CancelFunc
}

// Start starts a separate, bounded session only after explicit consent. The
// wall-clock deadline is independent of whether the UI is rendering frames.
// A nil sampler uses the read-only local TCP table adapter.
func Start(parent context.Context, scope Scope, approved bool, sample SampleFunc) (*Session, error) {
	if !approved {
		return nil, ErrConsent
	}
	if err := scope.Validate(); err != nil {
		return nil, err
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	if sample == nil {
		sample = localSample
	}
	now := time.Now()
	ctx, cancel := context.WithDeadline(parent, now.Add(scope.Duration))
	until, _ := ctx.Deadline()
	s := &Session{
		value:  Observation{Scope: scope, Phase: Running, Started: now, Until: until},
		cancel: cancel,
	}
	context.AfterFunc(ctx, func() {
		if ctx.Err() == context.DeadlineExceeded {
			s.finish(Expired)
		} else {
			s.Stop()
		}
	})
	go s.collect(ctx, scope, sample)
	return s, nil
}

func (s *Session) collect(ctx context.Context, scope Scope, sample SampleFunc) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	until, _ := ctx.Deadline()
	// On some platforms the monotonic clock pauses while the machine
	// sleeps. Also enforce the original wall deadline before reading and
	// before retaining a result, even if the context timer has not fired.
	wallDeadline := until.Round(0)
	allowed := func(now time.Time) bool {
		if ctx.Err() != nil {
			return false
		}
		if !now.Before(until) || !now.Before(wallDeadline) {
			s.finish(Expired)
			return false
		}
		return true
	}
	for allowed(time.Now()) {
		state, err := sample(ctx, scope)
		at := time.Now()
		if !allowed(at) {
			return
		}
		if err != nil {
			if errors.Is(err, ErrInstance) {
				s.finish(InstanceChanged)
			} else {
				s.finish(Unavailable)
			}
			return
		}
		switch state {
		case NoSocket, SocketSeen, Connecting, Established, Closing:
		default:
			// Never retain arbitrary adapter text as a socket state.
			s.finish(Unavailable)
			return
		}
		s.mu.Lock()
		v := &s.value
		if v.Phase != Running {
			s.mu.Unlock()
			return
		}
		v.Samples++
		if state != NoSocket {
			if v.Hits == 0 {
				v.FirstHit = at
			}
			v.Hits++
			v.LastHit, v.LastState = at, state
		}
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Session) Snapshot() Observation {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.value
}

func (s *Session) finish(phase Phase) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.value.Phase == Running {
		s.value.Phase, s.value.StoppedAt = phase, time.Now()
		s.cancel()
	}
}

func (s *Session) Stop() { s.finish(Stopped) }

// Delete cancels collection and drops the entire in-memory grant and result.
// Callers holding a Snapshot should discard that copy too.
func (s *Session) Delete() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.value = Observation{}
	s.cancel()
}
