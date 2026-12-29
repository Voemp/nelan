package core

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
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
	C "github.com/metacubex/mihomo/constant"
	"github.com/miekg/dns"
)

// Resolve echo.test via the in-memory fake-IP pool first. The outbound
// direct resolver maps it to the loopback fixture. No public DNS or routes.
const packetYAML = `mode: rule
ipv6: false
dns:
  enable: true
  use-hosts: false
  use-system-hosts: false
  enhanced-mode: fake-ip
  nameserver: [rcode://refused]
hosts: {echo.test: 127.0.0.1}
proxy-groups:
  - {name: route, type: select, proxies: [DIRECT, REJECT]}
rules:
  - DOMAIN,echo.test,route
  - MATCH,REJECT
`

func udpEcho(t *testing.T) int {
	t.Helper()
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	go func() {
		b := make([]byte, 4096)
		for {
			n, addr, err := pc.ReadFrom(b)
			if err != nil {
				return
			}
			_, _ = pc.WriteTo(b[:n], addr)
		}
	}()
	return pc.LocalAddr().(*net.UDPAddr).Port
}

// A second netstack represents the application on the device. Its route
// table exists only in memory. Deliver real SYN/ACKs and UDP packets both ways.
func mobileClient(t *testing.T, device net.Conn) *stack.Stack {
	t.Helper()
	link := channel.New(128, MTU, "")
	ip := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
	})
	if err := ip.CreateNIC(1, link); err != nil {
		t.Fatal(err)
	}
	ip.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: 1}})
	source := tcpip.AddrFrom4(tunnelNetwork.Addr().As4())
	if err := ip.AddProtocolAddress(1, tcpip.ProtocolAddress{Protocol: ipv4.ProtocolNumber, AddressWithPrefix: source.WithPrefix()}, stack.AddressProperties{}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	var pumps sync.WaitGroup
	pumps.Go(func() {
		for {
			p := link.ReadContext(ctx)
			if p == nil {
				return
			}
			b := p.ToBuffer()
			data := b.Flatten()
			if device == nil {
				WritePacket(data)
			} else {
				_, _ = device.Write(data)
			}
			b.Release()
			p.DecRef()
		}
	})
	pumps.Go(func() {
		data := make([]byte, MTU)
		for ctx.Err() == nil {
			var n int
			if device == nil {
				n = ReadPacket(data, 40)
				if n < 0 {
					return
				}
				if n == 0 {
					continue
				}
			} else {
				var err error
				n, err = device.Read(data)
				if err != nil {
					return
				}
			}
			p := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(data[:n])})
			link.InjectInbound(ipv4.ProtocolNumber, p)
			p.DecRef()
		}
	})
	t.Cleanup(func() {
		cancel()
		if device != nil {
			_ = device.Close()
		}
		pumps.Wait()
		link.Close()
		ip.Destroy()
	})
	return ip
}

func mobileDial(t *testing.T, ip *stack.Stack, network string, addr netip.AddrPort) net.Conn {
	t.Helper()
	dst := tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4(addr.Addr().As4()), Port: addr.Port()}
	var c net.Conn
	var err error
	if network == "tcp" {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		c, err = gonet.DialContextTCP(ctx, ip, dst, ipv4.ProtocolNumber)
	} else {
		c, err = gonet.DialUDP(ip, nil, &dst, ipv4.ProtocolNumber)
	}
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func queryMobile(t *testing.T, ip *stack.Stack, network string) netip.Addr {
	t.Helper()
	c := mobileDial(t, ip, network, dnsEndpoint)
	defer c.Close()
	query := new(dns.Msg).SetQuestion("echo.test.", dns.TypeA)
	raw, err := query.Pack()
	if err != nil {
		t.Fatal(err)
	}
	if network == "tcp" {
		raw = append(binary.BigEndian.AppendUint16(nil, uint16(len(raw))), raw...)
	}
	if _, err := c.Write(raw); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 4096)
	if network == "tcp" {
		var length uint16
		if err := binary.Read(c, binary.BigEndian, &length); err != nil {
			t.Fatal(err)
		}
		if int(length) > len(reply) {
			t.Fatal("bad DNS response size")
		}
		reply = reply[:length]
		if _, err := io.ReadFull(c, reply); err != nil {
			t.Fatal(err)
		}
	} else {
		n, err := c.Read(reply)
		if err != nil {
			t.Fatal(err)
		}
		reply = reply[:n]
	}
	var msg dns.Msg
	if err := msg.Unpack(reply); err != nil || query.Id != msg.Id || len(msg.Answer) != 1 {
		t.Fatalf("unexpected DNS response %v, %v", msg, err)
	}
	ip4, ok := netip.AddrFromSlice(msg.Answer[0].(*dns.A).A.To4())
	if !ok {
		t.Fatal("expected IPv4 DNS answer")
	}
	return ip4
}

func resolveMobile(t *testing.T, ip *stack.Stack, network string) netip.Addr {
	t.Helper()
	ip4 := queryMobile(t, ip, network)
	if !netip.MustParsePrefix("198.18.0.0/16").Contains(ip4) || tunnelNetwork.Contains(ip4) {
		t.Fatalf("unexpected fake IP %v", ip4)
	}
	return ip4
}

func TestProtectedLoopbackDNSAndRevokedRetry(t *testing.T) {
	sock, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer sock.Close()
	go func() {
		b := make([]byte, 2048)
		for {
			n, peer, err := sock.ReadFrom(b)
			if err != nil {
				return
			}
			var question dns.Msg
			if question.Unpack(b[:n]) != nil || len(question.Question) != 1 || question.Question[0].Name != "echo.test." {
				continue
			}
			reply := new(dns.Msg).SetReply(&question)
			reply.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: "echo.test.", Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60}, A: net.IPv4(127, 0, 0, 1)}}
			data, _ := reply.Pack()
			_, _ = sock.WriteTo(data, peer)
		}
	}()
	var calls atomic.Int32
	SetProtect(func(int) bool { calls.Add(1); return true })
	t.Cleanup(func() { Call(Request{Op: "stop"}); SetProtect(nil) })
	source := fmt.Sprintf(`ipv6: false
dns:
  enable: true
  use-system-hosts: false
  nameserver: ['%s']
  default-nameserver: ['%s']
rules: ["MATCH,REJECT"]
`, sock.LocalAddr(), sock.LocalAddr())
	req := Request{Op: "start", Mode: "packet", YAML: source, Revision: digest(source), Home: t.TempDir()}
	control(t, req)
	ip := mobileClient(t, nil)
	if dst := queryMobile(t, ip, "udp"); !dst.IsLoopback() || calls.Load() == 0 {
		t.Fatal("DNS query did not use the protected loopback upstream")
	}
	if out := control(t, Request{Op: "snapshot"}); len(out.Connections) != 0 || out.Rules[0].Hits != 0 {
		t.Fatal("internal DNS appeared as business traffic")
	}
	service.Lock()
	stale := service.active.config.DNS.NameServer[0].ProxyAdapter
	service.Unlock()
	if stale == nil {
		t.Fatal("DNS lacks a session-bound adapter")
	}
	control(t, Request{Op: "stop"})
	control(t, req)
	before := calls.Load()
	dst := sock.LocalAddr().(*net.UDPAddr).AddrPort()
	pc, err := stale.ListenPacketContext(t.Context(), &C.Metadata{NetWork: C.UDP, Type: C.INNER, DstIP: dst.Addr(), DstPort: dst.Port()})
	if pc != nil || err == nil || calls.Load() != before {
		t.Fatal("a revoked DNS worker consumed a later session's socket callback")
	}
}

func startPackets(t *testing.T) Request {
	t.Helper()
	req := Request{Op: "start", Mode: "packet", YAML: packetYAML, Revision: digest(packetYAML), Home: t.TempDir()}
	control(t, req)
	t.Cleanup(func() { Call(Request{Op: "stop"}) })
	return req
}

func TestPacketFlowAndDevicePump(t *testing.T) {
	for _, deviceMode := range []bool{false, true} {
		t.Run(fmt.Sprintf("device=%t", deviceMode), func(t *testing.T) {
			tcpPort, udpPort := echoServer(t), udpEcho(t)
			var protected atomic.Int32
			SetProtect(func(int) bool { protected.Add(1); return true })
			t.Cleanup(func() { SetProtect(nil) })
			startPackets(t)
			var client net.Conn
			if deviceMode {
				// Exercise the same two loops used for an Android descriptor
				// using a memory pipe. No real VPN device is opened or borrowed.
				service.Lock()
				s := service.active
				service.Unlock()
				dev, c := net.Pipe()
				client = c
				p, err := newPacketLink(dev)
				if err != nil {
					t.Fatal(err)
				}
				p.gate.Store(s.gate)
				p.pump(func() {})
				t.Cleanup(p.close)
			}
			ip := mobileClient(t, client)
			dest := resolveMobile(t, ip, "udp")
			if addr := resolveMobile(t, ip, "tcp"); addr != dest {
				t.Fatal("UDP and TCP DNS disagree")
			}
			tc := mobileDial(t, ip, "tcp", netip.AddrPortFrom(dest, uint16(tcpPort)))
			mustEcho(t, tc)
			uc := mobileDial(t, ip, "udp", netip.AddrPortFrom(dest, uint16(udpPort)))
			mustEcho(t, uc)
			mustEcho(t, uc)
			large := bytes.Repeat([]byte("multi-fragment"), 250)
			if n, err := uc.Write(large); err != nil || n != len(large) {
				t.Fatalf("fragmented UDP write %d: %v", n, err)
			}
			reply := make([]byte, len(large)+1)
			if n, err := uc.Read(reply); err != nil || !bytes.Equal(reply[:n], large) {
				t.Fatalf("fragmented UDP reply %d: %v", n, err)
			}
			out := awaitSnapshot(t, func(out Response) bool {
				if len(out.Connections) != 2 {
					return false
				}
				for _, c := range out.Connections {
					if c.Upload == 0 || c.Download == 0 {
						return false
					}
				}
				return true
			})
			if out.Rules[0].Hits != 2 || out.Rules[1].Hits != 0 {
				t.Fatalf("unexpected live rules %+v", out.Rules)
			}
			if protected.Load() < 2 {
				t.Fatal("TCP or UDP did not use the platform socket hook")
			}
			for _, c := range out.Connections {
				if c.Type != "Tun" && c.Type != "TUN" || c.RulePayload != "echo.test" || c.Host != "echo.test" || !slices.Equal(c.Chains, []string{"DIRECT", "route"}) {
					t.Fatalf("bad TUN evidence %+v", c)
				}
			}
			control(t, Request{Op: "stop"})
		})
	}
}

func TestPacketFlowBoundsRevocationAndRestart(t *testing.T) {
	req := startPackets(t)
	buf := make([]byte, MTU)
	if ReadPacket(buf, 1) != 0 || ReadPacket(buf[:30], 5) >= 0 || ReadPacket(buf, -1) >= 0 || WritePacket(nil) >= 0 || WritePacket(make([]byte, MTU+1)) >= 0 {
		t.Fatal("invalid packet bounds")
	}
	for _, dst := range []string{"198.18.0.1", "198.18.0.3", "127.0.0.1", "255.255.255.255"} {
		h := header.IPv4(buf[:28])
		h.Encode(&header.IPv4Fields{TotalLength: 28, TTL: 64, Protocol: uint8(udp.ProtocolNumber), SrcAddr: tcpip.AddrFrom4(tunnelNetwork.Addr().As4()), DstAddr: tcpip.AddrFrom4(netip.MustParseAddr(dst).As4())})
		if WritePacket(h) != 0 {
			t.Fatalf("unsafe destination was injected %s", dst)
		}
	}
	result := make(chan int, 1)
	go func() { result <- ReadPacket(buf, 30000) }()
	control(t, Request{Op: "stop"})
	select {
	case n := <-result:
		if n != -1 {
			t.Fatalf("reader returned %d on stop", n)
		}
	case <-time.After(time.Second):
		t.Fatal("blocked reader leaked")
	}
	if WritePacket(buf) != -1 || ReadPacket(buf, 1) != -1 {
		t.Fatal("stale packet operation")
	}
	req.Op = "recover"
	control(t, req)
	if ReadPacket(buf, 0) != 0 {
		t.Fatal("a new session inherited old packets")
	}
}

func TestPacketReloadKeepsPreviouslyIssuedDNSAddress(t *testing.T) {
	req := startPackets(t)
	ip := mobileClient(t, nil)
	fake := resolveMobile(t, ip, "udp")
	target := netip.AddrPortFrom(fake, uint16(echoServer(t)))
	// A compiler failure must restore the old host mapper and policy. Then
	// perform a successful reload with the same DNS pool. Do not re-query.
	bad := strings.Replace(req.YAML, "type: select", "type: select, expected-status: broken", 1)
	out := Call(Request{Op: "reload", YAML: bad, Revision: digest(bad), Base: req.Revision})
	if out.OK || !out.Running || out.Revision != req.Revision {
		t.Fatal("failed packet reload lost approved configuration")
	}
	mustEcho(t, mobileDial(t, ip, "tcp", target))
	next := req.YAML + "# another approved version\n"
	control(t, Request{Op: "reload", YAML: next, Revision: digest(next), Base: req.Revision})
	mustEcho(t, mobileDial(t, ip, "tcp", target))
	out = control(t, Request{Op: "snapshot"})
	if len(out.Connections) != 1 || out.Connections[0].Host != "echo.test" ||
		out.Connections[0].Revision != digest(next) || out.Rules[0].Hits != 1 {
		t.Fatal("wrong DNS binding or stale tracker after reload")
	}
}

func TestNoImplicitTunnelOrPlatformFallback(t *testing.T) {
	source := "rules: ['MATCH,DIRECT']\n"
	for _, r := range []Request{
		{Op: "start", Mode: "packet", YAML: source, Revision: digest(source), Home: t.TempDir()},
		{Op: "start", Mode: "packet", FD: 5, YAML: packetYAML, Revision: digest(packetYAML), Home: t.TempDir()},
		{Op: "start", Mode: "android", FD: 5, YAML: packetYAML, Revision: digest(packetYAML), Home: t.TempDir()},
		{Op: "start", Mode: "packet", YAML: packetYAML, Revision: digest(packetYAML), Home: "../not-private"},
	} {
		if out := Call(r); out.OK || out.Running {
			t.Fatal("unexpected unsafe fallback")
		}
	}
}

func TestDeviceEOFRevokesSessionAndAllowsRecovery(t *testing.T) {
	req := startPackets(t)
	dev, kernel := net.Pipe()
	service.Lock()
	s := service.active
	s.packets.device = dev
	revoked := make(chan struct{})
	s.packets.pump(func() {
		defer close(revoked)
		s.deviceFailed()
	})
	service.Unlock()
	_ = kernel.Close()
	select {
	case <-revoked:
	case <-time.After(2 * time.Second):
		t.Fatal("device EOF did not stop the core")
	}
	if out := Call(Request{Op: "snapshot"}); out.OK || out.Running || out.Error == "" || egress.Load() != nil {
		t.Fatal("lost device was reported as a running tunnel")
	}
	req.Op = "recover"
	control(t, req)
	s.deviceFailed() // A stale error must never stop the new session.
	if !control(t, Request{Op: "snapshot"}).Running {
		t.Fatal("stale EOF revoked the new session")
	}
}

type holdingTunnel struct {
	C.Tunnel
	pending []C.UDPPacket
}

func (h *holdingTunnel) HandleUDPPacket(p C.UDPPacket, _ *C.Metadata) {
	h.pending = append(h.pending, p)
}

func TestBoundedPendingUDPAndPeerFilter(t *testing.T) {
	for _, size := range []int{1, 64000} {
		g := newIngress()
		h := new(holdingTunnel)
		g.Tunnel = h
		limit := min(1024, (4<<20)/size)
		for range limit {
			g.HandleUDPPacket(&udpPacket{data: make([]byte, size)}, nil)
		}
		extra := &udpPacket{data: make([]byte, size)}
		g.HandleUDPPacket(extra, nil)
		if extra.Data() != nil || len(h.pending) != limit {
			t.Fatal("did not drop a packet beyond the mobile queue budget")
		}
		for _, p := range h.pending {
			p.Drop()
		}
		g.drain()
		if g.queued != 0 || g.payload != 0 {
			t.Fatal("packet budget leak")
		}
	}
	// A wrong source must never be written to the connected endpoint.
	packet := &udpPacket{peer: dnsEndpoint}
	if n, err := packet.WriteBack([]byte("bad"), net.UDPAddrFromAddrPort(netip.MustParseAddrPort("198.18.0.2:54"))); n != 3 || err != nil {
		t.Fatal("unexpected datagram from another peer disrupted the flow")
	}
}
