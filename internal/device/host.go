package device

import (
	"context"
	"net"
	"net/netip"
	"time"

	"nelan/internal/network"
)

type flow struct {
	peer, owner, op string
	secure          bool
	connected       bool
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
	if readFrame(client, &req) != nil || req.Version != protocolVersion || req.Op != opConnect && req.Address != "" {
		return
	}
	f := &flow{peer: id, op: req.Op, cancel: cancel}
	if req.Op == opConnect {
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
	switch req.Op {
	case opStatus:
		s.mu.Lock()
		result.Permissions = s.grants.forPeer(f.owner, id)
		result.Permissions.Config = result.Permissions.Config && s.opts.Config != nil
		result.Permissions.Diagnostics = result.Permissions.Diagnostics && s.opts.Diagnostics != nil
		if result.Permissions.Exit {
			result.Sharing = s.state.Sharing
			result.Ready = result.Sharing && s.state.HostReady
			result.SecureReady = result.Ready && result.Permissions.Secure && s.state.SecureReady
		}
		s.mu.Unlock()
		result.Ready = result.Ready && s.hostReady(handshake)
		result.SecureReady = result.Ready && result.SecureReady && s.secureReady()
		_ = writeFrame(client, result)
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
		defer target.Close()
		stopTarget := context.AfterFunc(ctx, func() { _ = target.Close() })
		defer stopTarget()
		if handshake.Err() != nil || writeFrame(client, result) != nil || client.SetDeadline(time.Time{}) != nil {
			return
		}
		done()
		s.mu.Lock()
		f.connected = true
		s.changedLocked()
		s.mu.Unlock()
		network.Relay(client, target)
	}
}
