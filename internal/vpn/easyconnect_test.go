package vpn

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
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
	"github.com/metacubex/gvisor/pkg/waiter"
	"github.com/mythologyli/zju-connect/client"
	"github.com/mythologyli/zju-connect/client/easyconnect"
)

func TestConnectEasyConnectSavedSessionTransientFailureIsNotExpired(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	saved, err := encodeEasyConnectSession(addr, "twf-saved")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err = Connect(ctx, Settings{
		Protocol:   "easyconnect",
		Gateway:    "https://" + addr,
		Resume:     saved,
		ResumeOnly: true,
	}, nil)
	if err == nil {
		t.Fatal("expected resume failure against closed port")
	}
	if errors.Is(err, ErrSessionExpired) {
		t.Fatalf("transient setup failure must not be reported as ErrSessionExpired: %v", err)
	}
}

func TestNormalizeECDomainAndBuildResources(t *testing.T) {
	if got := normalizeECDomain("*.Example.EDU."); got != "*.example.edu" {
		t.Fatalf("normalizeECDomain wildcard = %q, want *.example.edu", got)
	}
	if got := normalizeECDomain(".Example.EDU."); got != "*.example.edu" {
		t.Fatalf("normalizeECDomain leading dot = %q, want *.example.edu", got)
	}
	if got := normalizeECDomain("  "); got != "" {
		t.Fatalf("normalizeECDomain blank = %q, want empty", got)
	}

	ips := []client.IPResource{
		{
			IPMin:    net.ParseIP("10.0.0.1"),
			IPMax:    net.ParseIP("10.0.0.1"),
			PortMin:  22,
			PortMax:  22,
			Protocol: "tcp",
		},
		{
			IPMin:    net.ParseIP("10.1.0.0"),
			IPMax:    net.ParseIP("10.1.0.255"),
			PortMin:  1,
			PortMax:  65535,
			Protocol: "all",
		},
		{
			// Invalid empty protocol must be skipped.
			IPMin:   net.ParseIP("10.2.0.1"),
			IPMax:   net.ParseIP("10.2.0.1"),
			PortMin: 80,
			PortMax: 80,
		},
	}
	domains := client.DomainResources{
		".cnki.net": {
			{PortMin: 80, PortMax: 80, Protocol: "tcp"},
			{PortMin: 443, PortMax: 443, Protocol: "tcp"},
		},
	}
	got := buildEasyConnectResources(ips, domains)
	if len(got) != 4 {
		t.Fatalf("got %d resources, want 4: %+v", len(got), got)
	}
	if got[0].AppID != "ec:ip:10.0.0.1" || got[0].AppName != "10.0.0.1" {
		t.Fatalf("unexpected first IP resource: %+v", got[0].Resource)
	}
	if got[1].AppID != "ec:ip:10.1.0.0 - 10.1.0.255" || got[1].AppName != "10.1.0.0 - 10.1.0.255" {
		t.Fatalf("unexpected range IP resource: %+v", got[1].Resource)
	}
	for _, r := range got[2:] {
		if r.AppID != "ec:domain:*.cnki.net" || r.Domain != "*.cnki.net" || r.AppName != "*.cnki.net" {
			t.Fatalf("unexpected normalized domain resource: %+v", r.Resource)
		}
	}
}

func TestEasyConnectErrorHelpers(t *testing.T) {
	if !isEasyConnectSessionExpiredError(easyconnect.ErrSangforShutdown) {
		t.Fatal("expected ErrSangforShutdown to be treated as session expired")
	}
	if !isEasyConnectSessionExpiredError(easyconnect.ErrSangforReconnectLater) {
		t.Fatal("expected ErrSangforReconnectLater to be treated as session expired")
	}
	if !isEasyConnectSessionExpiredError(errors.New("TCP tunnel C02: unexpected response \"C02 ERR\"")) {
		t.Fatal("expected TCPP C02 auth error to be treated as session expired")
	}
	if isEasyConnectSessionExpiredError(errors.New("connection refused")) {
		t.Fatal("did not expect connection refused to be treated as session expired")
	}
	if got := localizeEasyConnectError(errors.New("Cert required")).Error(); got == "" || got == "Cert required" {
		t.Fatalf("expected localized cert error, got %q", got)
	}
}

func TestConnectEasyConnectValidationAndCancel(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, err := Connect(ctx, Settings{Protocol: "easyconnect", ResumeOnly: true, Gateway: "https://vpn.example.edu"}, nil); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("ResumeOnly err = %v, want ErrSessionExpired", err)
	}
	if _, err := Connect(ctx, Settings{Protocol: "easyconnect", Gateway: "http://vpn.example.edu", Username: "u", Password: "p"}, nil); err == nil {
		t.Fatal("expected error for non-HTTPS gateway")
	}
	if _, err := Connect(ctx, Settings{Protocol: "easyconnect", Gateway: "https://vpn.example.edu", Username: "", Password: "p"}, nil); err == nil {
		t.Fatal("expected error for empty username")
	}

	arrived := make(chan struct{}, 1)
	release := make(chan struct{})
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case arrived <- struct{}{}:
		default:
		}
		<-release
	}))
	defer server.Close()
	defer close(release)

	loginCtx, loginCancel := context.WithCancel(context.Background())
	defer loginCancel()

	done := make(chan error, 1)
	go func() {
		sess, err := Connect(loginCtx, Settings{
			Protocol: "easyconnect",
			Gateway:  server.URL,
			Username: "alice",
			Password: "secret",
		}, nil)
		if sess != nil {
			_ = sess.Close()
		}
		done <- err
	}()

	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for EasyConnect login request")
	}
	loginCancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel err = %v, want context.Canceled", err)
		}
		if err.Error() != "登录已取消" {
			t.Fatalf("cancel err message = %q, want 登录已取消", err.Error())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for EasyConnect connect to abort")
	}
}

type pipeL3Conn struct {
	net.Conn
}

func TestEasyConnectL3StackTCPAndExpiry(t *testing.T) {
	// Pair an EasyConnect L3 stack (10.99.0.2) with a simulated peer stack (10.99.0.1).
	a, b := net.Pipe()
	clientIP := net.IPv4(10, 99, 0, 2)
	peerIP := net.IPv4(10, 99, 0, 1)

	l3, err := newEasyConnectL3Stack(pipeL3Conn{Conn: a}, clientIP)
	if err != nil {
		_ = a.Close()
		_ = b.Close()
		t.Fatalf("newEasyConnectL3Stack: %v", err)
	}
	defer l3.Close()

	peerLink := channel.New(64, easyConnectL3MTU, "")
	peerStack := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol},
	})
	if err := peerStack.CreateNIC(1, peerLink); err != nil {
		t.Fatal(err)
	}
	_ = peerStack.AddProtocolAddress(1, tcpip.ProtocolAddress{
		AddressWithPrefix: tcpip.AddressWithPrefix{Address: tcpip.AddrFrom4([4]byte(peerIP.To4())), PrefixLen: 32},
		Protocol:          ipv4.ProtocolNumber,
	}, stack.AddressProperties{})
	peerStack.AddRoute(tcpip.Route{Destination: header.IPv4EmptySubnet, NIC: 1})

	peerCtx, peerCancel := context.WithCancel(context.Background())
	defer peerCancel()
	defer peerStack.Close()
	defer peerLink.Close()

	fwd := tcp.NewForwarder(peerStack, 0, 16, func(r *tcp.ForwarderRequest) {
		var wq waiter.Queue
		ep, err := r.CreateEndpoint(&wq)
		r.Complete(err != nil)
		if err != nil {
			return
		}
		conn := gonet.NewTCPConn(&wq, ep)
		go func() {
			defer conn.Close()
			_, _ = io.WriteString(conn, "OK")
		}()
	})
	peerStack.SetTransportProtocolHandler(tcp.ProtocolNumber, fwd.HandlePacket)

	go func() {
		buf := make([]byte, 2048)
		for peerCtx.Err() == nil {
			n, err := b.Read(buf)
			if err != nil {
				return
			}
			pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(buf[:n])})
			peerLink.InjectInbound(ipv4.ProtocolNumber, pkt)
			pkt.DecRef()
		}
	}()
	go func() {
		for {
			pkt := peerLink.ReadContext(peerCtx)
			if pkt == nil {
				return
			}
			data := pkt.ToBuffer()
			flat := data.Flatten()
			data.Release()
			pkt.DecRef()
			if _, err := b.Write(flat); err != nil {
				return
			}
		}
	}()

	dialCtx, dialCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dialCancel()
	conn, err := l3.dialTCP(dialCtx, &net.TCPAddr{IP: peerIP, Port: 8080})
	if err != nil {
		t.Fatalf("l3.dialTCP: %v", err)
	}
	got, err := io.ReadAll(conn)
	_ = conn.Close()
	if err != nil || string(got) != "OK" {
		t.Fatalf("got (%q, %v), want (\"OK\", nil)", got, err)
	}

	// Simulate abrupt tunnel drop from peer; stack must mark expired instead of panicking.
	peerCancel()
	_ = b.Close()

	deadline := time.Now().Add(2 * time.Second)
	for !l3.isExpired() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !l3.isExpired() {
		t.Fatal("expected L3 stack to mark session expired after tunnel EOF")
	}
	if _, err := l3.dialTCP(dialCtx, &net.TCPAddr{IP: peerIP, Port: 8080}); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("dialTCP after expiry = %v, want ErrSessionExpired", err)
	}
}

func TestEasyConnectSessionEncodeParseAndHelpers(t *testing.T) {
	encoded, err := encodeEasyConnectSession("vpn.example.edu:443", "twf-test-123")
	if err != nil {
		t.Fatalf("encodeEasyConnectSession: %v", err)
	}
	if !HasSessionSID(encoded) {
		t.Fatal("expected HasSessionSID to recognize EasyConnect session data")
	}
	if got := parseEasyConnectSession(encoded, "vpn.example.edu:443"); got != "twf-test-123" {
		t.Fatalf("parseEasyConnectSession matching gateway = %q, want twf-test-123", got)
	}
	if got := parseEasyConnectSession(encoded, "other.example.edu:443"); got != "" {
		t.Fatalf("parseEasyConnectSession mismatched gateway = %q, want empty", got)
	}
	if stripped := StripSessionSID(string(encoded)); stripped != "" {
		t.Fatalf("StripSessionSID should clear EasyConnect TwfID, got %q", stripped)
	}
	if got := parseEasyConnectSession([]byte(`{"protocol":"atrust","gateway":"vpn.example.edu:443","twf_id":"x"}`), ""); got != "" {
		t.Fatalf("unexpected non-easyconnect session accepted: %q", got)
	}
}
