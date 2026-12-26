package vpn

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mythologyli/zju-connect/client/atrust"
	"github.com/mythologyli/zju-connect/client/atrust/auth"
)

// The tunnel must sign with the key negotiated at login, not a random one.
func TestLoginSignKeyReachesTunnelClient(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/authConfig"):
			_, _ = w.Write([]byte(`{"code":0,"data":{"isLogin":1,"antiMITMAttackData":{"enable":1,"antiMITMRequest":true,"devicePubKeyMod":"ABCD","devicePubKeyExp":"65537","challenge":"abc"}}}`))
		default:
			_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
		}
	}))
	defer server.Close()
	host := strings.TrimPrefix(server.URL, "https://")
	s := newATrustPwdSession(host, nil, nil)
	s.httpClient.Jar.SetCookies(&url.URL{Scheme: "https", Host: host}, []*http.Cookie{{Name: "sid", Value: "test", Path: "/"}})
	if _, err := s.authConfig(context.Background()); err != nil {
		t.Fatal(err)
	}
	result, err := s.finishLogin(context.Background(), "tester")
	if err != nil {
		t.Fatal(err)
	}
	want := deriveTestSignKey("ABCD", "65537", "abc")
	client := atrust.NewClient(atrust.ClientOptions{Session: result.sessionOptions()})
	defer client.Close()
	if got, err := hex.DecodeString(client.SignKey); err != nil || string(got) != string(want) {
		t.Fatalf("tunnel SignKey = %q, want %X (err %v)", client.SignKey, want, err)
	}
}

func TestLoginSignKeyFollowsAntiMITMConfig(t *testing.T) {
	for _, tc := range []struct {
		name     string
		anti     string
		wantSign bool
		wantErr  bool
	}{
		{
			name:     "enabled",
			anti:     `,"antiMITMAttackData":{"enable":1,"antiMITMRequest":true,"devicePubKeyMod":"ABCD","devicePubKeyExp":"65537","challenge":"abc"}`,
			wantSign: true,
		},
		{
			name:     "disabled without a challenge",
			anti:     `,"antiMITMAttackData":{"enable":0}`,
			wantSign: false,
		},
		{
			name:     "disabled with a challenge",
			anti:     `,"antiMITMAttackData":{"enable":"0","devicePubKeyMod":"ABCD","devicePubKeyExp":"65537","challenge":"abc","ticket":"unused"}`,
			wantSign: true,
		},
		{
			name:     "no switch with a challenge",
			anti:     `,"antiMITMAttackData":{"devicePubKeyMod":"ABCD","devicePubKeyExp":"65537","challenge":"abc"}`,
			wantSign: true,
		},
		{
			name: "incomplete challenge",
			anti: `,"antiMITMAttackData":{"enable":0,"devicePubKeyMod":"ABCD","devicePubKeyExp":"65537","challenge":" "}`,
		},
		{
			name:    "required check missing signing parameters",
			anti:    `,"antiMITMAttackData":{"enable":1,"ticket":"test-ticket"}`,
			wantErr: true,
		},
		{name: "no signing data"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/authConfig") {
					_, _ = io.WriteString(w, `{"code":0,"data":{"isLogin":1,"csrfToken":"csrf-1"`+tc.anti+`}}`)
					return
				}
				if r.URL.Path != "/controller/v1/user/clientResource" {
					t.Errorf("unexpected request %s", r.URL.Path)
				}
				_, _ = io.WriteString(w, `{"code":0,"data":{}}`)
			}))
			defer server.Close()
			host := strings.TrimPrefix(server.URL, "https://")
			s := newATrustPwdSession(host, nil, nil)
			s.httpClient.Jar.SetCookies(&url.URL{Scheme: "https", Host: host}, []*http.Cookie{{Name: "sid", Value: "test", Path: "/"}})
			_, err := s.authConfig(t.Context())
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), "校验参数") || s.hasTunnelSignKey {
					t.Fatalf("incomplete anti-MITM challenge: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			result, err := s.finishLogin(context.Background(), "tester")
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantSign {
				want := strings.ToUpper(hex.EncodeToString(deriveTestSignKey("ABCD", "65537", "abc")))
				if result.SignKey != want {
					t.Fatalf("SignKey = %q, want %q", result.SignKey, want)
				}
			} else if result.SignKey != "" {
				t.Fatal("missing signing parameters must not pin a tunnel key")
			}
		})
	}
}

func TestTunnelSignKeyAcrossAuthConfigUpdates(t *testing.T) {
	const initial = `{"enable":1,"antiMITMRequest":true,"devicePubKeyMod":"ABCD","devicePubKeyExp":"65537","challenge":"abc"}`
	const rotated = `{"enable":1,"antiMITMRequest":true,"devicePubKeyMod":"ABCD","devicePubKeyExp":"65537","challenge":"def"}`
	for _, tc := range []struct {
		name    string
		purpose authConfigPurpose
		next    string
		want    string
	}{
		{"SMS returns flags only", configSecondary, `{"enable":1,"antiMITMRequest":true}`, "abc"},
		{"callback omits signing data", configCallback, `null`, "abc"},
		{"SMS negotiates another key", configSecondary, rotated, "def"},
		{"new login starts without signing data", configLogin, `null`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				anti := initial
				if calls.Add(1) > 1 {
					anti = tc.next
				}
				fmt.Fprintf(w, `{"code":0,"data":{"antiMITMAttackData":%s}}`, anti)
			}))
			defer server.Close()
			s := newATrustPwdSession(server.Listener.Addr().String(), nil, nil)
			defer s.httpClient.CloseIdleConnections()
			if _, err := s.authConfig(t.Context()); err != nil {
				t.Fatal(err)
			}
			if _, err := s.authConfigWith(t.Context(), tc.purpose); err != nil {
				t.Fatal(err)
			}
			if s.hasTunnelSignKey != (tc.want != "") ||
				tc.want != "" && !slices.Equal(s.signKey, deriveTestSignKey("ABCD", "65537", tc.want)) {
				t.Error("unexpected tunnel signing key after authConfig update")
			}
		})
	}
}

func requireSPATLS(t *testing.T) *tls.Config {
	t.Helper()
	return &tls.Config{GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		if !slices.Contains(hello.Extensions, uint16(spaTLSExtensionType)) {
			t.Error("missing SPA extension in TLS handshake")
			return nil, fmt.Errorf("SPA required")
		}
		return nil, nil
	}}
}

func readTestVIPRequest(t *testing.T, r io.Reader) bool {
	t.Helper()
	var header [7]byte
	if _, err := io.ReadFull(r, header[:]); err != nil || !slices.Equal(header[:5], []byte{5, 1, 0xd0, 0x53, 0}) {
		t.Errorf("invalid VIP request header: %v", err)
		return false
	}
	authLen := int(binary.BigEndian.Uint16(header[5:]))
	request := make([]byte, authLen+10)
	if _, err := io.ReadFull(r, request); err != nil {
		t.Errorf("read VIP request: %v", err)
		return false
	}
	var auth struct{ SID string }
	if json.Unmarshal(request[:authLen], &auth) != nil || auth.SID != "sid-1" ||
		!slices.Equal(request[authLen:], []byte{5, 4, 0, 1, 0, 0, 0, 0, 0, 0}) {
		t.Error("invalid VIP request or stale SID")
		return false
	}
	return true
}

func startSignedTunnelNode(t *testing.T, wantKey []byte, config *tls.Config) string {
	t.Helper()
	return startMockTCPTunnelServerTLS(t, config, func(c net.Conn) {
		reader := bufio.NewReader(c)
		head, err := reader.Peek(3)
		if err != nil {
			return
		}
		switch {
		case head[1] == 0x01 && head[2] == 0xD0:
			if !readTestVIPRequest(t, reader) {
				return
			}
			authReply := []byte(`{"code":0,"message":"OK"}`)
			response := []byte{0x05, 0xD0, 0x53, 0x00, byte(len(authReply) >> 8), byte(len(authReply))}
			response = append(response, authReply...)
			response = append(response, 0x05, 0x00, 0x7F, 0x01, 10, 249, 8, 102, 0x00, 0x00)
			if _, err := c.Write(response); err != nil {
				t.Errorf("write IP response: %v", err)
			}
		case head[1] == 0x01 && head[2] == 0x81:
			var req tcpTunnelAuthRequest
			if err := json.Unmarshal(readTunnelHandshake(t, reader), &req); err != nil {
				t.Errorf("parse tunnel request: %v", err)
				return
			}
			signature := req.XRequestSig
			req.XRequestSig = ""
			unsigned, err := json.Marshal(req)
			if err != nil {
				t.Errorf("marshal unsigned request: %v", err)
				return
			}
			if req.SID != "sid-1" {
				writeTunnelAuthReply(t, c, `{"code":10000004,"message":"invalid SID"}`)
				return
			}
			if req.DeviceID != "dev-1" || !strings.EqualFold(signature, atrustHMAC(wantKey, unsigned)) {
				writeTunnelAuthReply(t, c, `{"code":10000030,"message":"sig or deviceId verify failed"}`)
				return
			}
			writeTunnelAuthReply(t, c, `{"code":0}`)
			// Send application data only after the node accepts the signed request.
			_, _ = c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 80, 'O', 'K'})
		default:
			t.Errorf("unexpected tunnel request prefix: % x", head)
		}
	})
}

func signedTunnelResources(nodeAddr string) string {
	return `{"code":0,"data":{"appList":{"data":{"appInfo":[{"apps":[{"ID":"app-ip","NodeGroupID":"g1","AccessModel":"L3VPN","AddressList":[{"Protocol":"tcp","Port":"80","Host":"10.0.0.1"}]}]}],"config":{"nodeGroupConf":{"majorNodeGroup":{"ID":"g1"},"nodeGroupList":[{"ID":"g1","addressInfo":[{"Address":"` + nodeAddr + `","Type":"wan"}]}]}}}}}}`
}

// The tunnel must sign with the key negotiated at login, not a random one.
func TestConnectPassesAntiMITMSignKeyToTunnel(t *testing.T) {
	wantKey := deriveTestSignKey("ABCD", "65537", "abc")
	nodeAddr := startSignedTunnelNode(t, wantKey, &tls.Config{})

	gateway := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/public/manifest":
			_, _ = io.WriteString(w, `{"code":0,"data":{}}`)
		case "/passport/v1/public/authConfig":
			if cookie, err := r.Cookie("sid"); err != nil || cookie.Value != "sid-1" {
				t.Errorf("authConfig missing restored SID: %v", err)
			}
			_, _ = io.WriteString(w, `{"code":0,"data":{"isLogin":1,"csrfToken":"csrf-1","antiMITMAttackData":{"enable":1,"antiMITMRequest":true,"devicePubKeyMod":"ABCD","devicePubKeyExp":"65537","challenge":"abc"}}}`)
		case "/passport/v1/user/onlineInfo":
			_, _ = io.WriteString(w, `{"code":0,"data":{"username":"alice"}}`)
		case "/controller/v1/user/clientResource":
			_, _ = io.WriteString(w, signedTunnelResources(nodeAddr))
		default:
			http.NotFound(w, r)
		}
	}))
	defer gateway.Close()

	gatewayURL, _, err := ParseGateway(gateway.URL)
	if err != nil {
		t.Fatal(err)
	}
	resume, err := json.Marshal(auth.ClientAuthData{
		DeviceID: "dev-1",
		Cookies:  []auth.Cookie{{Host: gatewayURL.Host, Scheme: "https", Name: "sid", Value: "sid-1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	sess, err := Connect(ctx, Settings{Gateway: gateway.URL, Method: "auth/psw", ResumeOnly: true, Resume: resume}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if got := sess.client.SignKey; got != strings.ToUpper(hex.EncodeToString(wantKey)) {
		t.Fatalf("client SignKey = %q, want login-negotiated key", got)
	}
	conn, err := sess.DialContext(ctx, "tcp", "10.0.0.1:80")
	if err != nil {
		t.Fatalf("tunnel dial with negotiated SignKey failed: %v", err)
	}
	_ = conn.Close()
}

func TestConnectSignsFirstTunnelAfterSecondaryAuth(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	loginKey := deriveTestSignKey("ABCD", "65537", "abc")
	const csrfOnly = `{"csrfToken":"csrf-2"}`
	const rotated = `{"csrfToken":"csrf-2","antiMITMAttackData":{"enable":0,"devicePubKeyMod":"ABCD","devicePubKeyExp":"65537","challenge":"def"}}`
	for _, tc := range []struct {
		name, next, kind string
		enable           int
		secondaryConfig  string
		tunnelChallenge  string
		spa              string
	}{
		{"SMS with partial secondary config", "auth/sms", "sms", 1, csrfOnly, "abc", ""},
		{"SMS with authId and CSRF refresh only", "auth/authCheck", "sms", 0, csrfOnly, "abc", ""},
		{"SMS with authId and a new signing challenge", "auth/authCheck", "sms", 1, rotated, "def", ""},
		{"TOTP with signing parameters and no extra check", "auth/token", "totp", 0, csrfOnly, "abc", ""},
		{"TOTP with anti-MITM enabled", "auth/token", "totp", 1, csrfOnly, "abc", ""},
		{"SPA and SMS", "auth/sms", "sms", 1, csrfOnly, "abc", "fc14116030915409"},
		{"SPA and TOTP", "auth/token", "totp", 0, csrfOnly, "abc", "j7vU-uv2V-GrJu"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := &tls.Config{}
			if tc.spa != "" {
				config = requireSPATLS(t)
				if tc.kind == "sms" {
					config.MaxVersion = tls.VersionTLS12
				}
			}
			node := startSignedTunnelNode(t, deriveTestSignKey("ABCD", "65537", tc.tunnelChallenge), config)
			var manifests, submissions atomic.Int32
			gateway := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/public/manifest":
					manifests.Add(1)
					if r.Method != http.MethodGet || r.Header.Get("Cookie") != "" || r.Header.Get("x-csrf-token") != "" {
						t.Error("manifest should be a public GET")
					}
					http.SetCookie(w, &http.Cookie{Name: "sid", Value: "unrelated", Path: "/"})
					io.WriteString(w, `{"code":0,"data":{}}`)
				case "/passport/v1/public/phoneNumber", "/controller/v1/public/endpointStrategy":
					io.WriteString(w, `{"code":0,"data":{}}`)
				case "/passport/v1/public/authConfig":
					if r.URL.Query().Get("mod") == "1" {
						fmt.Fprintf(w, `{"code":0,"data":%s}`, tc.secondaryConfig)
						return
					}
					fmt.Fprintf(w, `{"code":0,"data":{"isLogin":0,"pubKey":%q,"pubKeyExp":"%d","authServerInfoList":[{"authType":"auth/psw","loginDomain":"local"}],"antiMITMAttackData":{"enable":%d,"antiMITMRequest":true,"devicePubKeyMod":"ABCD","devicePubKeyExp":"65537","challenge":"abc"}}}`, key.N.Text(16), key.E, tc.enable)
				case "/passport/v1/auth/psw":
					fmt.Fprintf(w, `{"code":0,"data":{"ticket":"test-ticket","nextService":%q}}`, tc.next)
				case "/passport/v1/auth/authCheck":
					io.WriteString(w, `{"code":0,"data":{"nextService":"auth/sms","nextServiceList":[{"authType":"auth/sms","authId":"sms-1"}]}}`)
				case "/controller/v1/public/reportEnv":
					raw, err := io.ReadAll(r.Body)
					var report struct {
						DeviceID string `json:"deviceId"`
					}
					if err != nil || json.Unmarshal(raw, &report) != nil || report.DeviceID != "dev-1" ||
						r.Header.Get("X-Request-Sig") != atrustHMAC(loginKey, append([]byte(r.URL.RequestURI()), raw...)) {
						t.Error("invalid pre-login device or signature")
					}
					io.WriteString(w, `{"code":0}`)
				case "/passport/v1/auth/sms", "/passport/v1/auth/token":
					// The authId flow refreshes the configuration before sending the SMS.
					if tc.next == "auth/authCheck" && r.Method == http.MethodGet &&
						(r.URL.Query().Get("authId") != "sms-1" || r.Header.Get("x-csrf-token") != "csrf-2") {
						t.Error("SMS sent without the authId or refreshed CSRF token")
					}
					if r.Method == http.MethodPost {
						submissions.Add(1)
						if tc.kind == "sms" && r.Header.Get("x-csrf-token") != "csrf-2" {
							t.Error("secondary CSRF token not applied")
						}
						http.SetCookie(w, &http.Cookie{Name: "sid", Value: "sid-1", Path: "/"})
					}
					io.WriteString(w, `{"code":0,"data":{}}`)
				case "/passport/v1/user/onlineInfo":
					io.WriteString(w, `{"code":0,"data":{"username":"alice"}}`)
				case "/controller/v1/user/clientResource":
					w.Header().Set("Connection", "close")
					io.WriteString(w, signedTunnelResources(node))
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			gateway.TLS = config
			gateway.StartTLS()
			defer gateway.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			prompts := 0
			sess, err := Connect(ctx, Settings{
				Gateway: gateway.URL, Method: "auth/psw", Username: "alice", Password: "test",
				Resume: []byte(`{"device_id":"dev-1"}`), SPA: tc.spa,
			}, func(_ context.Context, ch Challenge) (Answer, error) {
				prompts++
				if ch.CodeKind != tc.kind {
					t.Fatalf("challenge = %q, want %q", ch.CodeKind, tc.kind)
				}
				return Answer{Text: "012345"}, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			defer sess.Close()
			if manifests.Load() != 1 {
				t.Fatalf("manifest requests = %d, want 1", manifests.Load())
			}
			if prompts != 1 || submissions.Load() != 1 {
				t.Fatalf("secondary authentication prompts = %d, submissions = %d, want one each", prompts, submissions.Load())
			}
			// A rejected first request used to invalidate the SID on the next one.
			deadline, _ := ctx.Deadline()
			for attempt := 1; attempt <= 2; attempt++ {
				conn, err := sess.DialContext(ctx, "tcp", "10.0.0.1:80")
				if err != nil {
					t.Fatalf("application request %d: %v", attempt, err)
				}
				if err := conn.SetReadDeadline(deadline); err != nil {
					conn.Close()
					t.Fatal(err)
				}
				var response [2]byte
				_, err = io.ReadFull(conn, response[:])
				conn.Close()
				if err != nil || string(response[:]) != "OK" {
					t.Fatalf("application response %d = %q, err = %v", attempt, response, err)
				}
			}
		})
	}
}
