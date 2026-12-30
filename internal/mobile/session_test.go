package mobile

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"nelan/internal/profile"
)

const sampleYAML = "# 原文\r\nmode: rule\r\ndns: {enable: true, nameserver: ['rcode://refused']}\r\nproxy-groups:\r\n  - name: 线路\r\n    type: select\r\n    proxies: [DIRECT, REJECT]\r\nrules:\r\n  - MATCH,线路\r\n"

type nativeFixture struct {
	mu           sync.Mutex
	state        response
	calls        []request
	reject, lose string
	wrongScope   bool
	unavailable  bool
	hook         func(request)
}

func fixture() *nativeFixture          { return &nativeFixture{state: response{OK: true, State: "stopped"}} }
func fjson(r response) (string, error) { b, err := json.Marshal(r); return string(b), err }
func (f *nativeFixture) exchange(ctx context.Context, data string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var q request
	if err := json.Unmarshal([]byte(data), &q); err != nil {
		return "", err
	}
	f.calls = append(f.calls, q)
	if f.hook != nil {
		f.hook(q)
	}
	if f.reject == q.Op {
		return fjson(response{Error: "用户已取消"})
	}
	switch q.Op {
	case "snapshot":
	case "review":
		if f.unavailable {
			return fjson(response{Code: "review_unavailable"})
		}
		return fjson(response{OK: true, Revision: version([]byte(q.YAML))})
	case "start", "recover", "reload":
		if version([]byte(q.YAML)) != q.Revision || q.Op == "reload" && q.Base != f.state.Revision {
			return fjson(response{})
		}
		if q.Op != "reload" {
			f.state.Mode = q.Mode
			f.state.PackageName = q.PackageName
		}
		if f.wrongScope {
			f.state.PackageName = "wrong.application"
		}
		f.state.State = "running"
		f.state.Running = true
		f.state.Revision = q.Revision
		f.state.SelectionID = rand.Text()
		f.state.Groups = []group{{Name: "线路", Type: "select", Now: "DIRECT", All: []string{"DIRECT", "REJECT"}}}
		f.state.Rules = []rule{{Line: 9, Hits: 7}}
	case "select":
		if q.Base != f.state.Revision || q.SelectionID != f.state.SelectionID {
			return fjson(response{})
		}
		f.state.Groups[0].Now = q.Node
		f.state.SelectionID = rand.Text()
	case "stop", "revoke":
		f.state = response{OK: true, State: "stopped"}
	default:
		return "", errors.New("bad request")
	}
	if f.lose == q.Op {
		return "", errors.New("private://do-not-display")
	}
	return fjson(f.state)
}
func (f *nativeFixture) count(op string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, q := range f.calls {
		if q.Op == op {
			n++
		}
	}
	return n
}
func phone(t *testing.T, platform string) (*session, *nativeFixture, *testKeyring) {
	t.Helper()
	f := fixture()
	keys := new(testKeyring)
	m := newSession(platform, keys, f.exchange)
	if !m.localBusy() {
		t.Fatal("unknown device state must block capture")
	}
	if err := m.refresh(t.Context()); err != nil || m.localBusy() {
		t.Fatal(err)
	}
	return m, f, keys
}
func review(t *testing.T, m *session, text string) *candidate {
	t.Helper()
	p, err := m.prepare(t.Context(), "本机", m.snapshot().Index.Current.Version, []byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPhoneApprovalReloadAndInterruption(t *testing.T) {
	ctx := t.Context()
	m, f, keys := phone(t, "android")
	start := scope{Mode: "vpn", PackageName: "org.example.app"}
	original := review(t, m, sampleYAML)
	if m.snapshot().Document != nil || f.count("start") != 0 || len(keys.keys) != 0 {
		t.Fatal("preview alone changed storage or connection")
	}
	if err := m.commit(ctx, original, saveOnly, scope{}); err != nil {
		t.Fatal(err)
	}
	if m.snapshot().Index.LastGood != "" || m.snapshot().Live.Running {
		t.Fatal("save marked verified")
	}
	if err := m.commit(ctx, original, connect, start); !errors.Is(err, profile.ErrStale) {
		t.Fatalf("accepted stale review: %v", err)
	}
	p := review(t, m, sampleYAML)
	f.reject = "start"
	if err := m.commit(ctx, p, connect, start); err == nil || m.localBusy() || m.snapshot().Index.Pending != nil {
		t.Fatal("denied VPN unexpectedly active", err)
	}
	f.reject = ""
	if err := m.commit(ctx, p, connect, start); err != nil || !m.localBusy() {
		t.Fatal(err)
	}
	a := change{base: p.Next.Version, selectionID: m.snapshot().Live.SelectionID, group: "线路", from: "DIRECT", to: "REJECT"}
	undo, err := m.selectNode(ctx, a)
	if err != nil || m.snapshot().Choices["线路"] != "REJECT" || !undo.current(m.snapshot()) {
		t.Fatal(err)
	}
	undo.to = "不可用"
	if _, err := m.selectNode(ctx, undo); err == nil || f.count("select") != 1 {
		t.Fatal("unknown node selected")
	}
	f.state.Connections = []connection{{ID: "session", Start: time.Now().Add(-time.Minute), Revision: p.Next.Version, Host: "local.invalid", DestinationPort: 443, Chains: []string{"DIRECT", "线路"}}}
	if err := m.refresh(ctx); err != nil || len(m.snapshot().Records) != 1 || m.snapshot().Records[0].Version != p.Next.Version || m.snapshot().Hits[9] != 7 {
		t.Fatal(err)
	}
	next := review(t, m, sampleYAML+"# 下一版\n")
	f.reject = "reload"
	if err := m.commit(ctx, next, reload, scope{}); err == nil || m.snapshot().Index.Current.Version != p.Next.Version {
		t.Fatal("rollback lost known good", err)
	}
	f.reject = ""
	f.lose = "reload"
	if err := m.commit(ctx, next, reload, scope{}); err != nil {
		t.Fatal(err)
	}
	if f.count("reload") != 2 || m.snapshot().Index.LastGood != next.Next.Version || m.snapshot().Records[0].Version != p.Next.Version {
		t.Fatal("replayed reload or rewrote history")
	}
	f.lose = ""
	restarted := newSession("android", keys, f.exchange)
	if err := restarted.refresh(ctx); err != nil || restarted.snapshot().Document.Version != next.Next.Version || f.count("start") != 2 {
		t.Fatal(err)
	}
	past, err := restarted.historical(ctx, p.Next.Version)
	if err != nil || string(past.Next.Raw) != sampleYAML {
		t.Fatal("backup", err)
	}
	if err = restarted.commit(ctx, past, reload, scope{}); err != nil {
		t.Fatal(err)
	}
	if err = restarted.stop(ctx, false); err != nil || restarted.localBusy() {
		t.Fatal(err)
	}
	if err = restarted.commit(ctx, review(t, restarted, sampleYAML), recoverLast, start); err != nil || f.count("recover") != 1 {
		t.Fatal(err)
	}
}

func TestPhoneNoSilentScopeChangesOrOfflineApproval(t *testing.T) {
	ctx := t.Context()
	m, f, _ := phone(t, "android")
	p := review(t, m, sampleYAML)
	for _, s := range []scope{{Mode: "root"}, {Mode: "packet"}, {Mode: "vpn", PackageName: " one "}} {
		if err := m.commit(ctx, p, connect, s); err == nil {
			t.Fatal("unknown scope")
		}
	}
	m.remote = func() bool { return true }
	if err := m.commit(ctx, p, connect, scope{Mode: "vpn"}); !errors.Is(err, errRemote) {
		t.Fatal(err)
	}
	m.remote = nil
	if err := m.commit(ctx, review(t, m, "mode: rule\n"), connect, scope{Mode: "tun"}); !errors.Is(err, errDNS) || f.count("start") != 0 {
		t.Fatal(err)
	}
	f.wrongScope = true
	if err := m.commit(ctx, p, connect, scope{Mode: "root", RootConfirmed: true}); err == nil || f.count("stop") != 1 || m.snapshot().Live.Running {
		t.Fatal("widened scope accepted")
	}
	m, f, _ = phone(t, "ios")
	f.unavailable = true
	ios := review(t, m, sampleYAML)
	if !ios.LocalOnly {
		t.Fatal("must not claim native validation")
	}
	if err := m.commit(ctx, ios, connect, scope{Mode: "packet"}); err != nil {
		t.Fatal(err)
	}
	if err := m.stop(ctx, true); err != nil || f.count("revoke") != 1 {
		t.Fatal(err)
	}
	if err := m.commit(ctx, review(t, m, sampleYAML), recoverLast, scope{Mode: "packet"}); err != nil || f.count("recover") != 0 || f.count("start") != 2 {
		t.Fatal(err)
	}
}

func TestOfflineReviewRequiresExplicitNonemptyDNSBeforePermission(t *testing.T) {
	m, f, _ := phone(t, "ios")
	f.unavailable = true
	for _, upstreams := range []string{"null", "[]", "{}", "192.0.2.53", "[null]", "[' ']", "[false]", "[{}]", "[192.0.2.53, '']"} {
		p := review(t, m, "dns: {enable: true, nameserver: "+upstreams+"}\n")
		if !p.LocalOnly || mobileDNS(p.Next) {
			t.Fatalf("considered malformed nameservers usable: %s", upstreams)
		}
		err := m.commit(t.Context(), p, connect, scope{Mode: "packet"})
		if !errors.Is(err, errDNS) || f.count("start") != 0 || m.snapshot().Index.Pending != nil {
			t.Fatalf("started authorization: %v", err)
		}
	}
	p := review(t, m, "defaults: &upstream {nameserver: [192.0.2.53, 'rcode://refused']}\ndns: {<<: *upstream, enable: true}\n")
	if !mobileDNS(p.Next) {
		t.Fatal("ignored explicit inherited nameservers")
	}
}

func TestPendingServiceChangeRecoveredWithoutReplay(t *testing.T) {
	ctx := t.Context()
	m, f, keys := phone(t, "android")
	p := review(t, m, sampleYAML)
	f.hook = func(q request) {
		if q.Op == "start" {
			if !m.localBusy() {
				t.Error("missing arbitration gate")
			}
			keys.fail = indexKey
		}
	}
	if err := m.commit(ctx, p, connect, scope{Mode: "tun"}); !errors.Is(err, errStorage) || !m.localBusy() {
		t.Fatal(err)
	}
	keys.fail = ""
	m = newSession("android", keys, f.exchange)
	if err := m.refresh(ctx); err != nil || m.snapshot().Index.LastGood != p.Next.Version || m.snapshot().Index.Pending != nil || f.count("start") != 1 {
		t.Fatal("failed recovery", err)
	}
	f.lose = "snapshot"
	if err := m.refresh(ctx); err == nil || strings.Contains(err.Error(), "private") || m.snapshot().Known || !m.localBusy() {
		t.Fatal(err)
	}
}
func TestPhoneCandidateBoundaries(t *testing.T) {
	m, f, _ := phone(t, "android")
	for _, raw := range []string{"", string([]byte{255}), strings.Repeat("a", maxYAML+1)} {
		if _, err := m.prepare(t.Context(), "本机", "", []byte(raw)); !errors.Is(err, errSource) {
			t.Fatal(err)
		}
	}
	p := review(t, m, sampleYAML)
	p.Diff.Hunks[0].Lines[0].Text = "另一个版本"
	if err := m.commit(t.Context(), p, connect, scope{Mode: "vpn"}); !errors.Is(err, profile.ErrStale) || f.count("start") != 0 {
		t.Fatal(err)
	}
}

func TestPendingReleaseBlocksBothExitsUntilConfirmed(t *testing.T) {
	ctx := t.Context()
	m, f, _ := phone(t, "android")
	p := review(t, m, sampleYAML)
	f.state = response{OK: true, State: "interrupted", CleanupPending: true}
	if err := m.refresh(ctx); err != nil || !m.localBusy() || !strings.Contains(m.snapshot().scopeText(), "重试断开") {
		t.Fatal("cleanup was mistaken for a completed stop", err)
	}
	if err := m.commit(ctx, p, connect, scope{Mode: "tun"}); err == nil || f.count("start") != 0 {
		t.Fatal("attempted to create another tunnel", err)
	}
	f.reject = "stop"
	if err := m.stop(ctx, false); err == nil || !m.localBusy() {
		t.Fatal("failed stop released the peer gate", err)
	}
	f.reject = ""
	if err := m.stop(ctx, false); err != nil || m.localBusy() {
		t.Fatal("successful retry did not release the peer gate", err)
	}
	f.state.State = "authorizing"
	if err := m.refresh(ctx); err != nil || !m.localBusy() {
		t.Fatal("permission prompt was treated as an idle service", err)
	}
	f.state.State = "interrupted"
	if err := m.refresh(ctx); err != nil || m.localBusy() {
		t.Fatal("interruption with no pending release prevented a new approval", err)
	}
	if err := m.commit(ctx, p, connect, scope{Mode: "tun", PackageName: "com.example.clock"}); err != nil {
		t.Fatal(err)
	}
	if label := m.snapshot().scopeText(); !strings.Contains(label, "TUN") || !strings.Contains(label, "com.example.clock") {
		t.Fatal("selected mode or app missing", label)
	}
}
