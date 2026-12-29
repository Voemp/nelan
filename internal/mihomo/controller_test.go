package mihomo

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

func TestControllerStaysPrivate(t *testing.T) {
	c, err := newController()
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	if runtime.GOOS != "windows" {
		dir, err := os.Stat(filepath.Dir(c.socket))
		if err != nil || dir.Mode().Perm() != 0o700 {
			t.Fatal("control directory is not user-private")
		}
	}
	if c.http.Transport.(*http.Transport).Proxy != nil {
		t.Fatal("transport may use a proxy")
	}
	l, err := net.Listen("unix", c.socket)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "http://127.0.0.1:1/DO-NOT-LEAK", http.StatusTemporaryRedirect)
			return
		}
		t.Error("redirect was followed")
	})}
	go server.Serve(l)
	defer server.Close()
	err = c.request(t.Context(), http.MethodPut, "/redirect", map[string]string{"payload": "DO-NOT-LEAK"}, nil)
	if !errors.Is(err, ErrController) || !strings.Contains(err.Error(), "307") || calls.Load() != 1 || strings.Contains(err.Error(), "DO-NOT-LEAK") {
		t.Fatal("unsafe controller redirect behavior")
	}
}

func TestSnapshotProjection(t *testing.T) {
	httpClient := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		var body string
		switch req.URL.Path {
		case "/connections":
			body = `{"connections":[{"id":"tracker-1","rule":"ProcessPath","rulePayload":"/home/DO-NOT-LEAK/tool","metadata":{"sourceIP":"127.0.0.1","sourcePort":"30000","inboundUser":"DO-NOT-LEAK","host":"https://DO-NOT-LEAK/","process":"tool","processPath":"/home/DO-NOT-LEAK/tool","sniffHost":"DO-NOT-LEAK"}}]}`
		case "/proxies":
			body = `{"proxies":{"local":{"name":"local","type":"Direct","alive":true,"history":[{"delay":8},{"delay":9}],"extra":{"https://DO-NOT-LEAK/":{}},"provider-name":"DO-NOT-LEAK"}}}`
		default:
			t.Fatalf("unexpected resource %s", req.URL.Path)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	e := &Engine{status: Status{Running: true}, current: &session{controller: &controller{http: httpClient}, ctx: t.Context()}}
	s, err := e.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(s)
	if err != nil || strings.Contains(string(data), "DO-NOT-LEAK") {
		t.Fatal("sensitive field included in snapshot")
	}
	if len(s.Connections) != 1 || s.Connections[0].Metadata.Process != "tool" || s.Proxies["local"].Delay != 9 {
		t.Fatal("lost required projection fields")
	}
}

func TestLocalProbeAddress(t *testing.T) {
	for addr, want := range map[string]string{
		"*": "127.0.0.1", "127.0.0.1": "127.0.0.1", "[::]": "::1", "[::1]": "::1", "192.0.2.2": "", "example.test": "",
	} {
		if got := (inbounds{AllowLAN: true, BindAddress: addr}).loopback(); got != want {
			t.Errorf("loopback(%q) got %q, want %q", addr, got, want)
		}
	}
	port := localPort(t)
	for _, bad := range []inbounds{{Mixed: 65536}, {Socks: -1}, {Port: port, Mixed: port}} {
		if err := bad.checkPorts(t.Context(), inbounds{}); !errors.Is(err, ErrListener) {
			t.Errorf("accepted invalid ports %+v", bad)
		}
	}
}
