package core

import (
	"context"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"

	"github.com/metacubex/mihomo/component/dialer"
	"github.com/metacubex/mihomo/component/loopback"
	C "github.com/metacubex/mihomo/constant"
)

// v1.19.36 starts automatic health probes in goroutines that can outlive
// provider.Close. Gate every leaf adapter before it touches global resolvers,
// including dials that do not originate from an inbound TCP or UDP flow.
type guardedAdapter struct {
	C.ProxyAdapter
	gate *atomic.Pointer[ingress]
}

func (a *guardedAdapter) begin(parent context.Context) (context.Context, func()) {
	g := a.gate.Load()
	if g == nil || !g.enter(nil) {
		return nil, nil
	}
	ctx, cancel := context.WithCancel(parent)
	unlink := context.AfterFunc(g.ctx, cancel)
	return ctx, func() {
		unlink()
		cancel()
		g.leave(nil)
	}
}

func (a *guardedAdapter) DialContext(ctx context.Context, m *C.Metadata) (C.Conn, error) {
	ctx, done := a.begin(ctx)
	if done == nil {
		return nil, loopback.ErrReject
	}
	defer done()
	return a.ProxyAdapter.DialContext(ctx, m)
}

func (a *guardedAdapter) ListenPacketContext(ctx context.Context, m *C.Metadata) (C.PacketConn, error) {
	ctx, done := a.begin(ctx)
	if done == nil {
		return nil, loopback.ErrReject
	}
	defer done()
	pc, err := a.ProxyAdapter.ListenPacketContext(ctx, m)
	// The UDP socket hook sees only a wildcard bind, not the remote peer.
	// Inspect the resolved destination before allowing a direct send.
	if err == nil && a.IsL3Protocol(m) && tunnelNetwork.Contains(m.DstIP.Unmap()) {
		_ = pc.Close()
		return nil, loopback.ErrReject
	}
	return pc, err
}

type socketGuard struct {
	callbacks sync.RWMutex
	port      int
	blocked   *atomic.Uint64
	protect   func(int) bool
}

var egress atomic.Pointer[socketGuard]

func (g *socketGuard) revoke() {
	// The native service can release its JNI reference after stop returns.
	// Join even callbacks issued by background DNS or health check jobs.
	egress.CompareAndSwap(g, nil)
	g.callbacks.Lock()
	g.callbacks.Unlock()
}

func init() {
	// The upstream variable itself is not atomic. Keep the hook installed
	// throughout the process lifetime, including after service revocation.
	dialer.DefaultSocketHook = protectSocket
}

func protectSocket(_ string, address string, c syscall.RawConn) error {
	g := egress.Load()
	if g == nil {
		return loopback.ErrReject
	}
	deny := func() error { g.blocked.Add(1); return loopback.ErrReject }
	if host, port, err := net.SplitHostPort(address); err == nil {
		ip, _ := netip.ParseAddr(host)
		if tunnelNetwork.Contains(ip.Unmap()) ||
			(g.port != 0 && ip.IsLoopback() && port == strconv.Itoa(g.port)) {
			return deny()
		}
	}
	if g.protect != nil {
		g.callbacks.RLock()
		defer g.callbacks.RUnlock()
		if egress.Load() != g {
			return deny()
		}
		protected := false
		if err := c.Control(func(fd uintptr) { protected = g.protect(int(fd)) }); err != nil || !protected {
			return deny()
		}
	}
	if egress.Load() != g {
		return deny()
	}
	return nil
}
