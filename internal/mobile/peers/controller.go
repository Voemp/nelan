// Package peers lets a phone use an authorized nelan host from applications
// configured for a loopback SOCKS5 proxy. It never installs a system proxy,
// changes routes or offers the phone as an exit.
package peers

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"

	"nelan/internal/device"
	"nelan/internal/network"
	"nelan/internal/store"
)

// Keep the mobile surface terminal-only. The production implementation owns
// the tsnet identity, host authentication, outage handling and observations.
type terminal interface {
	Snapshot() device.Snapshot
	Subscribe() (<-chan struct{}, func())
	LoginURL() string
	SetEnabled(bool) error
	Check(context.Context) error
	CheckExit(context.Context, device.ExitSelection) error
	Probe(context.Context, string) (device.Exit, error)
	UseRemote(context.Context, string, device.Takeover) error
	ConfirmDirectFor(context.Context, device.ExitSelection, device.Takeover) error
	DialContext(context.Context, string, string) (net.Conn, error)
	DownloadConfig(context.Context, string) ([]byte, error)
	Diagnostics(context.Context, string) ([]byte, error)
	Close() error
}

var (
	errLocal   = errors.New("本机 VPN 或 TUN 正在使用，或状态未确定。请先停止并检查状态。")
	errChanged = errors.New("设备身份或状态已变化，请重新检查")
)

// Controller belongs to the app, not the lifetime of an individual page.
type Controller struct {
	service   terminal
	localBusy func() bool
	remote    atomic.Bool

	// Serialize user transitions and foreground checks. Neither lifecycle
	// hook waits on an operation, a local VPN query or a network call.
	ops        sync.Mutex
	mu         sync.Mutex
	closed     bool
	foreground context.Context
	suspend    context.CancelFunc
	listener   *network.SOCKS
	owner      string
	forward    context.Context
	stop       context.CancelFunc
	changed    chan struct{}

	checks    sync.WaitGroup
	closeOnce sync.Once
	closeErr  error
}

// New does not connect or bind a port. localBusy must report true for active,
// pending or unknown VPN/TUN state. A missing callback also prevents forwarding.
func New(dir string, secrets store.Secrets, localBusy func() bool, notify func(device.Notification), retire func(uint64)) (*Controller, error) {
	service, err := device.New(device.Options{Dir: dir, Secrets: secrets, Hostname: "nelan-mobile",
		Notify: notify, RetireNotification: retire})
	if err != nil {
		return nil, err
	}
	return newController(service, localBusy), nil
}

func newController(service terminal, localBusy func() bool) *Controller {
	if localBusy == nil {
		localBusy = func() bool { return true }
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Controller{service: service, localBusy: localBusy, foreground: ctx, suspend: cancel, changed: make(chan struct{})}
}

// Remote includes setup, suspended, offline and teardown. The local VPN must
// publish its own busy flag before checking Remote, mirroring useRemote.
func (c *Controller) Remote() bool { return c.remote.Load() }

// Selection only exposes the identity of the current exit and its revision.
// A pending notification must never unlock a different session.
func (c *Controller) Selection() device.ExitSelection {
	return c.service.Snapshot().Selection()
}

func (c *Controller) Subscribe() (<-chan struct{}, func()) { return c.service.Subscribe() }

type entryState struct {
	address, owner             string
	active, background, closed bool
}

func (c *Controller) entry() (entryState, <-chan struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := entryState{owner: c.owner, active: c.forward != nil, background: c.foreground.Err() != nil, closed: c.closed}
	if c.listener != nil {
		s.address = c.listener.Addr().String()
	}
	return s, c.changed
}

func (c *Controller) changedLocked() {
	close(c.changed)
	c.changed = make(chan struct{})
}

// Background interrupts existing streams and pending actions. Keep the same
// port reserved and rejecting CONNECT requests, even across page changes.
func (c *Controller) Background() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.foreground.Err() == nil {
		c.suspend()
		c.pauseLocked()
		c.changedLocked()
	}
}

// Foreground revalidates an existing selection before allowing any new stream.
// It never enables a network, selects a host or starts a new listener.
func (c *Controller) Foreground() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.foreground.Err() == nil {
		return
	}
	c.foreground, c.suspend = context.WithCancel(context.Background())
	c.changedLocked()
	if c.listener != nil {
		ctx := c.foreground
		c.checks.Go(func() {
			c.ops.Lock()
			defer c.ops.Unlock()
			if c.Remote() && c.service.Snapshot().Enabled {
				_ = c.checkLocked(ctx, nil)
			}
		})
	}
}

// operation stops page work both on unmount and on loss of the foreground.
func (c *Controller) operation(parent context.Context) (context.Context, context.CancelFunc) {
	c.mu.Lock()
	fg := c.foreground
	c.mu.Unlock()
	ctx, cancel := context.WithCancel(fg)
	stop := context.AfterFunc(parent, cancel)
	if parent.Err() != nil {
		cancel()
	}
	return ctx, func() { stop(); cancel() }
}

func (c *Controller) setEnabled(ctx context.Context, on bool) error {
	c.ops.Lock()
	defer c.ops.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if on && c.Remote() && c.localBusy() {
		return errLocal
	}
	if err := c.service.SetEnabled(on); err != nil {
		return err
	}
	// After an explicit re-enable the service keeps its old selection
	// blocked until its own authenticated check succeeds.
	if on && c.Remote() {
		c.resume(ctx)
	}
	return nil
}

func (c *Controller) check(ctx context.Context) error {
	c.ops.Lock()
	defer c.ops.Unlock()
	return c.checkLocked(ctx, nil)
}

func (c *Controller) checkExit(ctx context.Context, expected device.ExitSelection) error {
	c.ops.Lock()
	defer c.ops.Unlock()
	return c.checkLocked(ctx, &expected)
}

func (c *Controller) checkLocked(ctx context.Context, expected *device.ExitSelection) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.Remote() && c.localBusy() {
		c.pause(nil)
		return errLocal
	}
	var err error
	if expected == nil {
		err = c.service.Check(ctx)
	} else {
		err = c.service.CheckExit(ctx, *expected)
		if errors.Is(err, device.ErrExitChanged) {
			return err
		}
	}
	if c.Remote() {
		// Even on failure the service may later restore its blocked mode.
		// Open our foreground gate only after it has recorded that decision.
		st := c.service.Snapshot()
		if st.Enabled && st.Mode == device.Remote && (err == nil || st.Blocked) {
			if c.localBusy() {
				c.pause(nil)
				return errLocal
			}
			c.resume(ctx)
		}
	}
	return err
}

func (c *Controller) useRemote(ctx context.Context, owner, id string) error {
	c.ops.Lock()
	defer c.ops.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	// Reserve first. A simultaneous local start either sees this flag or
	// has already published its own busy state when we read it.
	previous := c.remote.Swap(true)
	err := c.selectHost(ctx, owner, id)
	if err != nil {
		c.remote.Store(previous)
	}
	return err
}

func (c *Controller) selectHost(ctx context.Context, owner, id string) error {
	entry, _ := c.entry()
	if entry.background || entry.owner != "" && entry.owner != owner {
		return errChanged
	}
	if c.localBusy() {
		return errLocal
	}
	st := c.service.Snapshot()
	peer, ok := st.Peer(id)
	if !ok || !peer.Online || !st.Self.Online || owner == "" || st.Self.ID != owner {
		return errChanged
	}
	// UseRemote verifies fresh grants even when switching an existing entry.
	err := c.service.UseRemote(ctx, id, func(ctx context.Context, remote bool) error {
		if !remote || c.service.Snapshot().Self.ID != owner {
			return errChanged
		}
		if c.localBusy() {
			return errLocal
		}
		s, err := network.ListenSOCKS("127.0.0.1:0", c.dial)
		if err != nil {
			return device.ErrTakeover
		}
		c.mu.Lock()
		if c.foreground.Err() != nil || ctx.Err() != nil || c.listener != nil {
			c.mu.Unlock()
			_ = s.Close()
			return device.ErrTakeover
		}
		c.listener, c.owner = s, owner
		c.mu.Unlock()
		return nil
	})
	if err == nil {
		c.resume(ctx)
	}
	return err
}

func (c *Controller) direct(ctx context.Context, expected device.ExitSelection) error {
	c.ops.Lock()
	defer c.ops.Unlock()
	if expected.PeerID == "" || expected.Revision == 0 || c.service.Snapshot().Selection() != expected {
		return errChanged
	}
	// The exit can recover between the UI check and entry release. Let
	// the service compare the revision under its own transition lock too.
	err := c.service.ConfirmDirectFor(ctx, expected, func(_ context.Context, remote bool) error {
		if remote {
			return device.ErrTakeover
		}
		return c.release()
	})
	if err == nil {
		c.remote.Store(false)
	}
	return err
}

func (c *Controller) release() error {
	c.mu.Lock()
	s := c.listener
	c.listener, c.owner = nil, ""
	c.pauseLocked()
	c.changedLocked()
	c.mu.Unlock()
	if s != nil {
		return s.Close()
	}
	return nil
}

func (c *Controller) pauseLocked() {
	if c.stop != nil {
		c.stop()
		c.forward, c.stop = nil, nil
	}
}

func (c *Controller) pause(life context.Context) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if life != nil && life != c.forward {
		return
	}
	c.pauseLocked()
	c.changedLocked()
}

func (c *Controller) resume(ctx context.Context) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ctx.Err() == nil && c.foreground.Err() == nil && c.listener != nil && c.forward == nil {
		c.forward, c.stop = context.WithCancel(c.foreground)
		life := c.forward
		c.checks.Go(func() { c.guardLocal(life) })
		c.changedLocked()
	}
}

// A long-lived stream might never cause another dial. Observe the service's
// existing status updates even off-page, without starting a timer or issuing
// probes. An old observer cannot suspend a newer foreground session.
func (c *Controller) guardLocal(life context.Context) {
	events, unsubscribe := c.service.Subscribe()
	defer unsubscribe()
	for {
		select {
		case <-life.Done():
			return
		case _, ok := <-events:
			if !ok || life.Err() != nil {
				return
			}
			if c.localBusy() {
				c.pause(life)
				return
			}
		}
	}
}

func (c *Controller) dial(ctx context.Context, network, address string) (net.Conn, error) {
	c.mu.Lock()
	life, owner := c.forward, c.owner
	c.mu.Unlock()
	if life == nil || life.Err() != nil {
		return nil, device.ErrBlocked
	}
	if c.localBusy() {
		c.pause(life)
		return nil, device.ErrBlocked
	}
	if c.service.Snapshot().Self.ID != owner {
		return nil, device.ErrBlocked
	}
	request, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(life, cancel)
	conn, err := c.service.DialContext(request, network, address)
	stop()
	cancel()
	if err != nil {
		return nil, err
	}
	if c.localBusy() {
		c.pause(life)
	}
	if ctx.Err() != nil || life.Err() != nil {
		_ = conn.Close()
		return nil, device.ErrBlocked
	}
	return &stream{Conn: conn, detach: context.AfterFunc(life, func() { _ = conn.Close() })}, nil
}

// Preserve half-close through network.Relay and release the cancellation
// callback as each individual stream ends.
type stream struct {
	net.Conn
	detach func() bool
}

func (s *stream) Close() error {
	s.detach()
	return s.Conn.Close()
}

func (s *stream) CloseWrite() error {
	if w, ok := s.Conn.(interface{ CloseWrite() error }); ok {
		return w.CloseWrite()
	}
	return s.Close()
}

// Close is safe to call concurrently. Shutdown is never a direct-mode choice.
func (c *Controller) Close() error {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.suspend()
		c.mu.Unlock()
		c.ops.Lock()
		c.closeErr = errors.Join(c.release(), c.service.Close())
		c.remote.Store(false)
		c.ops.Unlock()
		c.checks.Wait()
	})
	return c.closeErr
}
