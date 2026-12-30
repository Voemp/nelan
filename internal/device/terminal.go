package device

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"nelan/internal/network"
)

// Takeover installs (true) or releases (false) the application's local
// capture. The caller owns system changes and rollback. Return nil only when
// the requested state has been applied, otherwise leave the old state intact.
type Takeover func(ctx context.Context, remote bool) error

func (e Exit) usable() error {
	switch {
	case !e.Online:
		return ErrOffline
	case !e.Permissions.Exit:
		return ErrDenied
	case !e.Sharing || !e.Ready:
		return ErrUnavailable
	}
	return nil
}

// Probe checks only this terminal's rights. It changes neither selection nor
// local capture and never downloads configuration or diagnostics.
func (s *Service) Probe(ctx context.Context, id string) (Exit, error) {
	exit, _, err := s.probe(ctx, id, nil)
	return exit, err
}

func (s *Service) probe(ctx context.Context, id string, ids []string) (Exit, []Evidence, error) {
	start := time.Now()
	res, err := s.exchange(ctx, id, opInspect, "", ids...)
	sessions := err == nil
	if errors.Is(err, ErrDenied) {
		// Older hosts deny unknown operations. Probe the original read-only
		// status endpoint, never retry a denied CONNECT through another path.
		res, err = s.exchange(ctx, id, opStatus, "")
	}
	if err != nil {
		return Exit{Node: res.node}, nil, err
	}
	var rows []Evidence
	if len(res.data) != 0 && (decodeJSON(res.data, &rows) != nil || len(rows) > len(ids)) {
		return Exit{Node: res.node}, nil, ErrUnavailable
	}
	return Exit{Node: res.node, Permissions: res.Permissions, Sharing: res.Sharing, Ready: res.Ready,
		SecureReady: res.SecureReady, Latency: time.Since(start), Sessions: sessions, Details: res.Details}, rows, nil
}

// UseRemote selects an authenticated, available and authorized host. When
// switching hosts the installed local entry stays in place.
func (s *Service) UseRemote(ctx context.Context, id string, apply Takeover) error {
	s.control.Lock()
	defer s.control.Unlock()
	exit, err := s.Probe(ctx, id)
	if err != nil {
		return err
	}
	if err := exit.usable(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	installed := s.state.Mode == Remote
	s.mu.Unlock()
	if !installed {
		if apply == nil {
			return ErrTakeover
		}
		if err := apply(ctx, true); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.retireOutageLocked()
	s.stopLocked()
	s.state.ExitRevision++
	s.state.Mode, s.state.Blocked, s.state.Recovered = Remote, false, false
	if p, ok := s.state.Peer(id); !ok || !p.Online || !s.state.Self.Online {
		s.pauseLocked(exit, ErrOffline)
	} else {
		s.resumeLocked(exit)
	}
	s.changedLocked()
	return nil
}

// ConfirmDirect is an explicit user decision. Do not call it from a timer,
// notification handler, shutdown or automatic recovery path.
func (s *Service) ConfirmDirect(ctx context.Context, apply Takeover) error {
	return s.confirmDirect(ctx, nil, apply)
}

// ConfirmDirectFor releases capture only for the exit state the user saw
// in the confirmation dialog. A notification alone is never a confirmation.
func (s *Service) ConfirmDirectFor(ctx context.Context, expected ExitSelection, apply Takeover) error {
	if expected.PeerID == "" || expected.Revision == 0 {
		return ErrExitChanged
	}
	return s.confirmDirect(ctx, &expected, apply)
}

func (s *Service) confirmDirect(ctx context.Context, expected *ExitSelection, apply Takeover) error {
	s.control.Lock()
	defer s.control.Unlock()
	// Only a check can resume a blocked exit. Serialize that transition
	// with release, without holding mu across the system callback.
	if expected != nil && expected.Blocked {
		s.mu.Lock()
		live := s.live
		s.mu.Unlock()
		if live != nil {
			live.check.Lock()
			defer live.check.Unlock()
		}
	}
	s.mu.Lock()
	if expected != nil && s.state.Selection() != *expected {
		s.mu.Unlock()
		return ErrExitChanged
	}
	installed := s.state.Mode == Remote && !s.closed
	s.mu.Unlock()
	if !installed || apply == nil {
		return ErrTakeover
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := apply(ctx, false); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.retireOutageLocked()
	s.stopLocked()
	s.state.Mode, s.state.Blocked, s.state.Recovered = Direct, false, false
	s.state.Exit, s.state.Reason = Exit{}, ""
	s.changedLocked()
	return nil
}

func (s *Service) stopLocked() {
	s.forwarded = nil
	if s.stop != nil {
		s.stop()
		s.stop, s.forward = nil, nil
	}
}

func (s *Service) pauseLocked(exit Exit, err error) {
	s.stopLocked()
	st := &s.state
	st.Exit, st.Reason, st.Recovered = exit, err.Error(), false
	if st.Blocked {
		return
	}
	st.Blocked = true
	st.ExitRevision++
	if notify := s.opts.Notify; notify != nil {
		go notify(Notification{
			ExitSelection: st.Selection(), Title: "家中主机 A 暂时不可用",
			Body:    "已暂停经 A 转发的流量。恢复连接后将自动继续。",
			Actions: [2]string{"检查 A 状态", "切换到本地直连"},
		})
	}
}

// Retire only after a successful transition. A host becoming visible again
// without restoring its grant must leave the warning in place.
func (s *Service) retireOutageLocked() {
	if retire := s.opts.RetireNotification; retire != nil && s.state.Blocked && s.state.Mode == Remote {
		go retire(s.state.ExitRevision)
	}
}

func (s *Service) resumeLocked(exit Exit) {
	st := &s.state
	if st.Blocked {
		s.retireOutageLocked()
		st.ExitRevision++
		st.Recovered = true
	}
	st.Exit, st.Blocked, st.Reason = exit, false, ""
	if s.forward == nil {
		s.forward, s.stop = context.WithCancel(s.live.ctx)
	}
}

// DialContext is a fail-closed TCP entry point for the terminal. Even after
// ConfirmDirect it never dials a destination locally. Local networking is
// restored by the caller releasing capture, not by a dialer fallback.
func (s *Service) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, ErrTarget
	}
	addr, err := canonicalTarget(address)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	live, lifetime, id, owner := s.live, s.forward, s.state.Exit.ID, s.state.Self.ID
	op := opConnect
	if s.state.Exit.Sessions {
		op = opSession
	}
	s.mu.Unlock()
	if lifetime == nil {
		return nil, ErrBlocked
	}
	dialCtx, cancel := bounded(ctx, lifetime, handshakeLimit)
	defer cancel()
	res, err := s.exchange(dialCtx, id, op, addr)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// A refusal by the destination or a missing secure grant is not
		// evidence of an outage of the ordinary Internet exit.
		if !errors.Is(err, ErrTarget) && !errors.Is(err, ErrProtected) {
			s.mu.Lock()
			if lifetime == s.forward {
				s.pauseLocked(Exit{Node: s.state.Exit.Node}, err)
				s.changedLocked()
			}
			s.mu.Unlock()
		}
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if lifetime != s.forward || lifetime.Err() != nil || ctx.Err() != nil || s.live != live || owner != s.state.Self.ID {
		_ = res.conn.Close()
		return nil, ErrBlocked
	}
	stop := context.AfterFunc(lifetime, func() { _ = res.conn.Close() })
	c := &stream{Conn: res.conn, finish: func() { stop() }}
	if op == opSession {
		r := &record{Evidence: Evidence{SessionID: res.SessionID, HostID: id, TerminalID: owner,
			Network: "tcp", Target: addr}}
		if res.Secure {
			r.Outcome = HostSecure
		}
		for _, other := range s.forwarded {
			if other.SessionID == r.SessionID {
				_ = c.Close()
				return nil, ErrIdentity
			}
		}
		s.forwarded = remember(s.forwarded, r)
		c.observe = func(n int) { s.count(live, r, false, n) }
		c.finish = func() {
			stop()
			s.mu.Lock()
			r.Closed = true
			s.changedLocked()
			s.mu.Unlock()
			signal(live.refresh)
		}
		s.changedLocked()
		signal(live.refresh)
	}
	return c, nil
}

// ListenSOCKS binds only a loopback SOCKS5 TCP entry. The caller owns Close
// and should keep it alive while the exit is blocked, including when offline.
func (s *Service) ListenSOCKS(address string) (*network.SOCKS, error) {
	return network.ListenSOCKS(address, s.DialContext)
}

// Wrap the two ends only after their respective handshakes. Count actual
// reads, propagate half-closes, and retire a stream before closing its socket.
type stream struct {
	net.Conn
	once    sync.Once
	observe func(int)
	finish  func()
}

func (c *stream) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if c.observe != nil {
		c.observe(n)
	}
	return n, err
}

func (c *stream) Close() error {
	if c.finish != nil {
		c.once.Do(c.finish)
	}
	return c.Conn.Close()
}

func (c *stream) CloseWrite() error {
	if half, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return c.Close()
}

// DownloadConfig returns bytes for a local review. Nothing is saved, merged
// or applied here.
func (s *Service) DownloadConfig(ctx context.Context, id string) ([]byte, error) {
	res, err := s.exchange(ctx, id, opConfig, "")
	return res.data, err
}

func (s *Service) Diagnostics(ctx context.Context, id string) ([]byte, error) {
	res, err := s.exchange(ctx, id, opDiagnostics, "")
	return res.data, err
}

type response struct {
	reply
	node Node
	conn net.Conn
	data []byte
}

func (s *Service) exchange(ctx context.Context, id, op, address string, ids ...string) (response, error) {
	s.mu.Lock()
	live, online := s.live, s.state.Self.Online
	peer, ok := s.state.Peer(id)
	s.mu.Unlock()
	res := response{node: peer.Node}
	if live == nil || !online || !ok || !peer.Online {
		return res, ErrOffline
	}
	ctx, cancel := bounded(ctx, live.ctx, handshakeLimit)
	defer cancel()
	c, err := live.dial(ctx, peer.Node)
	if err != nil {
		if errors.Is(err, ErrIdentity) {
			return res, ErrIdentity
		}
		return res, ErrUnavailable
	}
	defer func() {
		if res.conn == nil {
			_ = c.Close()
		}
	}()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	req := request{Version: protocolVersion, Op: op, Address: address, Sessions: ids}
	if c.SetDeadline(deadline) != nil || writeFrame(c, req) != nil || readFrame(c, &res.reply) != nil {
		return res, ErrUnavailable
	}
	if err := res.result(); err != nil {
		return res, err
	}
	if op == opInspect && res.Size == 0 {
		return res, nil
	}
	if limit := payloadLimit(op); limit != 0 {
		if res.Size <= 0 || res.Size > limit {
			return res, ErrUnavailable
		}
		data := make([]byte, res.Size)
		if _, err := io.ReadFull(c, data); err != nil || ctx.Err() != nil {
			return res, ErrUnavailable
		}
		res.data = data
	} else if res.Size != 0 {
		return res, ErrUnavailable
	} else if op == opConnect || op == opSession {
		if op == opSession && !sessionID.MatchString(res.SessionID) {
			return res, ErrIdentity
		}
		if !stop() || ctx.Err() != nil || c.SetDeadline(time.Time{}) != nil {
			return res, ErrUnavailable
		}
		res.conn = c
	}
	return res, nil
}
