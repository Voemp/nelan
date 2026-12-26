package vpn

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAntiMITMFailsClosedOnTamperedOrRejectedResponse(t *testing.T) {
	const (
		mod       = "mod123"
		exp       = "65537"
		challenge = "chal456"
	)
	signKey := deriveTestSignKey(mod, exp, challenge)

	for _, tc := range []struct {
		name    string
		code    any
		tamper  bool
		badSig  bool
		wantErr string
	}{
		{name: "valid", code: 0},
		{name: "quoted success", code: "0"},
		{name: "nonce mismatch", code: 0, tamper: true, wantErr: "nonce"},
		{name: "session not found", code: 10000004, wantErr: "10000004"},
		{name: "mitm rejection without nonce", code: 10000008, wantErr: "10000008"},
		{name: "other rejection with matching nonce", code: 12345, wantErr: "12345"},
		{name: "bad signature", code: 0, badSig: true, wantErr: "签名"},
		{name: "unverified rejection", code: 10000008, badSig: true, wantErr: "签名"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/passport/v1/public/authConfig":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"code": 0,
						"data": map[string]any{
							"isLogin": 0,
							"antiMITMAttackData": map[string]any{
								"enable":          1,
								"antiMITMRequest": false,
								"devicePubKeyMod": mod,
								"devicePubKeyExp": exp,
								"challenge":       challenge,
								"ticket":          `tk-"1`,
							},
						},
					})
				case "/controller/v1/public/antiMITMRequest":
					raw, err := io.ReadAll(r.Body)
					if err != nil {
						t.Errorf("read verification request: %v", err)
						return
					}
					mac := hmac.New(sha256.New, signKey)
					mac.Write([]byte(r.RequestURI))
					mac.Write(raw)
					want := strings.ToUpper(hex.EncodeToString(mac.Sum(nil)))
					for _, header := range []string{"X-Request-Sig", "X-Sdp-Signature"} {
						if r.Header.Get(header) != want {
							t.Errorf("missing or incorrect %s on antiMITMRequest", header)
						}
					}
					var req struct {
						Nonce  string `json:"nonce"`
						Ticket string `json:"ticket"`
					}
					if err := json.Unmarshal(raw, &req); err != nil {
						t.Errorf("invalid JSON payload: %v", err)
						http.Error(w, "bad json", http.StatusBadRequest)
						return
					}
					if req.Ticket != `tk-"1` {
						t.Errorf("ticket = %q, want escaped JSON round-trip", req.Ticket)
					}
					nonce := req.Nonce
					if tc.tamper {
						nonce = "TAMPERED"
					}
					reply := map[string]any{"code": tc.code}
					if tc.code != 10000008 {
						reply["data"] = map[string]any{"nonce": nonce}
					}
					body, _ := json.Marshal(reply)
					mac.Reset()
					mac.Write(body)
					sig := hex.EncodeToString(mac.Sum(nil))
					if tc.badSig {
						sig = strings.Repeat("0", len(sig))
					}
					w.Header().Set("X-Response-Sig", sig)
					_, _ = w.Write(body)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			sess := newATrustPwdSession(strings.TrimPrefix(srv.URL, "https://"), nil, nil)
			_, err := sess.authConfig(t.Context())
			if tc.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("authConfig err = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

func TestATrustNonceIsRandom64Hex(t *testing.T) {
	a, err := atrustNonce()
	if err != nil {
		t.Fatal(err)
	}
	b, err := atrustNonce()
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != 64 || len(b) != 64 || a == b {
		t.Fatalf("expected distinct 64-char hex nonces, got %q and %q", a, b)
	}
	if _, err := hex.DecodeString(a); err != nil {
		t.Fatalf("nonce is not valid hex: %v", err)
	}
}
