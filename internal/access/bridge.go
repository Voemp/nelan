package access

import (
	"errors"
	"net"
	"slices"
	"strconv"
	"sync"

	"nelan/internal/app"
	"nelan/internal/network"
)

var (
	ErrDisabled    = errors.New("安全接入插件未启用")
	ErrPort        = errors.New("安全接入端口与配置不一致，请确认修正后的本机出口")
	ErrUnavailable = errors.New("安全接入服务不可用")
)

// Bridge owns an independent loopback listener. The controller owns the
// Service, the active YAML, user confirmation and Mihomo's apply/rollback.
type Bridge struct {
	service                   *app.Service
	mu                        sync.Mutex
	enabled, closed, restored bool
	listener                  *network.SOCKS
	approved                  policy
	approvedPort              int
	authorizer                func(string) bool
	revision                  uint64
	flows                     map[*accessConn]struct{}
	lastDenied                string
	stop                      chan struct{}
	watcher                   sync.WaitGroup
}

// Status reports configured rules, not a count of currently online apps.
// Guarding means the listener is currently denying all requests.
type Status struct {
	Enabled, Guarding          bool
	Address                    string
	Forwarded, Blocked, Active int
	LastDenied                 string
}

func New(service *app.Service) *Bridge {
	return &Bridge{service: service, flows: make(map[*accessConn]struct{})}
}

func (b *Bridge) portLocked() int {
	if b.listener == nil {
		return 0
	}
	return b.listener.Addr().(*net.TCPAddr).Port
}

func (b *Bridge) listen(port int) (*network.SOCKS, error) {
	return network.ListenSOCKS(net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), b.DialContext)
}

func (b *Bridge) Status() Status {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := Status{Enabled: b.enabled, LastDenied: b.lastDenied}
	if b.listener != nil {
		s.Address = b.listener.Addr().String()
		s.Guarding = !b.enabled || b.portLocked() != b.approvedPort
	}
	s.Forwarded, s.Blocked = b.approved.counts()
	for c := range b.flows {
		if c.Conn != nil {
			s.Active++
		}
	}
	return s
}

// Restore reads only a previously confirmed, trusted configuration at
// startup. Never call this with a draft or an import. No socket is opened.
func (b *Bridge) Restore(active []byte) error {
	d, err := readDocument(active)
	if err != nil {
		return err
	}
	if err := d.check(); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return net.ErrClosed
	}
	if b.restored || b.enabled || b.listener != nil {
		return ErrStale
	}
	b.approved, b.approvedPort, b.restored = d.policy, d.port, true
	return nil
}

// SetEnabled never starts a login or touches the ordinary SOCKS manager.
// On disable revoke sessions at the bridge immediately. Hold the old socket
// as a deny-only guard until the controller has applied the uninstall draft.
func (b *Bridge) SetEnabled(enabled bool) error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return net.ErrClosed
	}
	if b.enabled == enabled {
		b.mu.Unlock()
		return nil
	}
	if enabled {
		if b.service == nil {
			b.mu.Unlock()
			return ErrUnavailable
		}
		if b.listener == nil {
			listener, err := b.listen(b.approvedPort)
			if err != nil && b.approvedPort != 0 {
				// Never use a different process's socket. A replacement
				// port needs a new draft and approval before any forwarding.
				listener, err = b.listen(0)
			}
			if err != nil {
				b.mu.Unlock()
				return err
			}
			b.listener = listener
		}
		if b.stop == nil {
			changes, unsubscribe := b.service.Subscribe()
			stop := make(chan struct{})
			b.stop = stop
			revision := b.service.AccessRevision()
			b.watcher.Go(func() {
				defer unsubscribe()
				for {
					select {
					case <-stop:
						return
					case <-changes:
						if next := b.service.AccessRevision(); next != revision {
							revision = next
							b.Refresh()
						}
					}
				}
			})
		}
	}
	b.enabled = enabled
	b.revision++
	listener := b.detachUnusedLocked()
	var revoked []*accessConn
	if !enabled {
		revoked = b.connectionsLocked()
		if b.stop != nil {
			close(b.stop)
			b.stop = nil
		}
	}
	b.mu.Unlock()
	for _, c := range revoked {
		_ = c.Close()
	}
	if listener != nil {
		return listener.Close()
	}
	return nil
}

func (b *Bridge) detachUnusedLocked() *network.SOCKS {
	if b.enabled || b.approvedPort != 0 && b.approvedPort == b.portLocked() {
		return nil
	}
	old := b.listener
	b.listener = nil
	return old
}

// Close is called after stopping the local core, before closing Service.
func (b *Bridge) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed, b.enabled = true, false
	b.revision++
	listener := b.listener
	b.listener = nil
	live := b.connectionsLocked()
	if b.stop != nil {
		close(b.stop)
	}
	b.mu.Unlock()
	for _, c := range live {
		_ = c.Close()
	}
	var err error
	if listener != nil {
		err = listener.Close()
	}
	b.watcher.Wait()
	return err
}

// Candidate and Uninstall only return reviewable bytes. No edits to the
// running bridge are made by a preview, a cancelled review or Preflight.
func (b *Bridge) Candidate(base []byte) (Draft, error) {
	return b.draft(base, false)
}

func (b *Bridge) Uninstall(base []byte) (Draft, error) {
	return b.draft(base, true)
}

// Removing an existing proxy and keeping its guards does not require a
// working gateway service. Enabling the bridge still requires one.
func (b *Bridge) scope() app.AccessScope {
	if b.service == nil {
		return app.AccessScope{}
	}
	return b.service.AccessScope()
}

// An imported configuration may contain additional protected destinations.
// Preserve them as guards, without importing someone else's approval.
func guardUnion(approved, imported policy) policy {
	seed := slices.Clone(approved)
	seen := make(map[condition]bool, len(approved))
	for _, r := range approved {
		seen[r.match] = true
	}
	for _, r := range imported {
		if !seen[r.match] {
			seed = append(seed, rule{match: r.match})
		}
	}
	return seed
}

func (b *Bridge) draft(base []byte, uninstall bool) (Draft, error) {
	d, err := readDocument(base)
	if err != nil {
		if d != nil {
			return Draft{References: d.refs}, err
		}
		return Draft{}, err
	}
	b.mu.Lock()
	enabled, closed, approved, port := b.enabled, b.closed, b.approved, b.portLocked()
	b.mu.Unlock()
	draft := Draft{References: d.refs}
	if closed {
		return draft, net.ErrClosed
	}
	if !uninstall && !enabled {
		return draft, ErrDisabled
	}
	if uninstall && len(approved) == 0 && len(d.policy) == 0 && len(d.refs) == 0 {
		// A gateway may already be online when its first review is
		// cancelled. There is no installed policy to remove in that case.
		return d.render(base, nil, 0, true)
	}
	p, err := compile(b.scope(), guardUnion(approved, d.policy), uninstall)
	if err != nil {
		return draft, err
	}
	return d.render(base, p, port, uninstall)
}

// Preflight must run before every core start/reload, including unrelated
// edits and rollbacks. The caller checks the document's base version too.
func (b *Bridge) Preflight(next []byte) error {
	return b.check(next, false)
}

// Applied commits the reviewed scope only after a successful core apply.
// If the scope changed during apply, the caller must roll the core back.
func (b *Bridge) Applied(active []byte) error {
	return b.check(active, true)
}

// Checkpoint captures the trusted baseline before a serialized apply
// transaction. Invoke the returned function only to roll back that same
// transaction, e.g. if persistence fails after Applied. It is idempotent.
// Never restore device grants, login state or the plugin's enable switch.
func (b *Bridge) Checkpoint() func() error {
	b.mu.Lock()
	approved, port, restored := b.approved, b.approvedPort, b.restored
	b.mu.Unlock()
	return sync.OnceValue(func() error {
		b.mu.Lock()
		if b.closed {
			b.mu.Unlock()
			return net.ErrClosed
		}
		var old *network.SOCKS
		var err error
		if port != 0 && b.portLocked() != port {
			// An uninstall may have released the old reservation. Do not
			// start the previous core until its exact port is ours again.
			listener, listenErr := b.listen(port)
			if listenErr == nil {
				old, b.listener = b.listener, listener
			} else {
				// Revoke the failed transaction's grants even on a bind
				// failure. A mismatched port denies every new access dial.
				err = ErrPort
			}
		}
		b.approved, b.approvedPort, b.restored = approved, port, restored
		b.revision++
		unused := b.detachUnusedLocked()
		b.mu.Unlock()
		b.Refresh()
		if old != nil {
			err = errors.Join(err, old.Close())
		}
		if unused != nil {
			err = errors.Join(err, unused.Close())
		}
		return err
	})
}

func (b *Bridge) check(raw []byte, commit bool) error {
	d, err := readDocument(raw)
	if err != nil {
		return err
	}
	if err := d.check(); err != nil {
		return err
	}
	b.mu.Lock()
	err = b.checkLocked(d)
	if err != nil || !commit {
		b.mu.Unlock()
		return err
	}
	b.restored = true
	if d.port == b.approvedPort && slices.Equal(d.policy, b.approved) {
		b.mu.Unlock()
		return nil
	}
	b.approved, b.approvedPort = d.policy, d.port
	b.revision++
	listener := b.detachUnusedLocked()
	b.mu.Unlock()
	b.Refresh()
	if listener != nil {
		return listener.Close()
	}
	return nil
}

func (b *Bridge) checkLocked(d *document) error {
	if b.closed {
		return net.ErrClosed
	}
	if d.port != 0 {
		if !b.enabled {
			return ErrDisabled
		}
		if d.port != b.portLocked() {
			return ErrPort
		}
	}
	if d.port == b.approvedPort && slices.Equal(d.policy, b.approved) {
		return nil
	}
	seed := guardUnion(b.approved, d.policy)
	// A guard-only uninstall has neither an outbound nor any pins. Check
	// it directly, even while enabled and unable to compile a new grant.
	uninstall := !b.enabled || d.port == 0 && !slices.ContainsFunc(d.policy, func(r rule) bool { return r.pin })
	expected, err := compile(b.scope(), seed, uninstall)
	if err != nil {
		return err
	}
	if !slices.Equal(expected, d.policy) {
		return ErrStale
	}
	return nil
}
