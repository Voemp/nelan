package vpn

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mythologyli/zju-connect/client/atrust"
	"github.com/mythologyli/zju-connect/client/atrust/auth"
)

func TestConnectSPAResumeManifest(t *testing.T) {
	const plain = `{"code":0,"data":{}}`
	const zeroRTT = `{"code":0,"data":{"capacities":{"zeroRTT":{"version":"1"}},"options":{"tun0rtt":{"enable":true}}}}`
	for _, tc := range []struct {
		name, cached, reply, want string
	}{
		{"refresh cached capabilities", plain, zeroRTT, zeroRTT},
		{"disable stale zero RTT", zeroRTT, plain, plain},
		{"gateway unavailable", zeroRTT, "", zeroRTT},
		{"invalid response", plain, "not JSON", plain},
		{"no valid manifest", "", "", ""},
		{"reject cached error", `{"code":1}`, "not JSON", ""},
		{"reject null manifest", "null", "null", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := startSignedTunnelNode(t, nil, requireSPATLS(t))
			gateway := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/passport/v1/public/authConfig":
					if sid, err := r.Cookie("sid"); err != nil || sid.Value != "saved" {
						t.Error("missing restored SID")
					}
					io.WriteString(w, `{"code":0,"data":{"isLogin":1}}`)
				case "/passport/v1/user/onlineInfo":
					io.WriteString(w, `{"code":0,"data":{"username":"alice"}}`)
				case "/controller/v1/user/clientResource":
					http.SetCookie(w, &http.Cookie{Name: "sid", Value: "sid-1", Path: "/"})
					io.WriteString(w, strings.Replace(signedTunnelResources(node), `"Type":"wan"`, `"Type":"lan"`, 1))
				case "/public/manifest":
					if tc.reply == "" {
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					io.WriteString(w, tc.reply)
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			gateway.TLS = requireSPATLS(t)
			gateway.StartTLS()
			defer gateway.Close()
			resume, err := json.Marshal(auth.ClientAuthData{
				DeviceID: "dev-1", ServerVersionInfo: json.RawMessage(tc.cached),
				Cookies: []auth.Cookie{{Host: gateway.Listener.Addr().String(), Scheme: "https", Name: "sid", Value: "saved"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var saved auth.ClientAuthData
			sess, err := Connect(ctx, Settings{
				Gateway: gateway.URL, Method: "auth/psw", SPA: "fc14116030915409", Resume: resume, ResumeOnly: true,
				Save: func(data []byte) error { return json.Unmarshal(data, &saved) },
			}, nil)
			if sess != nil {
				defer sess.Close()
			}
			if tc.want == "" {
				wantErr := "网关信息"
				if tc.reply == "" {
					wantErr = "HTTP 503"
				}
				if err == nil || !strings.Contains(err.Error(), wantErr) || sess != nil || saved.DeviceID != "" {
					t.Fatalf("unexpected result without valid manifest: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if string(saved.ServerVersionInfo) != tc.want || sess.zeroRTT != (tc.want == zeroRTT) {
				t.Fatalf("manifest = %s, zeroRTT = %v", saved.ServerVersionInfo, sess.zeroRTT)
			}
			if saved.DeviceID != "dev-1" || len(saved.Cookies) != 1 || saved.Cookies[0].Value != "sid-1" ||
				sess.currentSID() != "sid-1" || sess.negotiatedSignKey || len(sess.client.SignKey) != 64 {
				t.Error("lost session identity, rotated SID or fallback signing key")
			}
		})
	}
}

func TestSPAManifestCancellationIgnoresCache(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	gateway := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancel()
		<-r.Context().Done()
	}))
	gateway.TLS = requireSPATLS(t)
	gateway.StartTLS()
	defer gateway.Close()
	spa, err := newSPADialer("fc14116030915409", "dev-1", (&net.Dialer{}).DialContext)
	if err != nil {
		t.Fatal(err)
	}
	s := newATrustPwdSession(gateway.Listener.Addr().String(), spa.DialContext, nil)
	defer s.httpClient.CloseIdleConnections()
	s.serverVersionInfo = json.RawMessage(`{"code":0,"data":{}}`)
	if body, err := s.spaManifest(ctx); !errors.Is(err, context.Canceled) || body != nil {
		t.Fatalf("canceled manifest = %s, error = %v", body, err)
	}
}

func TestSPAProbeSameTick(t *testing.T) {
	missing := spaProbeResult{}
	fast := spaProbeResult{reachable: true}
	slow := spaProbeResult{reachable: true, score: time.Millisecond}
	if !fast.betterThan(missing) || !fast.betterThan(slow) {
		t.Fatal("a successful zero-duration probe must remain eligible")
	}
	if missing.betterThan(fast) || missing.betterThan(missing) || slow.betterThan(fast) || fast.betterThan(fast) {
		t.Fatal("failed probes and ties must not replace the current best node")
	}
}

func TestSPATunnelSelectsReachableNodes(t *testing.T) {
	node := startSignedTunnelNode(t, nil, requireSPATLS(t))
	transport, err := newGatewayTransport("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	var flaky, missing atomic.Int32
	s := &Session{
		client:   atrust.NewClient(atrust.ClientOptions{Session: atrust.SessionOptions{SID: "sid-1", DeviceID: "dev-1"}}),
		underlay: transport,
		dialUnderlay: func(ctx context.Context, network, address string) (net.Conn, error) {
			switch address {
			case "flaky.example:441":
				if flaky.Add(1) == 1 {
					return nil, net.ErrClosed
				}
			case "missing.example:441":
				if missing.Add(1) == 1 {
					<-ctx.Done()
					return nil, ctx.Err()
				}
				return nil, net.ErrClosed
			case "controller.example:441", "lan.example:8443":
			default:
				t.Errorf("unexpected node %q", address)
				return nil, net.ErrClosed
			}
			raw, err := transport.DialContext(ctx, network, node)
			if err != nil {
				return nil, err
			}
			return &spaConn{Conn: raw, seed: "fc14116030915409"}, nil
		},
	}
	defer s.Close()
	raw := []byte(`{"data":{"appList":{"data":{"config":{"nodeGroupConf":{
		"majorNodeGroup":{"ID":"main"},"nodeGroupList":[
			{"ID":"main","addressInfo":[
				{"Type":"wan","Address":"flaky.example"},{"Type":"wan","Address":"{{sdpcHost}}"},
				{"Type":"lan","Address":"unused.example"},{"Type":"wan","Address":":441"}]},
			{"ID":"other","addressInfo":[
				{"Type":"wan","Address":"missing.example"},{"Type":"lan","Address":"lan.example:8443"}]}
		]}}}}}}`)
	ctx, cancel := context.WithTimeout(t.Context(), 7*time.Second)
	defer cancel()
	if err := s.setupSPATunnel(ctx, "controller.example", raw); err != nil {
		t.Fatal(err)
	}
	if s.client.BestNodes["main"] != "controller.example:441" || s.client.BestNodes["other"] != "lan.example:8443" ||
		flaky.Load() != 3 || missing.Load() != 3 {
		t.Fatalf("chosen nodes = %v, probe counts = %d, %d", s.client.BestNodes, flaky.Load(), missing.Load())
	}
}

func TestSPAVIPFailures(t *testing.T) {
	for _, tc := range []struct {
		name, reply string
		expired     bool
	}{
		{"rejected SID", `{"code":10000004,"message":"sid=private"}`, true},
		{"invalid address type", `{"code":0}`, false},
		{"canceled waiting for reply", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			node := startMockTCPTunnelServerTLS(t, requireSPATLS(t), func(c net.Conn) {
				if !readTestVIPRequest(t, c) {
					return
				}
				if tc.reply == "" {
					cancel()
					_, _ = io.Copy(io.Discard, c)
					return
				}
				reply := append([]byte{5, 0xd0, 0x53, 0, 0, byte(len(tc.reply))}, tc.reply...)
				_, _ = c.Write(append(reply, 5, 0, 0, 4, 0, 0, 0, 0, 0, 0))
			})
			spa, err := newSPADialer("fc14116030915409", "dev-1", (&net.Dialer{}).DialContext)
			if err != nil {
				t.Fatal(err)
			}
			s := &Session{client: atrust.NewClient(atrust.ClientOptions{Session: atrust.SessionOptions{SID: "sid-1"}}), dialUnderlay: spa.DialContext}
			defer s.Close()
			ip, err := s.requestSPAVIP(ctx, node)
			if err == nil || ip != nil || errors.Is(err, ErrSessionExpired) != tc.expired || strings.Contains(err.Error(), "private") {
				t.Fatalf("VIP response = %v, error = %v", ip, err)
			}
			if tc.reply == "" && ctx.Err() != context.Canceled {
				t.Fatalf("unexpected cancellation: %v", ctx.Err())
			}
		})
	}
}

func TestSPAResourceRouting(t *testing.T) {
	var data atrust.ClientResource
	err := json.Unmarshal([]byte(`{"data":{
		"appList":{"data":{"appInfo":[{"apps":[
			{"ID":"ip","NodeGroupID":"main","AccessModel":"L3VPN","AddressList":[
				{"Protocol":"tcp","Port":"52-54","Host":"10.0.0.1/24"},
				{"Protocol":"all","Port":"80","Host":"10.1.0.2-10.1.0.5"},
				{"Protocol":"tcp","Port":"80","Host":"10.1.0.5-10.1.0.2"},
				{"Protocol":"tcp","Port":"65536","Host":"10.1.0.6"},
				{"Protocol":"tcp","Port":"80","Host":"2001:db8::1"}]},
			{"ID":"web","NodeGroupID":"other","AccessModel":"L3VPN","addrPretend":false,"AddressList":[
				{"Protocol":"tcp","Port":"443","Host":"Web.example","IP":["10.1.2.3","::1"]}]},
			{"ID":"wild","AccessModel":"L3VPN","AddressList":[{"Protocol":"tcp","Port":"443","Host":"*.corp.example"}]},
			{"ID":"ignored","AccessModel":"web","AddressList":[{"Protocol":"tcp","Port":"80","Host":"10.0.0.9"}]}
		]}]}},
		"sdpPolicy":{"data":{"clientOption":{"dnsOptionV2":{"firstDNS":"10.0.0.53"}}}}
	}}`), &data)
	if err != nil {
		t.Fatal(err)
	}
	s := &Session{}
	s.loadSPAResources(&data)
	if !s.HasDNS() || len(s.resources) != 5 {
		t.Fatalf("DNS = %v, resources = %+v", s.HasDNS(), s.resources)
	}
	a, b, ip, web, wildcard := s.resources[0], s.resources[1], s.resources[2], s.resources[3], s.resources[4]
	if a.First.String() != "10.0.0.0" || a.Last.String() != "10.0.0.255" || a.FirstPort != 52 || a.LastPort != 54 ||
		b.First.String() != "10.1.0.2" || b.Last.String() != "10.1.0.5" || b.Protocol != "all" {
		t.Fatal("unexpected IP or port range")
	}
	if ip.First.String() != "10.1.2.3" || ip.First != ip.Last || ip.selector.NodeGroupID != "other" ||
		web.Domain != "web.example" || web.selector.AddrPretend || wildcard.Domain != "*.corp.example" || !wildcard.selector.AddrPretend {
		t.Fatal("unexpected domain routing")
	}
	if hosts := s.PublishedHosts()["web.example"]; len(hosts) != 1 || hosts[0] != ip.First {
		t.Fatalf("published hosts = %v", hosts)
	}
}
