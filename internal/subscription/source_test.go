package subscription

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func local(text string) Source { return Source{ID: "a", Name: "工作", Text: text} }

func TestSourceFormatsAndPrivateErrors(t *testing.T) {
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	links := []string{
		"ss://" + b64("aes-128-gcm:p:@ss@a.example:443") + "#A",
		"ss://" + base64.RawURLEncoding.EncodeToString([]byte("aes-256-gcm:p@ss")) + "@a.example:443/?plugin=obfs-local%3Bobfs%3Dhttp#B",
		"vmess://" + b64(`{"ps":"C","id":"token","aid":0,"port":443,"add":"a.example","tls":"tls","net":"ws","host":"cdn","path":"/ws"}`),
		"vless://token@a.example:443?security=reality&pbk=key&sid=id&sni=cdn&type=grpc&serviceName=g#D",
		"trojan://a%40b@[::1]:8443?type=ws&path=%2F&allowInsecure=1#E",
		"hy2://pass@a.example:443?obfs=salamander&obfs-password=secret#F",
		"tuic://user:pass@a.example:443?alpn=h3#G",
		"socks5://a:b@127.0.0.1:1080#%E8%8A%82%E7%82%B9",
	}
	raw := strings.Join(links, "\r\n")
	for _, v := range []string{raw, b64(raw), base64.RawURLEncoding.EncodeToString([]byte(raw))} {
		batch, err := Prepare(t.Context(), []Source{local(v)}, nil)
		if err != nil {
			t.Fatal(err)
		}
		rep := batch.Reports[0]
		if rep.Format != URIList || rep.Insecure != 1 || !slices.Equal(rep.Names, []string{"A", "B", "C", "D", "E", "F", "G", "节点"}) {
			t.Fatalf("bad names or protocol count %+v", rep)
		}
		nodes := batch.feeds[0].input.nodes
		if field(nodes[0], "password") != "p:@ss" || field(nodes[1], "plugin") != "obfs" || field(value(nodes[2], "ws-opts"), "path") != "/ws" || field(value(nodes[3], "reality-opts"), "public-key") != "key" || field(nodes[4], "password") != "a@b" || field(nodes[5], "type") != "hysteria2" || field(nodes[6], "uuid") != "user" {
			t.Fatal("fields lost")
		}
	}
	for _, bad := range []string{"vless://SECRET@a:443?security=reality", "ss://SECRET", "garbage://SECRET", "trojan://SECRET@a:0", "vmess://SECRET", "proxies: [SECRET", "proxies: []\nproxies: SECRET", "proxies: []\n---\nSECRET", "proxies: [{type: ss, password: SECRET}]", "[]\n---\n[]"} {
		_, err := parse([]byte(bad))
		if err == nil || strings.Contains(err.Error(), "SECRET") {
			t.Fatalf("unsafe parse result: %v", err)
		}
	}
}

func TestPipelineOrderAndLimits(t *testing.T) {
	s := local(`proxies:
 - {name: "[01] JP 02", type: ss, host: a, port: 1}
 - {name: JP 01, type: ss, host: b, port: 1}
 - {name: JP 03, type: ss, host: b, port: 1}
 - {name: JP 04, type: ss, host: b, port: 1}
 - {name: HK 05, type: ss, host: c, port: 1}
script: "ignore me"`)
	s.Pipeline = `clean
keep ^JP
drop 04$
rename ^JP ([0-9]+)$ => 东京-$1
map host => server
when 02$ : set udp=true
dedupe
sort asc`
	b, err := Prepare(t.Context(), []Source{s}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rep := b.Reports[0]
	if rep.Input != 5 || rep.Output != 2 || len(rep.Steps) != 8 || rep.Steps[1].Excluded == "" || rep.Steps[6].Excluded == "" || !slices.Equal(rep.Names, []string{"东京-01", "东京-02"}) {
		t.Errorf("%+v", rep)
	}
	first, second := b.feeds[0].items[0].node, b.feeds[0].items[1].node
	if field(first, "server") != "b" || value(first, "udp") != nil || field(second, "udp") != "true" || field(second, "host") != "" || field(b.feeds[0].input.nodes[0], "name") != "[01] JP 02" {
		t.Fatal("changed wrong fields or input")
	}
	for _, script := range []string{"exec anything", "fetch https://SECRET", "rename [ => bad", "set foo=SECRET", "map password => name", "set port=65536", "set tls=maybe", strings.Repeat("clean\n", 33), "rename . => " + strings.Repeat("x", 256), "set server=test\nmap host => server"} {
		s.Pipeline = script
		_, err := Prepare(t.Context(), []Source{s}, nil)
		if err == nil || strings.Contains(err.Error(), "SECRET") {
			t.Fatalf("unsafe script result: %v", err)
		}
	}
}

func TestFetchPrivateAndBounded(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("followed cross-origin redirect") }))
	defer other.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer SECRET" {
			t.Error("authorization absent")
		}
		switch r.URL.Path {
		case "/quota":
			w.Header().Set("Subscription-Userinfo", "upload=10; download=20; total=100; expire=2000000000")
			fmt.Fprint(w, "proxies: [{name: Tokyo, type: ss}]")
		case "/jump":
			http.Redirect(w, r, other.URL, 302)
		case "/huge":
			fmt.Fprint(w, strings.Repeat("x", maxInput+1))
		default:
			http.Error(w, "SECRET", 403)
		}
	}))
	defer origin.Close()
	s := Source{ID: "a", Name: "工作", Authorization: "Bearer SECRET", URL: origin.URL + "/quota?token=SECRET"}
	batch, err := Prepare(t.Context(), []Source{s}, nil)
	if err != nil {
		t.Fatal(err)
	}
	u := batch.Reports[0].Usage
	if u.Total != 100 || u.Used != 30 || u.Expires.Unix() != 2000000000 {
		t.Errorf("%+v", u)
	}
	for _, raw := range []string{origin.URL + "/jump", origin.URL + "/huge", origin.URL + "/err", "http://not-loopback.example", "file:///config", "https://%zz"} {
		s.URL = raw + "?token=SECRET"
		if _, _, err = readSource(t.Context(), s, nil); err == nil || strings.Contains(err.Error(), "SECRET") {
			t.Fatalf("unsafe error: %v", err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Prepare(ctx, []Source{local("proxies: []")}, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("no cancel: %v", err)
	}
}
