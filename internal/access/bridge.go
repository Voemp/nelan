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
// Guarding means the old YAML still references a deny-only listener.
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
			listen := func(port int) (*network.SOCKS, error) {
				return network.ListenSOCKS(net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), b.DialContext)
			}
			listener, err := listen(b.approvedPort)
			if err != nil && b.approvedPort != 0 {
				// Never use a different process's socket. A replacement
				// port needs a new draft and approval before any forwarding.
				listener, err = listen(0)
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
	if b.service == nil {
		return draft, ErrUnavailable
	}
	p, err := compile(b.service.AccessScope(), guardUnion(approved, d.policy), uninstall)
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

func (b *Bridge) check(raw []byte, commit bool) error {
	d, err := readDocument(raw)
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
	if d.port != 0 {
		if !b.enabled {
			return ErrDisabled
		}
		if d.port != b.portLocked() {
			return ErrPort
		}
	}
	if d.port == b.approvedPort && slices.Equal(d.policy, b.approved) {
		if commit {
			b.restored = true
		}
		return nil
	}
	if b.service == nil {
		return ErrUnavailable
	}
	scope := b.service.AccessScope()
	seed := guardUnion(b.approved, d.policy)
	expected, err := compile(scope, seed, !b.enabled)
	if err != nil {
		return err
	}
	if !slices.Equal(d.policy, expected) && b.enabled && d.port == 0 {
		expected, err = compile(scope, seed, true)
		if err != nil {
			return err
		}
	}
	if !slices.Equal(expected, d.policy) {
		return ErrStale
	}
	if !commit {
		return nil
	}
	b.approved, b.approvedPort, b.restored = d.policy, d.port, true
	b.revision++
	listener := b.detachUnusedLocked()
	b.mu.Unlock()
	b.Refresh()
	if listener != nil {
		err = listener.Close()
	}
	b.mu.Lock()
	return err
}
