package core

import (
	"context"
	"errors"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/metacubex/mihomo/adapter/inbound"
	N "github.com/metacubex/mihomo/common/net"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/listener/auth"
	proxyhttp "github.com/metacubex/mihomo/listener/http"
	"github.com/metacubex/mihomo/listener/socks"
	"github.com/metacubex/mihomo/transport/socks4"
	"github.com/metacubex/mihomo/transport/socks5"
	"github.com/metacubex/mihomo/tunnel"
	"github.com/metacubex/mihomo/tunnel/statistic"
)

// Gate all paths into Mihomo's process-wide tunnel. Count pre-handshake
// sockets too, including HTTP's secondary pipes and queued UDP datagrams.
type ingress struct {
	C.Tunnel
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	closed   bool
	streams  map[net.Conn]struct{}
	queued   int
	payload  int
	inflight sync.WaitGroup
}

func newIngress() *ingress {
	ctx, cancel := context.WithCancel(context.Background())
	return &ingress{Tunnel: tunnel.Tunnel, ctx: ctx, cancel: cancel, streams: make(map[net.Conn]struct{})}
}
func (g *ingress) enter(c net.Conn) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed || c != nil && len(g.streams) >= 256 {
		return false
	}
	if c != nil {
		g.streams[c] = struct{}{}
	}
	g.inflight.Add(1)
	return true
}
func (g *ingress) leave(c net.Conn) {
	if c != nil {
		g.mu.Lock()
		delete(g.streams, c)
		g.mu.Unlock()
		_ = c.Close()
	}
	g.inflight.Done()
}

func (g *ingress) HandleTCPConn(c net.Conn, m *C.Metadata) {
	if !g.enter(c) {
		_ = c.Close()
		return
	}
	defer g.leave(c)
	_ = c.SetDeadline(time.Time{})
	g.Tunnel.HandleTCPConn(c, m)
}

type trackedPacket struct {
	C.UDPPacket
	gate *ingress
	size int
}

func (p *trackedPacket) Drop() {
	p.UDPPacket.Drop()
	g := p.gate
	g.mu.Lock()
	g.queued--
	g.payload -= p.size
	g.mu.Unlock()
	g.inflight.Done()
}

func (g *ingress) HandleUDPPacket(p C.UDPPacket, m *C.Metadata) {
	// Each upstream NAT sender has its own queue. Bound the aggregate across
	// destinations, including large, reassembled datagrams.
	size := len(p.Data())
	g.mu.Lock()
	if g.closed || g.queued >= 1024 || g.payload+size > 4<<20 {
		g.mu.Unlock()
		p.Drop()
		return
	}
	g.queued++
	g.payload += size
	g.inflight.Add(1)
	g.mu.Unlock()
	g.Tunnel.HandleUDPPacket(&trackedPacket{p, g, size}, m)
}

func closeTrackers() {
	statistic.DefaultManager.Range(func(t statistic.Tracker) bool { _ = t.Close(); return true })
}

func (g *ingress) drain() {
	g.cancel()
	g.mu.Lock()
	g.closed = true
	for c := range g.streams {
		_ = c.Close()
	}
	g.mu.Unlock()
	closeTrackers()
	g.inflight.Wait()
	// A dial that was already in progress can publish a tracker while draining.
	closeTrackers()
}

type mixedListener struct {
	net.Listener
	gate atomic.Pointer[ingress]
	done chan struct{}
}

func bindMixed(port int) (*mixedListener, error) {
	if port == 0 {
		return nil, nil
	}
	l, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return nil, errors.New("无法绑定本机 mixed-port，请检查端口占用")
	}
	ml := &mixedListener{Listener: l, done: make(chan struct{})}
	go ml.accept()
	return ml, nil
}

func (l *mixedListener) close() {
	if l == nil {
		return
	}
	_ = l.Close()
	<-l.done
}

func (l *mixedListener) accept() {
	defer close(l.done)
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		g := l.gate.Load()
		if g == nil || !g.enter(c) {
			_ = c.Close()
			continue
		}
		go g.serveMixed(c)
	}
}

// Own the listener so bind errors, half-open handshakes and shutdown are
// observable. Use Mihomo's actual request parsers and local tunnel.
func (g *ingress) serveMixed(c net.Conn) {
	defer g.leave(c)
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	conn := N.NewBufferedConn(c)
	prefix, err := conn.Peek(1)
	if err != nil {
		return
	}
	name := inbound.WithInName("DEFAULT-MIXED")
	switch prefix[0] {
	case socks4.Version:
		socks.HandleSocks4(conn, g, auth.Nil, name)
	case socks5.Version:
		socks.HandleSocks5(conn, g, auth.Nil, name)
	default:
		proxyhttp.HandleConn(conn, g, auth.Nil, name)
	}
}
