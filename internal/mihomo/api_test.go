package mihomo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestActionsAreExplicit(t *testing.T) {
	e := New(t.TempDir(), "does-not-exist")
	ctx := t.Context()
	if _, err := e.Snapshot(ctx); !errors.Is(err, ErrNotRunning) {
		t.Fatal(err)
	}
	if err := e.Select(ctx, "g", "n"); !errors.Is(err, ErrNotRunning) {
		t.Fatal(err)
	}
	for _, id := range []string{"", ".", "..", "../", "a/b", "%2f", "?", "🕳"} {
		if err := e.Disconnect(ctx, id); !errors.Is(err, ErrArgument) {
			t.Fatalf("unsafe id %q: %v", id, err)
		}
	}
	for _, target := range []string{"", "file:///private", "ftp://127.0.0.1", "http://token@127.0.0.1", "http://", "http://127.0.0.1/#secret"} {
		if _, err := e.Delay(ctx, "DIRECT", target, time.Second); !errors.Is(err, ErrArgument) {
			t.Fatalf("unsafe target %q: %v", target, err)
		}
	}
	for _, timeout := range []time.Duration{-time.Second, 0, time.Microsecond, 32768 * time.Millisecond} {
		if _, err := e.Delay(ctx, "DIRECT", "http://127.0.0.1", timeout); !errors.Is(err, ErrArgument) {
			t.Fatalf("invalid timeout %v: %v", timeout, err)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestControllerForwardsExactPayloadAndSuppressesErrors(t *testing.T) {
	raw := "# 用户注释\r\nmode: rule\r\nunknown: &value 'DO-NOT-LEAK'\r\n"
	c := &controller{http: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != "PUT" || r.URL.RequestURI() != "/configs?force=true" || r.Header.Get("Content-Type") != "application/json" {
			t.Fatal("wrong reload request")
		}
		var body map[string]string
		if json.NewDecoder(r.Body).Decode(&body) != nil || !reflect.DeepEqual(body, map[string]string{"payload": raw}) {
			t.Fatal("YAML was reserialized or patched")
		}
		return &http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader(raw))}, nil
	})}}
	if err := c.reload(t.Context(), []byte(raw), inbounds{}); !errors.Is(err, ErrController) || strings.Contains(err.Error(), "DO-NOT-LEAK") {
		t.Fatal(err)
	}
	c.http.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) { return nil, errors.New("DO-NOT-LEAK") })
	if err := c.request(t.Context(), "GET", "/bad?url=DO-NOT-LEAK", nil, nil); err != ErrController {
		t.Fatal(err)
	}
}

func TestFailureProjection(t *testing.T) {
	for _, tc := range []struct{ input, kind, proxy, host, rule, payload string }{
		{"[TCP] dial 本地 / Test (match Match/) 127.0.0.1:4321(app, uid=12) --> 127.0.0.1:9 error: connectex: No connection could be made because the target machine actively refused it. DO-NOT-LEAK", "refused", "本地 / Test", "127.0.0.1", "Match", ""},
		{"[UDP] dial DIRECT [::1]:4545 --> [::1]:53 error: DNS resolve failed: DO-NOT-LEAK", "dns", "DIRECT", "::1", "", ""},
		{"[TCP] dial DIRECT (match DomainSuffix/example.test) 127.0.0.1:51234 --> api.example.test:443 error: i/o timeout DO-NOT-LEAK", "timeout", "DIRECT", "api.example.test", "DomainSuffix", "example.test"},
		{"[TCP] dial https://DO-NOT-LEAK (match ProcessPath/C:\\Users\\DO-NOT-LEAK) 127.0.0.1:53 --> localhost:80 error: other DO-NOT-LEAK", "dial", "", "localhost", "ProcessPath", ""},
	} {
		event, ok := parseFailure(tc.input)
		if !ok || event.ID == "" || event.At.IsZero() || event.Kind != tc.kind || event.Proxy != tc.proxy || event.Host != tc.host || event.Rule != tc.rule || event.RulePayload != tc.payload {
			t.Fatalf("unexpected event %+v", event)
		}
		if strings.Contains(fmt.Sprint(event), "DO-NOT-LEAK") {
			t.Fatal("raw event text retained")
		}
	}
	for _, input := range []string{
		"provider: https://example.test/token",
		"[TCP] dial DIRECT mihomo --> example.test:123 error: no such host",
		"[TCP] dial DIRECT 127.0.0.1:2 --> http://example.test:123 error: other",
		"[TCP] dial DIRECT 127.0.0.1:2 --> user@example.test:123 error: other",
		"[TCP] dial DIRECT 127.0.0.1:2 --> example.test:65536 error: other",
		"[TCP] dial DIRECT 127.0.0.1:2 --> example.test:1",
	} {
		if _, ok := parseFailure(input); ok {
			t.Errorf("unexpectedly parsed %q", input)
		}
	}
}

func TestFailureHistoryBoundedAndDetached(t *testing.T) {
	var events observations
	for i := 0; i < maxFailures+2; i++ {
		events.record(Failure{ID: strconv.Itoa(i)})
	}
	var s Snapshot
	events.snapshot(&s)
	if len(s.Failures) != maxFailures || s.Failures[0].ID != "2" {
		t.Fatal("unexpected retention")
	}
	s.Failures[0].ID = "mutated"
	events.snapshot(&s)
	if s.Failures[0].ID != "2" {
		t.Fatal("shared observation slice")
	}
}

func waitSnapshot(t *testing.T, ctx context.Context, e *Engine, what string, accept func(Snapshot) bool) Snapshot {
	t.Helper()
	tick := time.NewTicker(30 * time.Millisecond)
	defer tick.Stop()
	deadline := time.NewTimer(7 * time.Second)
	defer deadline.Stop()
	for {
		s, err := e.Snapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if accept(s) {
			return s
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-deadline.C:
			t.Fatalf("missing %s, active %d, failed %d, up %d, down %d", what, len(s.Connections), len(s.Failures), s.UploadTotal, s.DownloadTotal)
		case <-tick.C:
		}
	}
}

func localProxyClient(t *testing.T, scheme string, port int) *http.Client {
	t.Helper()
	proxy := &url.URL{Scheme: scheme, Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(port))}
	transport := &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport, Timeout: 12 * time.Second}
}

func TestRealHTTPAndSOCKS(t *testing.T) {
	e := realEngine(t)
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	port := localPort(t)
	if err := e.Apply(ctx, localConfig(port)); err != nil {
		t.Fatal(err)
	}
	const group = "本地 / Test"
	var probes atomic.Int64
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead && r.URL.Path == "/health" {
			probes.Add(1)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		fmt.Fprint(w, "local response")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })
	s, err := e.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p := s.Proxies[group]
	if p.Now != "DIRECT" || !reflect.DeepEqual(p.All, []string{"DIRECT", "REJECT"}) || p.Type != "Selector" {
		t.Fatalf("bad initial selection %+v", p)
	}
	if err := e.Select(ctx, group, "REJECT"); err != nil {
		t.Fatal(err)
	}
	s, err = e.Snapshot(ctx)
	if err != nil || s.Proxies[group].Now != "REJECT" {
		t.Fatal("selection was not applied", err)
	}
	if err := e.Select(ctx, group, "DIRECT"); err != nil {
		t.Fatal(err)
	}
	probe := server.URL + "/health?case=local&value=ok"
	delay, err := e.Delay(ctx, "DIRECT", probe, 2*time.Second)
	if err != nil || delay <= 0 || probes.Load() == 0 {
		t.Fatal("no actual latency measurement", delay, err)
	}
	delays, err := e.GroupDelay(ctx, group, probe, 2*time.Second)
	if err != nil || delays["DIRECT"] <= 0 || probes.Load() < 2 {
		t.Fatal("no group measurement", delays, err)
	}
	t.Logf("selected REJECT then DIRECT, local HEAD delay %s, group DIRECT %s", delay, delays["DIRECT"])

	for _, scheme := range []string{"http", "socks5"} {
		client := localProxyClient(t, scheme, port)
		res, err := client.Get(server.URL + "/active")
		if err != nil {
			t.Fatal(scheme, err)
		}
		t.Cleanup(func() { res.Body.Close() })
		buf := make([]byte, len("local response"))
		if _, err := io.ReadFull(res.Body, buf); err != nil || string(buf) != "local response" {
			t.Fatal("bad proxied body", scheme, err)
		}
	}
	s = waitSnapshot(t, ctx, e, "two live connections and traffic", func(s Snapshot) bool {
		return len(s.Connections) == 2 && s.UploadTotal > 0 && s.DownloadTotal > 0 && !s.RateAt.IsZero() && s.UploadRate > 0 && s.DownloadRate > 0
	})
	if s.Proxies["DIRECT"].Delay <= 0 {
		t.Fatal("missing delay history")
	}
	inbounds := map[string]bool{}
	for _, c := range s.Connections {
		inbounds[strings.ToLower(c.Metadata.Type)] = true
		if c.ID == "" || c.Metadata.Network != "tcp" || c.Metadata.DestinationPort != strconv.Itoa(server.Listener.Addr().(*net.TCPAddr).Port) || c.Start.IsZero() || c.Upload <= 0 || c.Download <= 0 || c.Rule != "Match" || !reflect.DeepEqual(c.Chains, []string{"DIRECT", group}) {
			t.Fatalf("invalid local connection %+v", c)
		}
	}
	if !inbounds["http"] || !inbounds["socks5"] {
		t.Fatalf("unexpected inbound types %v", inbounds)
	}
	t.Logf("HTTP and SOCKS5 both matched, %d B up / %d B down, rates %d / %d B/s", s.UploadTotal, s.DownloadTotal, s.UploadRate, s.DownloadRate)
	id := s.Connections[0].ID
	if err := e.Disconnect(ctx, id); err != nil {
		t.Fatal(err)
	}
	waitSnapshot(t, ctx, e, "one remaining tracker", func(s Snapshot) bool { return len(s.Connections) == 1 && s.Connections[0].ID != id })
	if err := e.DisconnectAll(ctx); err != nil {
		t.Fatal(err)
	}
	waitSnapshot(t, ctx, e, "all trackers closed", func(s Snapshot) bool { return len(s.Connections) == 0 })
}

func TestRealFailedDial(t *testing.T) {
	e := realEngine(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	port := localPort(t)
	if err := e.Apply(ctx, localConfig(port)); err != nil {
		t.Fatal(err)
	}
	closed := localPort(t)
	client := localProxyClient(t, "http", port)
	res, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/private?token=DO-NOT-LEAK", closed))
	if res != nil {
		res.Body.Close()
	}
	if err == nil && res.StatusCode < 400 {
		t.Fatal("expected a failing loopback request")
	}
	s := waitSnapshot(t, ctx, e, "failed dial", func(s Snapshot) bool {
		for _, f := range s.Failures {
			if f.Network == "tcp" && f.Host == "127.0.0.1" && f.Port == strconv.Itoa(closed) {
				return true
			}
		}
		return false
	})
	f := s.Failures[0]
	if f.ID == "" || f.At.IsZero() || f.Kind != "refused" || f.Rule != "Match" || f.Proxy != "本地 / Test" || strings.Contains(fmt.Sprint(s.Failures), "DO-NOT-LEAK") {
		t.Fatalf("unexpected failure metadata %+v", f)
	}
	t.Logf("confirmed %d local dial warning(s), %s via %s, %s", len(s.Failures), f.Rule, f.Proxy, f.Reason)
}
