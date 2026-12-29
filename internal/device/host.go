package device

import (
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"time"

	"nelan/internal/network"
)

type flow struct {
	peer, owner, op string
	secure          bool
	connected       bool
	details         bool
	record          *record
	target          net.Conn
	cancel          context.CancelFunc
}

func (s *Service) serve(live *session) {
	// A stalled or misbehaving tailnet peer must not allocate unbounded
	// goroutines and buffers before proving its identity and permissions.
	slots := make(chan struct{}, 256)
	for {
		client, err := live.listener.Accept()
		if err != nil {
			return
		}
		select {
		case slots <- struct{}{}:
			live.wg.Go(func() {
				defer func() { <-slots }()
				s.handle(live, client)
			})
		default:
			_ = client.Close()
		}
	}
}

func (s *Service) handle(live *session, client net.Conn) {
	defer client.Close()
	ctx, cancel := context.WithCancel(live.ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = client.Close() })
	defer stop()
	handshake, done := context.WithTimeout(ctx, handshakeLimit)
	defer done()
	deadline, _ := handshake.Deadline()
	if client.SetDeadline(deadline) != nil {
		return
	}
	id, err := live.identify(handshake, client.RemoteAddr())
	if err != nil || id == "" {
		return
	}
	var req request
	if readFrame(client, &req) != nil || req.Version != protocolVersion ||
		(req.Op != opConnect && req.Op != opSession && req.Address != "") ||
		(len(req.Sessions) != 0 && req.Op != opInspect) || len(req.Sessions) > recentLimit {
		return
	}
	f := &flow{peer: id, op: req.Op, cancel: cancel}
	switch req.Op {
	case opInspect:
		f.op = opStatus
		for _, key := range req.Sessions {
			if !sessionID.MatchString(key) {
				return
			}
		}
	case opConnect, opSession:
		f.op = opConnect
		req.Address, err = canonicalTarget(req.Address)
		if err != nil {
			reject(client, err)
			return
		}
	}
	s.mu.Lock()
	f.owner = s.state.Self.ID
	err = s.authorizeLocked(f)
	if s.live != live {
		err = ErrOffline
	}
	if err == nil {
		s.flows[f] = struct{}{}
	}
	s.mu.Unlock()
	if err != nil {
		reject(client, err)
		return
	}
	defer func() {
		s.mu.Lock()
		delete(s.flows, f)
		if f.connected {
			s.changedLocked()
		}
		s.mu.Unlock()
	}()
	result := reply{Version: protocolVersion, Code: "ok"}
	switch f.op {
	case opStatus:
		s.statusReply(handshake, live, client, f, req, result)
	case opConfig, opDiagnostics:
		export := s.opts.Config
		if req.Op == opDiagnostics {
			export = s.opts.Diagnostics
		}
		data, err := export(handshake)
		if err != nil || len(data) == 0 || len(data) > payloadLimit(req.Op) || handshake.Err() != nil {
			reject(client, ErrUnavailable)
			return
		}
		result.Size = len(data)
		if writeFrame(client, result) == nil {
			_, _ = client.Write(data)
		}
	case opConnect:
		addr := req.Address
		host, _, _ := net.SplitHostPort(addr)
		ip, _ := netip.ParseAddr(host)
		// A private address never enters the public dialer, even if the
		// provider failed to recognize it. It must be an approved resource.
		protected := s.opts.IsProtected(addr)
		if ip.IsPrivate() && !protected {
			reject(client, ErrProtected)
			return
		}
		s.mu.Lock()
		f.secure = protected
		err = s.authorizeLocked(f)
		s.mu.Unlock()
		if err != nil {
			reject(client, err)
			return
		}
		if !s.hostReady(handshake) {
			reject(client, ErrUnavailable)
			return
		}
		var target net.Conn
		if protected {
			if !s.secureReady() {
				reject(client, ErrProtected)
				return
			}
			if s.opts.DialPeer != nil {
				target, err = s.opts.DialPeer(handshake, f.peer, "tcp", addr)
			} else {
				target, err = s.opts.DialProtected(handshake, "tcp", addr)
			}
		} else {
			target, err = s.opts.DialContext(handshake, "tcp", addr)
		}
		if err != nil || target == nil {
			if target != nil {
				_ = target.Close()
			}
			if protected {
				reject(client, ErrProtected)
			} else {
				reject(client, ErrTarget)
			}
			return
		}
		upstream := &stream{Conn: target}
		defer upstream.Close()
		s.mu.Lock()
		if s.live != live || s.authorizeLocked(f) != nil || handshake.Err() != nil {
			s.mu.Unlock()
			return
		}
		if req.Op == opSession {
			s.acceptLocked(f, addr, target)
			result.SessionID, result.Secure = f.record.SessionID, f.secure
			upstream.observe = func(n int) { s.count(live, f.record, true, n) }
			upstream.finish = func() {
				s.mu.Lock()
				f.record.Closed = true
				s.mu.Unlock()
			}
		}
		s.mu.Unlock()
		stopTarget := context.AfterFunc(ctx, func() { _ = upstream.Close() })
		defer stopTarget()
		if handshake.Err() != nil || writeFrame(client, result) != nil || client.SetDeadline(time.Time{}) != nil {
			return
		}
		done()
		s.mu.Lock()
		f.connected = true
		s.changedLocked()
		s.mu.Unlock()
		if f.record != nil && !f.secure {
			signal(live.sample)
		}
		network.Relay(client, upstream)
	}
}

func (s *Service) statusReply(ctx context.Context, live *session, client net.Conn, f *flow, req request, result reply) {
	// A readiness check may block. Obtain grants again after it returns, and
	// protect an in-flight response from simultaneous revocation.
	s.mu.Lock()
	p := s.grants.forPeer(f.owner, f.peer)
	check := p.Exit && s.state.Sharing && s.state.HostReady
	s.mu.Unlock()
	ready := check && s.hostReady(ctx)
	secure := ready && p.Secure && s.secureReady()
	s.mu.Lock()
	if s.live != live || s.authorizeLocked(f) != nil || ctx.Err() != nil {
		s.mu.Unlock()
		return
	}
	p = s.grants.forPeer(f.owner, f.peer)
	result.Permissions = p
	result.Permissions.Config = p.Config && s.opts.Config != nil
	result.Permissions.Diagnostics = p.Diagnostics && s.opts.Diagnostics != nil
	result.Sharing = p.Exit && s.state.Sharing
	result.Ready = ready && result.Sharing && s.state.HostReady
	result.SecureReady = secure && result.Ready && p.Secure && s.state.SecureReady
	var rows []Evidence
	if req.Op == opInspect && result.Ready {
		result.Details = p.Diagnostics
		if len(req.Sessions) > 0 {
			rows = s.projectLocked(f, req.Sessions, result.SecureReady, result.Details)
		}
	}
	s.mu.Unlock()
	var data []byte
	if len(rows) != 0 {
		data, _ = json.Marshal(rows)
		if len(data) > maxEvidence {
			return
		}
		result.Size = len(data)
	}
	if ctx.Err() == nil && writeFrame(client, result) == nil && len(data) != 0 {
		_, _ = client.Write(data)
	}
}
