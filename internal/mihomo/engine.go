// Package mihomo owns one local desktop sidecar. The caller owns the approved
// YAML, its persistence and system integration. No configuration is saved here.
package mihomo

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const operationTimeout = 30 * time.Second

var (
	ErrBusy       = errors.New("Mihomo 正在校验或应用配置")
	ErrNotRunning = errors.New("Mihomo 未运行")
	ErrExited     = errors.New("Mihomo 意外退出")
	ErrRollback   = errors.New("Mihomo 未能恢复先前配置，已停止内核")
)

type Status struct {
	Running   bool
	Version   string
	PID       int
	StartedAt time.Time
	LastError string
}

type Engine struct {
	dir, executable string
	mu              sync.Mutex
	status          Status
	current         *session
	pending         *operation
}

type operation struct {
	cancel context.CancelFunc
	done   chan struct{}
}

type session struct {
	*controller
	cmd       *exec.Cmd
	ctx       context.Context
	cancel    context.CancelFunc
	done      chan struct{}
	events    observations
	observers sync.WaitGroup
	logsReady chan struct{}

	// Kept in memory so an unsuccessful live reload can restore the last
	// accepted configuration. Check also reads want under the engine lock.
	raw  []byte
	want inbounds
}

// New uses dir as the sidecar's resource/cache directory and executable as its
// binary. An empty executable resolves beside the running desktop application.
func New(dir, executable string) *Engine {
	return &Engine{dir: dir, executable: executable}
}

// Status is a non-blocking view of the process, including unexpected exits.
func (e *Engine) Status() Status {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.status
}

// Done closes when the current process has been reaped, including after a
// crash. It is nil when stopped. Check Status().LastError to distinguish exits.
func (e *Engine) Done() <-chan struct{} {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.current == nil {
		return nil
	}
	return e.current.done
}

// Version can also be queried before the first Apply.
func (e *Engine) Version(ctx context.Context) (string, error) {
	if s := e.Status(); s.Running {
		return s.Version, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd, err := e.command(ctx, "-v")
	if err != nil {
		return "", err
	}
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	fields := strings.Fields(string(out))
	if err != nil || len(fields) < 3 || fields[0] != "Mihomo" || fields[1] != "Meta" || !versionPattern.MatchString(fields[2]) {
		return "", ErrExecutable
	}
	return fields[2], nil
}

// Apply preflights the exact bytes before starting a child or hot-reloading it.
// The request context controls the operation, not the life of a running core.
func (e *Engine) Apply(ctx context.Context, raw []byte) error {
	return e.configure(ctx, raw, applyConfig)
}

// Reload only targets the running instance. A caller restoring a previously
// active configuration must not accidentally start a new child after a crash.
func (e *Engine) Reload(ctx context.Context, raw []byte) error {
	return e.configure(ctx, raw, reloadOnly)
}

type configAction uint8

const (
	checkOnly configAction = iota
	applyConfig
	reloadOnly
)

// Serialize validation and mutation of a shared resource directory. Stop can
// cancel a standalone Check just as it can interrupt the preflight of Apply.
func (e *Engine) configure(ctx context.Context, raw []byte, action configAction) error {
	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	op := &operation{cancel: cancel, done: make(chan struct{})}
	e.mu.Lock()
	if e.pending != nil {
		e.mu.Unlock()
		return ErrBusy
	}
	s := e.current
	if action == reloadOnly && (s == nil || !e.status.Running || s.ctx.Err() != nil) {
		e.mu.Unlock()
		return ErrNotRunning
	}
	e.pending = op
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		e.pending = nil
		close(op.done)
		e.mu.Unlock()
	}()

	want, err := e.check(ctx, raw)
	if err != nil || action == checkOnly {
		return err
	}
	if s == nil {
		return e.start(ctx, raw, want)
	}
	if s.ctx.Err() != nil {
		return ErrNotRunning
	}
	if err := s.reload(ctx, raw, want); err != nil {
		if s.ctx.Err() != nil {
			return err
		}
		// A canceled or interrupted PUT has an unknown outcome. Bound recovery
		// independently of the caller; Stop still cancels this request.
		restore, cancel := context.WithTimeout(s.ctx, 5*time.Second)
		defer cancel()
		if s.reload(restore, s.raw, s.want) != nil && s.ctx.Err() == nil {
			s.stop(context.Background())
			return errors.Join(err, ErrRollback)
		}
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.current != s || s.ctx.Err() != nil {
		return ErrNotRunning
	}
	s.raw, s.want = bytes.Clone(raw), want
	return nil
}

func (e *Engine) start(ctx context.Context, raw []byte, want inbounds) error {
	c, err := newController()
	if err != nil {
		return err
	}
	life, cancel := context.WithCancel(context.Background())
	s := &session{controller: c, ctx: life, cancel: cancel, done: make(chan struct{}), raw: bytes.Clone(raw), want: want}
	// Start under the same lock used by Stop, so cancellation cannot leave a
	// live, unpublished child behind.
	e.mu.Lock()
	err = ctx.Err()
	if err == nil {
		err = e.spawn(s, s.raw)
	}
	if err != nil {
		e.mu.Unlock()
		cancel()
		c.close()
		return err
	}
	e.current = s
	e.status = Status{}
	e.mu.Unlock()

	version, err := s.ready(ctx, want)
	e.mu.Lock()
	if err == nil {
		err = ctx.Err()
	}
	if err == nil && (e.current != s || life.Err() != nil) {
		err = ErrExited
	}
	if err == nil {
		e.status = Status{Running: true, Version: version, PID: s.cmd.Process.Pid, StartedAt: time.Now()}
	}
	e.mu.Unlock()
	if err != nil {
		s.stop(context.Background())
	}
	return err
}

func (e *Engine) spawn(s *session, raw []byte) error {
	cmd, err := e.command(s.ctx, "-f", "-")
	if err != nil {
		return err
	}
	cmd.Env = append(cmd.Env, "CLASH_OVERRIDE_EXTERNAL_CONTROLLER_UNIX="+s.socket)
	release, err := startGuarded(cmd, raw)
	if err != nil {
		return err
	}
	s.cmd = cmd
	s.observe()
	go func() {
		cmd.Wait()
		release()
		unexpected := s.ctx.Err() == nil
		s.cancel()
		s.observers.Wait()
		s.controller.close()
		e.mu.Lock()
		e.current = nil
		e.status = Status{}
		if unexpected {
			e.status.LastError = ErrExited.Error()
		}
		close(s.done)
		e.mu.Unlock()
	}()
	return nil
}

func (s *session) ready(ctx context.Context, want inbounds) (string, error) {
	tick := time.NewTicker(30 * time.Millisecond)
	defer tick.Stop()
	var version struct {
		Meta    bool
		Version string
	}
	var mismatch time.Time
	for {
		// The API starts before the initial config is installed. Wait for the
		// built-in proxy table and for actual inbound state, not just a socket.
		err := s.request(ctx, http.MethodGet, "/version", nil, &version)
		if err == nil && version.Meta && versionPattern.MatchString(version.Version) &&
			s.request(ctx, http.MethodGet, "/proxies/DIRECT", nil, nil) == nil {
			err = s.verify(ctx, want)
			if err == nil {
				select {
				case <-s.logsReady:
					return version.Version, nil
				case <-s.done:
					return "", ErrExited
				case <-ctx.Done():
					return "", ctx.Err()
				}
			}
			if errors.Is(err, ErrListener) {
				if mismatch.IsZero() {
					mismatch = time.Now()
				}
				if time.Since(mismatch) > time.Second && !want.Tun.Enable {
					return "", ErrListener
				}
			}
		}
		select {
		case <-s.done:
			return "", ErrExited
		case <-ctx.Done():
			if !mismatch.IsZero() && errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return "", ErrListener
			}
			return "", ctx.Err()
		case <-tick.C:
		}
	}
}

// Stop is idempotent. It cancels a pending preflight/reload as well as the
// sidecar, and waits for its single Wait call and private socket cleanup.
func (e *Engine) Stop(ctx context.Context) error {
	e.mu.Lock()
	op, s := e.pending, e.current
	if op != nil {
		op.cancel()
	}
	if s != nil {
		s.cancel()
	}
	e.mu.Unlock()
	if s != nil {
		if err := s.stop(ctx); err != nil {
			return err
		}
	}
	if op != nil {
		select {
		case <-op.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (s *session) stop(ctx context.Context) error {
	s.cancel()
	select {
	case <-s.done:
		return nil
	case <-ctx.Done():
		s.cmd.Process.Kill()
		<-s.done
		return ctx.Err()
	}
}
