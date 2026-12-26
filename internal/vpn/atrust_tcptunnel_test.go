package vpn

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/mythologyli/zju-connect/client"
	zjuatrust "github.com/mythologyli/zju-connect/client/atrust"
	"github.com/mythologyli/zju-connect/resolve"

	"nelan/internal/network/routing"
)

func startMockTCPTunnelServer(t *testing.T, onConn func(net.Conn)) string {
	t.Helper()
	return startMockTCPTunnelServerTLS(t, &tls.Config{}, onConn)
}

func startMockTCPTunnelServerTLS(t *testing.T, config *tls.Config, onConn func(net.Conn)) string {
	t.Helper()
	certSrc := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	config = config.Clone()
	config.Certificates = certSrc.TLS.Certificates
	certSrc.Close()

	ln, err := tls.Listen("tcp", "127.0.0.1:0", config)
	if err != nil {
		t.Fatalf("tls.Listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				onConn(c)
			}(conn)
		}
	}()
	return ln.Addr().String()
}

func readTunnelHandshake(t *testing.T, r *bufio.Reader) []byte {
	t.Helper()
	hdr := make([]byte, 5)
	if _, err := io.ReadFull(r, hdr); err != nil {
		t.Fatalf("read init header: %v", err)
	}
	if hdr[0] != 0x05 || hdr[1] != 0x01 || hdr[2] != 0x81 || hdr[3] != 0x53 || hdr[4] != 0x03 {
		t.Fatalf("unexpected init header: % x", hdr)
	}
	var lenBuf [2]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		t.Fatalf("read auth len: %v", err)
	}
	authBody := make([]byte, binary.BigEndian.Uint16(lenBuf[:]))
	if _, err := io.ReadFull(r, authBody); err != nil {
		t.Fatalf("read auth body: %v", err)
	}
	destHdr := make([]byte, 4)
	if _, err := io.ReadFull(r, destHdr); err != nil {
		t.Fatalf("read dest header: %v", err)
	}
	switch destHdr[3] {
	case 0x01:
		if _, err := io.CopyN(io.Discard, r, 4+2); err != nil {
			t.Fatalf("read ipv4 dest: %v", err)
		}
	case 0x03:
		var dlen [1]byte
		if _, err := io.ReadFull(r, dlen[:]); err != nil {
			t.Fatalf("read domain len: %v", err)
		}
		if _, err := io.CopyN(io.Discard, r, int64(dlen[0])+2); err != nil {
			t.Fatalf("read domain dest: %v", err)
		}
	case 0x04:
		if _, err := io.CopyN(io.Discard, r, 16+2); err != nil {
			t.Fatalf("read ipv6 dest: %v", err)
		}
	default:
		t.Fatalf("unexpected dest atyp: %#x", destHdr[3])
	}
	return authBody
}

func writeTunnelAuthReply(t *testing.T, w io.Writer, body string) {
	t.Helper()
	var frame []byte
	frame = append(frame, 0x05, 0x81, 0x53, 0x00)
	frame = binary.BigEndian.AppendUint16(frame, uint16(len(body)))
	frame = append(frame, body...)
	if _, err := w.Write(frame); err != nil {
		t.Fatalf("write auth reply: %v", err)
	}
}

func newTestTunnelSession(nodeAddr string, zeroRTT bool) *Session {
	c := zjuatrust.NewClient(zjuatrust.ClientOptions{
		Session: zjuatrust.SessionOptions{
			Username:     "alice",
			SID:          "sid-1",
			DeviceID:     "dev-1",
			MACAddresses: []string{"02:00:00:00:00:01"},
			SignKey:      strings.Repeat("AB", 32),
		},
	})
	c.ConnectionID = "conn-1"
	c.MajorNodeGroup = "g1"
	c.BestNodes = map[string]string{"g1": nodeAddr}
	return &Session{
		client:       c,
		dialUnderlay: (&net.Dialer{}).DialContext,
		zeroRTT:      zeroRTT,
		health:       sessionHealth{sid: "sid-1"},
		resources: []resource{
			{
				Resource: routing.Resource{
					AppID:     "app-ip",
					First:     netip.MustParseAddr("10.0.0.1"),
					Last:      netip.MustParseAddr("10.0.0.255"),
					FirstPort: 1,
					LastPort:  65535,
					Protocol:  "tcp",
				},
				selector: client.DomainResource{AppID: "app-ip", NodeGroupID: "g1"},
			},
		},
	}
}

func TestTunnelSessionRotationDuringHandshake(t *testing.T) {
	gateway := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "sid", Value: "sid-2", Path: "/"})
		_, _ = io.WriteString(w, `{"code":0,"data":{"isLogin":1}}`)
	}))
	defer gateway.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	handshakes := make(chan string, 5)
	refresh := make(chan *Session, 1)
	nodeAddr := startMockTCPTunnelServer(t, func(c net.Conn) {
		reader := bufio.NewReader(c)
		var req tcpTunnelAuthRequest
		if err := json.Unmarshal(readTunnelHandshake(t, reader), &req); err != nil {
			t.Error(err)
			return
		}
		handshakes <- req.SID
		if req.DestAddr == "10.0.0.10:81" && req.SID == "sid-1" {
			select {
			case sess := <-refresh:
				if err := sess.CheckSession(ctx); !errors.Is(err, ErrSessionRotated) {
					t.Errorf("refresh = %v", err)
				}
			case <-ctx.Done():
				return
			}
			writeTunnelAuthReply(t, c, `{"code":10000004,"message":"session expired"}`)
			return
		}
		writeTunnelAuthReply(t, c, `{"code":0}`)
		_, _ = c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 80})
		_, _ = io.Copy(c, reader)
	})
	sess := newTestTunnelSession(nodeAddr, false)
	sess.health.gateway = strings.TrimPrefix(gateway.URL, "https://")
	sess.health.dial = sess.dialUnderlay
	sess.health.data.DeviceID = "dev-1"
	refresh <- sess
	var streams []net.Conn
	for _, port := range []string{"80", "81", "82"} {
		conn, err := sess.DialContext(ctx, "tcp", "10.0.0.10:"+port)
		if err != nil {
			t.Fatalf("dial port %s: %v", port, err)
		}
		defer conn.Close()
		streams = append(streams, conn)
	}
	// After the SID changes, the previously established stream still works.
	for _, conn := range streams {
		_ = conn.SetDeadline(time.Now().Add(time.Second))
		if _, err := conn.Write([]byte("ok")); err != nil {
			t.Fatal(err)
		}
		var reply [2]byte
		if _, err := io.ReadFull(conn, reply[:]); err != nil || string(reply[:]) != "ok" {
			t.Errorf("echo after refresh: %q, %v", reply, err)
		}
	}
	for i, want := range []string{"sid-1", "sid-1", "sid-2", "sid-2"} {
		select {
		case got := <-handshakes:
			if got != want {
				t.Fatalf("handshake %d SID = %q, want %q", i, got, want)
			}
		default:
			t.Fatalf("missing handshake %d", i)
		}
	}
}

func TestTunnelIdentityRejectionReportsSigningStateWithoutSecrets(t *testing.T) {
	node := startMockTCPTunnelServer(t, func(c net.Conn) {
		readTunnelHandshake(t, bufio.NewReader(c))
		writeTunnelAuthReply(t, c, `{"code":10000030,"message":"invalid deviceId=private-device xRequestSig=private-signature"}`)
	})
	for _, tc := range []struct {
		negotiated bool
		want       string
	}{
		{true, "已使用登录协商的签名密钥"},
		{false, "未收到完整签名参数"},
	} {
		sess := newTestTunnelSession(node, false)
		sess.negotiatedSignKey = tc.negotiated
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		conn, err := sess.DialContext(ctx, "tcp", "10.0.0.10:443")
		cancel()
		sess.Close()
		if conn != nil {
			conn.Close()
			t.Fatal("expected the node to reject the connection")
		}
		if err == nil || errors.Is(err, ErrSessionExpired) || !strings.Contains(err.Error(), "10000030") ||
			!strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "private") {
			t.Fatalf("unexpected error for negotiated=%t: %v", tc.negotiated, err)
		}
	}
}

func TestDialTCPTunnelReturnsErrSessionExpiredWithoutExiting(t *testing.T) {
	for _, code := range []int{10000004, 75500002} {
		nodeAddr := startMockTCPTunnelServer(t, func(c net.Conn) {
			r := bufio.NewReader(c)
			readTunnelHandshake(t, r)
			writeTunnelAuthReply(t, c, `{"code":`+string([]byte{
				byte('0' + (code/10000000)%10),
				byte('0' + (code/1000000)%10),
				byte('0' + (code/100000)%10),
				byte('0' + (code/10000)%10),
				byte('0' + (code/1000)%10),
				byte('0' + (code/100)%10),
				byte('0' + (code/10)%10),
				byte('0' + code%10),
			})+`,"message":"invalid session"}`)
		})

		sess := newTestTunnelSession(nodeAddr, false)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		conn, err := sess.DialContext(ctx, "tcp", "10.0.0.10:80")
		cancel()
		if conn != nil {
			_ = conn.Close()
			t.Fatalf("code %d: expected nil conn", code)
		}
		if !errors.Is(err, ErrSessionExpired) {
			t.Fatalf("code %d: err = %v, want ErrSessionExpired", code, err)
		}
	}
}

func TestDialContextDNSExpiredReturnsErrSessionExpired(t *testing.T) {
	nodeAddr := startMockTCPTunnelServer(t, func(c net.Conn) {
		r := bufio.NewReader(c)
		readTunnelHandshake(t, r)
		writeTunnelAuthReply(t, c, `{"code":10000004,"message":"session kicked"}`)
	})

	sess := newTestTunnelSession(nodeAddr, false)
	sess.resources = append(sess.resources, resource{
		Resource: routing.Resource{
			AppID:     "app-dns",
			First:     netip.MustParseAddr("10.0.0.53"),
			Last:      netip.MustParseAddr("10.0.0.53"),
			FirstPort: 53,
			LastPort:  53,
			Protocol:  "tcp",
		},
		selector: client.DomainResource{AppID: "app-dns", NodeGroupID: "g1"},
	}, resource{
		Resource: routing.Resource{
			AppID:     "app-web",
			Domain:    "intranet.example.edu",
			FirstPort: 443,
			LastPort:  443,
			Protocol:  "tcp",
		},
		selector: client.DomainResource{AppID: "app-web", NodeGroupID: "g1", AddrPretend: false},
	})
	sess.resolver = &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			addr := &net.TCPAddr{IP: net.ParseIP("10.0.0.53"), Port: 53}
			sel, ok := sess.matchTCPIPResource(addr, true)
			if !ok {
				return nil, errors.New("dns resource not found")
			}
			conn, err := sess.dialTCPTunnel(resolve.WithIgnoreTCPPrefL3(ctx), sel, "", addr)
			if errors.Is(err, ErrSessionExpired) {
				markDNSExpired(ctx)
			}
			return conn, err
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, err := sess.DialContext(ctx, "tcp", "intranet.example.edu:443")
	if conn != nil {
		_ = conn.Close()
		t.Fatal("expected nil conn when DNS tunnel session expired")
	}
	if !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("err = %v, want ErrSessionExpired", err)
	}
}

func TestDialTCPTunnelZeroRTTDataExchange(t *testing.T) {
	nodeAddr := startMockTCPTunnelServer(t, func(c net.Conn) {
		r := bufio.NewReader(c)
		readTunnelHandshake(t, r)
		writeTunnelAuthReply(t, c, `{"code":0,"message":"ok"}`)
		// SOCKS5 reply: ver=0x05, status=0x00, reuse=0x01, atyp=0x01, ip(4), port(2)
		if _, err := c.Write([]byte{0x05, 0x00, 0x01, 0x01, 127, 0, 0, 1, 0, 80}); err != nil {
			return
		}
		var frameHdr [4]byte
		if _, err := io.ReadFull(r, frameHdr[:]); err != nil {
			return
		}
		n := int(binary.BigEndian.Uint16(frameHdr[2:4]))
		payload := make([]byte, n)
		if _, err := io.ReadFull(r, payload); err != nil {
			return
		}
		reply := make([]byte, 4+len(payload))
		reply[0] = 0x01
		binary.BigEndian.PutUint16(reply[2:4], uint16(len(payload)))
		copy(reply[4:], payload)
		_, _ = c.Write(reply)
		_, _ = c.Write([]byte{0x01, 0x01, 0x00, 0x00})
	})

	sess := newTestTunnelSession(nodeAddr, true)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, err := sess.DialContext(ctx, "tcp", "10.0.0.10:80")
	if err != nil {
		t.Fatalf("DialContext: %v", err)
	}
	defer conn.Close()

	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	buf := make([]byte, 16)
	n, err := conn.Read(buf)
	if err != nil || string(buf[:n]) != "ping" {
		t.Fatalf("Read = %q, %v; want %q", string(buf[:n]), err, "ping")
	}
	if _, err := conn.Read(buf); !errors.Is(err, io.EOF) {
		t.Fatalf("second Read = %v, want io.EOF", err)
	}
}

func TestMatchTCPIPResourcePrefersNonL3UnlessIgnored(t *testing.T) {
	sess := &Session{
		resources: []resource{
			{
				Resource: routing.Resource{
					AppID:     "tcp-app",
					First:     netip.MustParseAddr("10.0.0.1"),
					Last:      netip.MustParseAddr("10.0.0.255"),
					FirstPort: 1,
					LastPort:  65535,
					Protocol:  "tcp",
				},
				selector: client.DomainResource{AppID: "tcp-app", EnableTCPPrefL3: false},
			},
			{
				Resource: routing.Resource{
					AppID:     "l3-app",
					First:     netip.MustParseAddr("10.0.0.53"),
					Last:      netip.MustParseAddr("10.0.0.53"),
					FirstPort: 53,
					LastPort:  53,
					Protocol:  "tcp",
				},
				selector: client.DomainResource{AppID: "l3-app", EnableTCPPrefL3: true},
			},
			{
				Resource: routing.Resource{
					AppID:     "l3-only",
					First:     netip.MustParseAddr("10.0.1.53"),
					Last:      netip.MustParseAddr("10.0.1.53"),
					FirstPort: 53,
					LastPort:  53,
					Protocol:  "tcp",
				},
				selector: client.DomainResource{AppID: "l3-only", EnableTCPPrefL3: true},
			},
		},
	}
	bothAddr := &net.TCPAddr{IP: net.ParseIP("10.0.0.53"), Port: 53}
	sel, ok := sess.matchTCPIPResource(bothAddr, false)
	if !ok || sel.AppID != "tcp-app" {
		t.Fatalf("both ignore=false: got (%+v, %v), want tcp-app", sel, ok)
	}
	sel, ok = sess.matchTCPIPResource(bothAddr, true)
	if !ok || sel.AppID != "tcp-app" {
		t.Fatalf("both ignore=true: got (%+v, %v), want tcp-app", sel, ok)
	}

	l3OnlyAddr := &net.TCPAddr{IP: net.ParseIP("10.0.1.53"), Port: 53}
	if sel, ok := sess.matchTCPIPResource(l3OnlyAddr, false); ok {
		t.Fatalf("l3-only ignore=false: got (%+v, %v), want false", sel, ok)
	}
	sel, ok = sess.matchTCPIPResource(l3OnlyAddr, true)
	if !ok || sel.AppID != "l3-only" {
		t.Fatalf("l3-only ignore=true: got (%+v, %v), want l3-only", sel, ok)
	}
}
