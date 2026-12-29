package access

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"

	"nelan/internal/app"
	"nelan/internal/network/routing"
	"nelan/internal/vpn"
)

var (
	ErrDeviceDenied  = errors.New("该设备未获准使用安全接入")
	ErrNotProtected  = errors.New("目标不在安全接入范围内")
	ErrTCPOnly       = errors.New("安全接入仅支持 TCP，已阻断其他协议")
	ErrTunnel        = errors.New("安全接入隧道建连失败")
	ErrInvalidTarget = errors.New("安全接入目标无效")
)

// Decision is a local prediction, never proof of a successful connection.
// A protected target remains protected even when Allowed is false.
type Decision struct {
	Protected, Allowed bool
	Reason             string
}

// SetAuthorizer installs A's trusted, concurrency-safe local permission
// lookup. It must check sharing, exit and access grants for an authenticated
// peer ID. Nil denies all devices. Call Refresh after changing grants in place.
func (b *Bridge) SetAuthorizer(allowed func(deviceID string) bool) {
	b.mu.Lock()
	b.authorizer = allowed
	b.revision++
	b.mu.Unlock()
	b.Refresh()
}

func parseTarget(network, address string) (routing.Target, error) {
	t, err := routing.ParseTarget(network, address)
	if err != nil {
		return routing.Target{}, ErrInvalidTarget
	}
	if _, err := netip.ParseAddr(t.Host); err != nil && (strings.Contains(t.Host, "*") || !validDomain(t.Host)) {
		return routing.Target{}, ErrInvalidTarget
	}
	return t, nil
}

// Protected must be checked before handing traffic to a normal exit. Invalid
// destinations are classified conservatively and will be refused by Dial.
// Never retry a failed protected dial through a direct or ordinary proxy.
func (b *Bridge) Protected(network, address string) bool {
	t, err := parseTarget(network, address)
	if err != nil {
		return true
	}
	b.mu.Lock()
	p := b.approved
	b.mu.Unlock()
	return p.protects(t) || b.service != nil && b.service.ProtectsAccess(t)
}

// Guard checks the local endpoint without dialing, doing DNS or presenting
// a route conflict to the user.
func (b *Bridge) Guard(network, address string) Decision {
	t, err := parseTarget(network, address)
	if err != nil {
		return Decision{Protected: true, Reason: err.Error()}
	}
	if !b.Protected(network, address) {
		return Decision{Reason: ErrNotProtected.Error()}
	}
	_, _, err = b.allowed(t, "", false)
	if err != nil {
		return Decision{Protected: true, Reason: err.Error()}
	}
	return Decision{Protected: true, Allowed: true}
}

func (b *Bridge) allowed(t routing.Target, device string, present bool) (app.AccessRoute, uint64, error) {
	b.mu.Lock()
	p, rev, auth := b.approved, b.revision, b.authorizer
	enabled, closed := b.enabled, b.closed
	correctPort := b.approvedPort == 0 || b.portLocked() == b.approvedPort
	b.mu.Unlock()
	var zero app.AccessRoute
	switch {
	case closed:
		return zero, rev, net.ErrClosed
	case device != "" && (auth == nil || !auth(device)):
		return zero, rev, ErrDeviceDenied
	case !enabled:
		return zero, rev, ErrDisabled
	case !correctPort:
		return zero, rev, ErrPort
	case t.Network != "tcp":
		return zero, rev, ErrTCPOnly
	case !p.protects(t):
		if b.service.ProtectsAccess(t) {
			return zero, rev, ErrUnapproved
		}
		return zero, rev, ErrNotProtected
	}
	lookup := b.service.AccessRoute
	if present {
		lookup = b.service.RequestAccessRoute
	}
	route, err := lookup(t)
	if err != nil {
		return zero, rev, routeError(err)
	}
	if err := p.permits(t, route); err != nil {
		return zero, rev, err
	}
	return route, rev, nil
}

// Do not propagate arbitrary upstream messages or ErrUnmatched (which some
// callers traditionally interpret as permission to try a direct route).
func routeError(err error) error {
	var conflict *routing.Conflict
	if errors.As(err, &conflict) {
		return ErrOverlap
	}
	for _, known := range []error{routing.ErrOffline, routing.ErrDisabled, vpn.ErrSessionExpired,
		context.Canceled, context.DeadlineExceeded, net.ErrClosed} {
		if errors.Is(err, known) {
			return known
		}
	}
	if errors.Is(err, routing.ErrUnmatched) {
		return ErrBlocked
	}
	return ErrTunnel
}

func (b *Bridge) denied(err error) (net.Conn, error) {
	b.mu.Lock()
	b.lastDenied = err.Error()
	b.mu.Unlock()
	return nil, err
}

// DialContext is exclusively for local traffic, including the dedicated
// loopback listener. Remote exit handlers must use DialDevice instead.
func (b *Bridge) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return b.dial(ctx, "", network, address)
}

func (b *Bridge) DialDevice(ctx context.Context, deviceID, network, address string) (net.Conn, error) {
	if strings.TrimSpace(deviceID) == "" {
		return b.denied(ErrDeviceDenied)
	}
	return b.dial(ctx, deviceID, network, address)
}

func (b *Bridge) dial(ctx context.Context, device, network, address string) (net.Conn, error) {
	t, err := parseTarget(network, address)
	if err != nil {
		return b.denied(err)
	}
	route, rev, err := b.allowed(t, device, true)
	if err != nil {
		return b.denied(err)
	}

	// Track in-flight dials too: a disable or revocation must cancel them
	// without waiting for a VPN handshake to finish.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c := &accessConn{bridge: b, device: device, target: t, route: route, cancel: cancel}
	b.mu.Lock()
	if rev != b.revision {
		b.mu.Unlock()
		return b.denied(ErrStale)
	}
	b.flows[c] = struct{}{}
	b.mu.Unlock()
	conn, err := b.service.DialAccess(ctx, t, route)
	if err != nil {
		_ = c.Close()
		return b.denied(routeError(err))
	}

	next, rev, err := b.allowed(t, device, false)
	b.mu.Lock()
	_, live := b.flows[c]
	if err == nil && (!live || rev != b.revision || next != route) {
		err = ErrStale
	}
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		c.Conn = conn
	}
	b.mu.Unlock()
	if err != nil {
		_ = c.Close()
		_ = conn.Close()
		return b.denied(err)
	}
	return c, nil
}

type accessConn struct {
	net.Conn
	bridge *Bridge
	device string
	target routing.Target
	route  app.AccessRoute
	cancel context.CancelFunc
}

func (c *accessConn) Close() error {
	b := c.bridge
	b.mu.Lock()
	_, ok := b.flows[c]
	delete(b.flows, c)
	conn := c.Conn
	b.mu.Unlock()
	if !ok {
		return nil
	}
	c.cancel()
	if conn != nil {
		return conn.Close()
	}
	return nil
}

func (c *accessConn) CloseWrite() error {
	if half, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return c.Close()
}

func (b *Bridge) connectionsLocked() []*accessConn {
	result := make([]*accessConn, 0, len(b.flows))
	for c := range b.flows {
		result = append(result, c)
	}
	return result
}

// Refresh immediately rechecks existing and in-flight connections. Service
// route changes also call it automatically through an independent subscription.
func (b *Bridge) Refresh() {
	b.mu.Lock()
	b.revision++
	live := b.connectionsLocked()
	b.mu.Unlock()
	for _, c := range live {
		route, _, err := b.allowed(c.target, c.device, false)
		if err != nil || route != c.route {
			_ = c.Close()
		}
	}
}
