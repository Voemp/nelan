package client

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nelan/internal/app"
)

// Simulate a backend that changed the setting before reporting failure.
type partialTerminalProxy struct {
	address    string
	fail, hold bool
	onEnable   func(string)
}

func (p *partialTerminalProxy) Enable(_ context.Context, address string) error {
	p.address = address
	if p.onEnable != nil {
		p.onEnable(address)
	}
	if p.fail {
		return errors.New("partial proxy write")
	}
	return nil
}

func (p *partialTerminalProxy) Disable(context.Context) error {
	if p.hold {
		return errors.New("restore failed")
	}
	p.address = ""
	return nil
}

func probeTerminalEntry(t *testing.T, entry string) {
	t.Helper()
	c, err := net.DialTimeout("tcp4", entry, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprint(c, "CONNECT 127.0.0.1:9 HTTP/1.1\r\nHost: 127.0.0.1:9\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	if line, err := bufio.NewReader(c).ReadString('\n'); err != nil || !strings.Contains(line, " 502 ") {
		t.Fatalf("entry did not reject CONNECT: %q, %v", line, err)
	}
}

func TestTerminalUncompensatedEntryNeverDials(t *testing.T) {
	m, _, _, _, _ := setup(t)
	ctx := t.Context()
	var dials atomic.Int32
	dial := func(context.Context, string, string) (net.Conn, error) {
		dials.Add(1)
		return nil, errors.New("unexpected dial")
	}
	proxy := &partialTerminalProxy{fail: true, hold: true, onEnable: func(entry string) {
		probeTerminalEntry(t, entry)
	}}
	m.proxy = app.NewProxyMode(proxy, nil)
	if err := m.Takeover(ctx, true, dial); err == nil {
		t.Fatal("partial write reported success")
	}
	st := m.State()
	if !st.Terminal || !st.Proxy || st.ProxyTarget == "" || st.ProxyTarget != proxy.address || st.Problem == "" {
		t.Fatalf("lost pending system proxy: %+v", st)
	}
	probeTerminalEntry(t, st.ProxyTarget)
	if got := dials.Load(); got != 0 {
		t.Errorf("unconfirmed entry reached the dialer %d times", got)
	}
	if err := m.Takeover(ctx, true, dial); err == nil {
		t.Error("retained listener was reused as a successful takeover")
	}
	if _, err := m.Switch(ctx, System, false, "", nil); !errors.Is(err, ErrTerminal) {
		t.Fatalf("system proxy switch bypassed terminal recovery: %v", err)
	}
	if err := m.Takeover(ctx, false, nil); err == nil || proxy.address != st.ProxyTarget {
		t.Fatal("failed release dropped the entry", err)
	}
	probeTerminalEntry(t, st.ProxyTarget)
	if dials.Load() != 0 {
		t.Error("failed release started forwarding")
	}
	proxy.hold = false
	if err := m.Takeover(ctx, false, nil); err != nil {
		t.Fatal(err)
	}
	if s := m.State(); s.Terminal || s.Proxy || s.ProxyTarget != "" || s.Problem != "" || proxy.address != "" {
		t.Fatalf("stale state after recovery: %+v", s)
	}
	if c, err := net.DialTimeout("tcp4", st.ProxyTarget, time.Second); err == nil {
		c.Close()
		t.Fatal("released listener still accepting connections")
	}
}

func TestTerminalRecoveryBoundToFailedEntry(t *testing.T) {
	m, _, proxy, _, _ := setup(t)
	ctx := t.Context()
	var dials atomic.Int32
	dial := func(context.Context, string, string) (net.Conn, error) {
		dials.Add(1)
		return nil, errors.New("simulated outage")
	}
	fail := func() uint64 {
		t.Helper()
		proxy.fail, proxy.hold = true, true
		if err := m.Takeover(ctx, true, dial); !errors.Is(err, errTerminalRecovery) {
			t.Fatal(err)
		}
		recovery := m.State().TerminalRecovery
		if recovery == 0 {
			t.Fatal("missing recovery action")
		}
		return recovery
	}
	first := fail()
	if err := m.RetryTerminalRelease(ctx, first); err == nil || m.State().TerminalRecovery != first {
		t.Fatal("restore failure lost original recovery", err)
	}
	if err := m.Start(ctx, false); !errors.Is(err, ErrNoConfig) {
		t.Fatal(err)
	}
	if s := m.State(); !strings.Contains(s.Problem, ErrNoConfig.Error()) || !strings.Contains(s.Problem, errTerminalRecovery.Error()) {
		t.Fatal("lost a concurrent problem", s.Problem)
	}
	proxy.hold = false
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := m.RetryTerminalRelease(canceled, first); !errors.Is(err, context.Canceled) || !m.State().Proxy {
		t.Fatal("released after cancellation", err)
	}
	if err := m.RetryTerminalRelease(ctx, first); err != nil {
		t.Fatal(err)
	}
	if st := m.State(); st.TerminalRecovery != 0 || st.Terminal || st.Proxy || st.Problem != ErrNoConfig.Error() {
		t.Fatalf("recovery cleared unrelated problem or left stale state: %+v", st)
	}
	second := fail()
	proxy.hold = false
	if err := m.RetryTerminalRelease(ctx, first); !errors.Is(err, errTerminalChanged) || !m.State().Proxy {
		t.Fatal("old confirmation released a new failed entry", err)
	}
	if err := m.RetryTerminalRelease(ctx, second); err != nil {
		t.Fatal(err)
	}
	proxy.fail = false
	if err := m.Takeover(ctx, true, dial); err != nil {
		t.Fatal(err)
	}
	installed := proxy.address
	for _, old := range []uint64{0, first, second} {
		if err := m.RetryTerminalRelease(ctx, old); !errors.Is(err, errTerminalChanged) || proxy.address != installed {
			t.Fatal("stale confirmation released a live exit", err)
		}
	}
	probeTerminalEntry(t, installed)
	if st := m.State(); dials.Load() != 1 || !st.Terminal || st.TerminalRecovery != 0 || st.Problem != ErrNoConfig.Error() {
		t.Fatalf("live entry affected by recovery: %+v", st)
	}
	if err := m.Takeover(ctx, false, nil); err != nil || proxy.address != "" || m.State().Problem != ErrNoConfig.Error() {
		t.Fatal("normal remote release failed", err)
	}
}

func TestTerminalCompensationRestoresPreviousProxy(t *testing.T) {
	m, _, _, _, raw := setup(t)
	ctx := t.Context()
	proxy := new(partialTerminalProxy)
	m.proxy = app.NewProxyMode(proxy, nil)
	if err := apply(t, m, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Switch(ctx, System, true, m.State().Document.Version, nil); err != nil {
		t.Fatal(err)
	}
	previous := m.State()
	proxy.onEnable = func(address string) { proxy.fail = address != previous.ProxyTarget }
	dial := func(context.Context, string, string) (net.Conn, error) { return nil, net.ErrClosed }
	if err := m.Takeover(ctx, true, dial); err == nil {
		t.Fatal("reported successful installation after rollback")
	}
	st := m.State()
	if st.Terminal || st.TerminalRecovery != 0 || st.Problem != "" || !st.Proxy || st.ProxyTarget != previous.ProxyTarget || st.Change != previous.Change {
		t.Fatalf("previous local proxy was not restored: %+v", st)
	}
	proxy.onEnable = func(string) { proxy.fail, proxy.hold = true, true }
	if err := m.Takeover(ctx, true, dial); !errors.Is(err, errTerminalRecovery) {
		t.Fatal(err)
	}
	if st := m.State(); st.Change.Revision != 0 || st.ProxyTarget == previous.ProxyTarget {
		t.Fatalf("retained undo for a displaced proxy: %+v", st)
	}
	proxy.hold = false
}
