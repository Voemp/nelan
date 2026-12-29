package core

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/metacubex/gvisor/pkg/buffer"
	"github.com/metacubex/gvisor/pkg/tcpip"
	"github.com/metacubex/gvisor/pkg/tcpip/adapters/gonet"
	"github.com/metacubex/gvisor/pkg/tcpip/header"
	"github.com/metacubex/gvisor/pkg/tcpip/link/channel"
	"github.com/metacubex/gvisor/pkg/tcpip/network/ipv4"
	"github.com/metacubex/gvisor/pkg/tcpip/stack"
	"github.com/metacubex/gvisor/pkg/tcpip/transport/tcp"
	"github.com/metacubex/gvisor/pkg/tcpip/transport/udp"
	"github.com/metacubex/gvisor/pkg/waiter"
	"github.com/metacubex/mihomo/component/resolver"
	C "github.com/metacubex/mihomo/constant"
)

// Both transports terminate at this bounded in-memory link. No operating
// system NIC, route, packet filter or DNS setting is created here.
type packetLink struct {
	ctx    context.Context
	cancel context.CancelFunc
	gate   atomic.Pointer[ingress]
	link   *channel.Endpoint
	ip     *stack.Stack
	device io.ReadWriteCloser
	loops  sync.WaitGroup
	input  sync.RWMutex
}

var packetFlow atomic.Pointer[packetLink]

func newPacketLink(device io.ReadWriteCloser) (*packetLink, error) {
	ctx, cancel := context.WithCancel(context.Background())
	p := &packetLink{ctx: ctx, cancel: cancel, device: device, link: channel.New(128, MTU, "")}
	p.ip = stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
	})
	err := p.ip.CreateNIC(1, p.link)
	if err == nil {
		err = p.ip.SetSpoofing(1, true)
	}
	if err == nil {
		err = p.ip.SetPromiscuousMode(1, true)
	}
	// Bound per-flow buffers for the packet tunnel extension. The TCP
	// defaults on a general-purpose netstack can grow to several MiB each.
	if err == nil {
		err = p.ip.SetTransportProtocolOption(tcp.ProtocolNumber, &tcpip.TCPReceiveBufferSizeRangeOption{
			Min: 1, Default: 20 << 10, Max: 64 << 10,
		})
	}
	if err == nil {
		err = p.ip.SetTransportProtocolOption(tcp.ProtocolNumber, &tcpip.TCPSendBufferSizeRangeOption{
			Min: 1, Default: 20 << 10, Max: 64 << 10,
		})
	}
	if err != nil {
		p.close()
		return nil, errors.New("无法初始化移动端 IPv4 协议栈")
	}
	p.ip.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: 1}})
	p.ip.SetTransportProtocolHandler(tcp.ProtocolNumber, tcp.NewForwarder(p.ip, 0, 128, p.tcp).HandlePacket)
	p.ip.SetTransportProtocolHandler(udp.ProtocolNumber, udp.NewForwarder(p.ip, p.udp).HandlePacket)
	return p, nil
}

func (p *packetLink) close() {
	if p == nil {
		return
	}
	p.gate.Store(nil)
	p.cancel()
	if p.device != nil {
		_ = p.device.Close()
	}
	p.loops.Wait()
	p.input.Lock()
	defer p.input.Unlock()
	p.link.Close()
	p.ip.Destroy()
}

// WritePacket copies a single raw IPv4 datagram before returning. A caller
// may immediately reuse its packetFlow buffer.
func WritePacket(data []byte) int {
	p := packetFlow.Load()
	if p == nil {
		return -1
	}
	return p.inject(data)
}

func (p *packetLink) inject(data []byte) int {
	p.input.RLock()
	defer p.input.RUnlock()
	if p.ctx.Err() != nil {
		return -1
	}
	h := header.IPv4(data)
	if len(data) > MTU || !h.IsValid(len(data)) || data[0]>>4 != 4 || int(h.TotalLength()) != len(data) ||
		netip.AddrFrom4(h.SourceAddress().As4()) != tunnelNetwork.Addr() {
		return -2
	}
	if p.gate.Load() == nil {
		return 0
	}
	dest := netip.AddrFrom4(h.DestinationAddress().As4())
	if !dest.IsGlobalUnicast() || tunnelNetwork.Contains(dest) && dest != dnsEndpoint.Addr() ||
		(h.TransportProtocol() != tcp.ProtocolNumber && h.TransportProtocol() != udp.ProtocolNumber) {
		return 0
	}
	pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(data)})
	p.link.InjectInbound(ipv4.ProtocolNumber, pkt)
	pkt.DecRef()
	return len(data)
}

// ReadPacket waits for one raw IPv4 response. Stop wakes all waiting readers.
// A timeout of zero polls the queue without blocking.
func ReadPacket(dst []byte, timeoutMS int) int {
	p := packetFlow.Load()
	if p == nil {
		return -1
	}
	if len(dst) < MTU || timeoutMS < 0 || timeoutMS > 60000 {
		return -2
	}
	if timeoutMS == 0 {
		return p.read(dst, nil)
	}
	ctx, cancel := context.WithTimeout(p.ctx, time.Duration(timeoutMS)*time.Millisecond)
	defer cancel()
	return p.read(dst, ctx)
}

func (p *packetLink) read(dst []byte, ctx context.Context) int {
	var packet *stack.PacketBuffer
	if ctx == nil {
		packet = p.link.Read()
	} else {
		packet = p.link.ReadContext(ctx)
	}
	if packet != nil {
		defer packet.DecRef()
	}
	if p.ctx.Err() != nil {
		return -1
	}
	if packet == nil {
		return 0
	}
	if packet.Size() > len(dst) {
		return -2
	}
	data := packet.ToBuffer()
	defer data.Release()
	return copy(dst, data.Flatten())
}

func metadata(id stack.TransportEndpointID, network C.NetWork) *C.Metadata {
	return &C.Metadata{
		Type: C.TUN, NetWork: network, InName: "DEFAULT-TUN",
		SrcIP: netip.AddrFrom4(id.RemoteAddress.As4()), SrcPort: id.RemotePort,
		DstIP: netip.AddrFrom4(id.LocalAddress.As4()), DstPort: id.LocalPort,
	}
}

func (p *packetLink) tcp(r *tcp.ForwarderRequest) {
	g := p.gate.Load()
	m := metadata(r.ID(), C.TCP)
	if g == nil || m.DstIP == dnsEndpoint.Addr() && m.DstPort != dnsEndpoint.Port() {
		r.Complete(true)
		return
	}
	q := new(waiter.Queue)
	ep, err := r.CreateEndpoint(q)
	r.Complete(err != nil)
	if err != nil {
		return
	}
	c := gonet.NewTCPConn(q, ep)
	if m.AddrPort() == dnsEndpoint {
		if !g.enter(c) {
			_ = c.Close()
			return
		}
		defer g.leave(c)
		_ = resolver.RelayDnsConn(g.ctx, c, resolver.DefaultDnsReadTimeout)
		return
	}
	g.HandleTCPConn(c, m)
}

func (p *packetLink) udp(r *udp.ForwarderRequest) bool {
	g := p.gate.Load()
	m := metadata(r.ID(), C.UDP)
	if g == nil || m.DstIP == dnsEndpoint.Addr() && m.DstPort != dnsEndpoint.Port() {
		return false
	}
	q := new(waiter.Queue)
	ep, err := r.CreateEndpoint(q)
	if err != nil {
		return false
	}
	ep.SocketOptions().SetReceiveBufferSize(64<<10, false)
	c := gonet.NewUDPConn(q, ep)
	if !g.enter(c) {
		_ = c.Close()
		return false
	}
	go g.serveUDP(c, m, ep, q)
	return true
}

// Mihomo's NAT key is LocalAddr().String(). Use a unique key per connected
// UDP endpoint so reusing a source port across targets or after a restart
// cannot inherit a previous target's outbound policy.
var nextUDP atomic.Uint64

type udpKey string

func (udpKey) Network() string  { return "udp" }
func (k udpKey) String() string { return string(k) }

type udpPacket struct {
	data []byte
	conn net.Conn
	key  udpKey
	peer netip.AddrPort
}

func (p *udpPacket) Data() []byte        { return p.data }
func (p *udpPacket) Drop()               { p.data = nil }
func (p *udpPacket) LocalAddr() net.Addr { return p.key }
func (p *udpPacket) WriteBack(b []byte, addr net.Addr) (int, error) {
	// An endpoint here represents exactly one remote tuple. Do not label an
	// unrelated UDP reply as arriving from the selected peer.
	if a, ok := addr.(*net.UDPAddr); !ok || a == nil || a.AddrPort() != p.peer {
		return len(b), nil
	}
	return p.conn.Write(b)
}

func (g *ingress) serveUDP(c net.Conn, m *C.Metadata, ep tcpip.Endpoint, q *waiter.Queue) {
	defer g.leave(c)
	key := udpKey("mobile/" + strconv.FormatUint(nextUDP.Add(1), 10))
	isDNS := m.AddrPort() == dnsEndpoint
	idle := time.Minute
	if isDNS {
		idle = resolver.DefaultDnsReadTimeout
	}
	// Read into a new buffer of the actual packet size. This avoids keeping
	// 64 KiB per idle UDP flow and preserves reassembled packets above MTU.
	event, ready := waiter.NewChannelEntry(waiter.ReadableEvents)
	q.EventRegister(&event)
	defer q.EventUnregister(&event)
	timer := time.NewTimer(idle)
	defer timer.Stop()
	for g.ctx.Err() == nil {
		var buf bytes.Buffer
		result, err := ep.Read(&buf, tcpip.ReadOptions{})
		if _, wait := err.(*tcpip.ErrWouldBlock); wait {
			select {
			case <-g.ctx.Done():
				return
			case <-timer.C:
				return
			case <-ready:
				continue
			}
		}
		if err != nil || result.Count != result.Total {
			return
		}
		timer.Reset(idle)
		if isDNS {
			ctx, cancel := context.WithTimeout(g.ctx, resolver.DefaultDnsRelayTimeout)
			msg, err := resolver.RelayDnsPacket(ctx, buf.Bytes(), make([]byte, resolver.SafeDnsPacketSize))
			cancel()
			if err == nil {
				_, _ = c.Write(msg)
			}
			continue
		}
		packet := &udpPacket{data: buf.Bytes(), conn: c, key: key, peer: m.AddrPort()}
		g.HandleUDPPacket(packet, m.Clone())
	}
}

// Android gives the core a duplicated descriptor. A short write or EOF
// revokes the whole session. Packet-flow clients own their own read loop.
func (p *packetLink) pump(onFailure func()) {
	var once sync.Once
	fail := func() {
		if p.ctx.Err() == nil {
			once.Do(func() { go onFailure() })
		}
	}
	p.loops.Go(func() {
		defer fail()
		data := make([]byte, MTU+1)
		for p.ctx.Err() == nil {
			n, err := p.device.Read(data)
			if err != nil || n == 0 {
				return
			}
			p.inject(data[:n])
		}
	})
	p.loops.Go(func() {
		defer fail()
		data := make([]byte, MTU)
		for p.ctx.Err() == nil {
			n := p.read(data, p.ctx)
			if n <= 0 {
				return
			}
			written, err := p.device.Write(data[:n])
			if err != nil || written != n {
				return
			}
		}
	})
}
