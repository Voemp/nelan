package device

import (
	"context"
	"errors"
	"net"
	"slices"
	"sync"
	"time"

	"nelan/internal/mihomo"
	"nelan/internal/network"
	"nelan/internal/store"
)

var (
	ErrOffline     = errors.New("组网设备离线")
	ErrUnavailable = errors.New("远程出口或代理服务不可用")
	ErrDenied      = errors.New("此设备未获授权")
	ErrProtected   = errors.New("安全接入未授权或资源不可用")
	ErrBlocked     = errors.New("已暂停经远程出口转发的流量")
	ErrTarget      = errors.New("目标无效或远程主机未能建立连接")
	ErrTakeover    = errors.New("本机接管方式不可用")
)

// Options describes the local host's services. The terminal needs only Dir
// and Secrets. All callbacks may be called from background goroutines.
type Options struct {
	Dir      string // application directory, normally NELAN_CONFIG_DIR
	Secrets  store.Secrets
	Hostname string

	// DialContext must go through the local policy engine, preserving names.
	// Ready checks the actual proxy service, independently of Tailscale.
	// IsProtected must cover protected names and addresses even while the
	// provider is down. Sharing requires all three, with no direct fallback.
	DialContext network.Dial
	Ready       func(context.Context) bool
	IsProtected func(address string) bool

	// MihomoSnapshot must read the live local core, never a cached history.
	// For correlation DialContext must preserve both loopback TCP endpoints
	// of the SOCKS5 connection. Missing observations do not imply a route.
	MihomoSnapshot func(context.Context) (mihomo.Snapshot, error)

	// DialPeer receives the authenticated terminal ID for protected targets.
	// DialProtected is used only when DialPeer is absent, never on failure.
	// Both must recheck availability. Call InvalidateAccess when the
	// provider's approved resources change.
	DialPeer      func(ctx context.Context, peerID, network, address string) (net.Conn, error)
	DialProtected network.Dial
	SecureReady   func() bool

	// Export only the selected YAML or sanitized diagnostic result. Device
	// grants, login state and other local settings never enter the protocol.
	Config      func(context.Context) ([]byte, error)
	Diagnostics func(context.Context) ([]byte, error)
	Notify      func(Notification)
}

type Notification struct {
	PeerID, Title, Body string
	// Both actions open the handling panel. Direct still needs confirmation.
	Actions [2]string
}

type Mode string

const (
	Independent Mode = ""
	Remote      Mode = "remote"
	Direct      Mode = "direct"
)

type Peer struct {
	Node
	Permissions Permissions
	Connections int
	Secure      int // subset of Connections
}

// Exit describes only what the authenticated host advertises to this caller.
type Exit struct {
	Node
	Permissions Permissions
	Sharing     bool
	Ready       bool
	SecureReady bool
	Latency     time.Duration // service round trip, not an Internet measurement
}

type Snapshot struct {
	Enabled, LoginRequired, ApprovalRequired bool
	Self                                     Node
	Peers                                    []Peer
	Sharing, HostReady, SecureReady          bool
	Mode                                     Mode
	Exit                                     Exit
	Blocked, Recovered                       bool
	Reason                                   string
}

func (st Snapshot) Peer(id string) (Peer, bool) {
	for _, p := range st.Peers {
		if p.ID == id {
			return p, true
		}
	}
	return Peer{}, false
}

type session struct {
	mesh
	listener net.Listener
	ctx      context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	check    sync.Mutex
}

// Service owns a single tsnet session. The mode outlives a session so that
// turning off networking never releases an existing terminal takeover.
type Service struct {
	opts Options
	open func(string, string, store.Secrets) (mesh, error)

	control sync.Mutex // serialize user actions, including system transitions
	mu      sync.Mutex
	closed  bool
	live    *session
	state   Snapshot
	login   string
	grants  grantFile
	flows   map[*flow]struct{}
	watches map[chan struct{}]struct{}

	// Canceling this lifetime tears down established and pending terminal
	// streams. A stale probe or dial must never affect a newer lifetime.
	forward context.Context
	stop    context.CancelFunc
}

// New does not start a network, log in or change system settings.
func New(opts Options) (*Service, error) {
	if opts.Dir == "" {
		return nil, errors.New("请指定设备配置目录")
	}
	grants, err := loadGrants(opts.Dir)
	if err != nil {
		return nil, err
	}
	return &Service{
		opts: opts, open: openTailnet, grants: grants,
		flows: make(map[*flow]struct{}), watches: make(map[chan struct{}]struct{}),
	}, nil
}

func (s *Service) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.state
	st.Peers = slices.Clone(st.Peers)
	type counts struct{ all, secure int }
	active := make(map[string]counts)
	for f := range s.flows {
		if f.connected {
			n := active[f.peer]
			n.all++
			if f.secure {
				n.secure++
			}
			active[f.peer] = n
		}
	}
	for i := range st.Peers {
		p := &st.Peers[i]
		p.Permissions = s.grants.forPeer(st.Self.ID, p.ID)
		n := active[p.ID]
		p.Connections, p.Secure = n.all, n.secure
	}
	return st
}

// LoginURL is kept out of general status snapshots and diagnostics.
func (s *Service) LoginURL() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.login
}

// Subscribe coalesces changes. Call Snapshot after receiving a signal.
func (s *Service) Subscribe() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	s.mu.Lock()
	if s.closed {
		close(ch)
	} else {
		s.watches[ch] = struct{}{}
		ch <- struct{}{}
	}
	s.mu.Unlock()
	return ch, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, ok := s.watches[ch]; ok {
			delete(s.watches, ch)
			close(ch)
		}
	}
}

func (s *Service) changedLocked() {
	for ch := range s.watches {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (s *Service) SetEnabled(on bool) error {
	s.control.Lock()
	defer s.control.Unlock()
	s.mu.Lock()
	closed, enabled := s.closed, s.live != nil
	s.mu.Unlock()
	if closed {
		return net.ErrClosed
	}
	if enabled == on {
		return nil
	}
	if !on {
		return s.shutdown(false)
	}
	m, err := s.open(s.opts.Dir, s.opts.Hostname, s.opts.Secrets)
	if err != nil {
		return err
	}
	ln, err := m.listen()
	if err != nil {
		_ = m.Close()
		return errors.New("无法在组网内监听设备服务")
	}
	ctx, cancel := context.WithCancel(context.Background())
	live := &session{mesh: m, listener: ln, ctx: ctx, cancel: cancel}
	s.mu.Lock()
	s.live = live
	s.state.Enabled = true
	s.changedLocked()
	s.mu.Unlock()
	live.wg.Go(func() { s.serve(live) })
	live.wg.Go(func() {
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		for {
			_ = s.Check(ctx)
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	})
	return nil
}

func (s *Service) Close() error {
	s.control.Lock()
	defer s.control.Unlock()
	return s.shutdown(true)
}

func (s *Service) shutdown(final bool) error {
	s.mu.Lock()
	live := s.live
	s.live = nil
	s.closed = final
	s.login = ""
	s.state.Enabled, s.state.Sharing = false, false
	s.state.LoginRequired, s.state.ApprovalRequired = false, false
	s.state.Self, s.state.Peers = Node{}, nil
	s.state.HostReady, s.state.SecureReady = false, false
	if final {
		s.stopLocked()
		for ch := range s.watches {
			close(ch)
			delete(s.watches, ch)
		}
	} else if s.state.Mode == Remote {
		s.pauseLocked(Exit{Node: s.state.Exit.Node}, ErrOffline)
	}
	s.changedLocked()
	s.mu.Unlock()
	if live == nil {
		return nil
	}
	live.cancel()
	_ = live.listener.Close()
	live.wg.Wait()
	return live.Close()
}

func (s *Service) hostReady(ctx context.Context) bool {
	return s.opts.DialContext != nil && s.opts.IsProtected != nil && s.opts.Ready != nil && s.opts.Ready(ctx)
}

func (s *Service) secureReady() bool {
	return (s.opts.DialPeer != nil || s.opts.DialProtected != nil) && s.opts.SecureReady != nil && s.opts.SecureReady()
}

// Check refreshes the local network and, when already in terminal mode,
// verifies the selected host's service and current grant.
func (s *Service) Check(caller context.Context) error {
	s.mu.Lock()
	live := s.live
	s.mu.Unlock()
	if live == nil {
		return ErrOffline
	}
	live.check.Lock()
	defer live.check.Unlock()
	// A manual check belongs to its page. Unmounting the page is not
	// evidence of an outage. The independent service timeout still blocks.
	if err := caller.Err(); err != nil {
		return err
	}
	ctx, cancel := bounded(caller, live.ctx, 5*time.Second)
	defer cancel()
	state, err := live.status(ctx)
	if err != nil {
		state = meshState{}
	}
	ready := state.self.Online && s.hostReady(ctx)
	secure := ready && s.secureReady()
	if err := caller.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	if s.live != live {
		s.mu.Unlock()
		return ErrOffline
	}
	st := &s.state
	s.login = state.loginURL
	st.LoginRequired = state.state == "NeedsLogin"
	st.ApprovalRequired = state.state == "NeedsMachineAuth"
	if st.Self.ID != "" && state.self.ID != "" && st.Self.ID != state.self.ID {
		st.Sharing = false
	}
	st.Self, st.HostReady, st.SecureReady = state.self, ready, secure
	st.Peers = make([]Peer, len(state.peers))
	for i, p := range state.peers {
		st.Peers[i].Node = p
	}
	s.revokeLocked()
	remote, peer, previous := st.Mode == Remote, st.Exit.Node, s.forward
	s.changedLocked()
	s.mu.Unlock()
	if !remote {
		if !state.self.Online {
			return ErrOffline
		}
		return nil
	}
	exit, err := s.Probe(ctx, peer.ID)
	if err := caller.Err(); err != nil {
		return err
	}
	if exit.ID == "" {
		peer.Online = false
		exit.Node = peer
	}
	if err == nil {
		err = exit.usable()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.live == live && st.Mode == Remote && st.Exit.ID == peer.ID && s.forward == previous {
		if err != nil {
			s.pauseLocked(exit, err)
		} else {
			s.resumeLocked(exit)
		}
		s.changedLocked()
	}
	return err
}

// bounded combines the caller deadline with a service or stream lifetime.
func bounded(ctx, lifetime context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	stop := context.AfterFunc(lifetime, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}
