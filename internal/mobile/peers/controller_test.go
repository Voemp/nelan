package peers

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/proxy"

	"nelan/internal/device"
)

func TestNewAndCloseRemainOffline(t *testing.T) {
	c, err := New(t.TempDir(), nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if e, _ := c.entry(); c.Remote() || e.address != "" || c.service.Snapshot().Enabled {
		t.Fatal("constructor started networking")
	}
	c.Background()
	c.Foreground()
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	c.Foreground()
	if e, _ := c.entry(); !e.closed || !e.background || c.Remote() {
		t.Fatal(e)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := New("", nil, nil, nil, nil); err == nil {
		t.Fatal("empty data directory accepted")
	}
}

func startRemote(t *testing.T, c *Controller) string {
	t.Helper()
	if err := c.useRemote(t.Context(), "B", "A"); err != nil {
		t.Fatal(err)
	}
	e, _ := c.entry()
	a, err := netip.ParseAddrPort(e.address)
	if err != nil || a.Addr() != netip.MustParseAddr("127.0.0.1") || a.Port() == 0 || !e.active || !c.Remote() {
		t.Fatalf("missing ephemeral loopback entry %+v", e)
	}
	return e.address
}

func connect(t *testing.T, address string, want bool) net.Conn {
	t.Helper()
	d, err := proxy.SOCKS5("tcp", address, nil, proxy.Direct)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	conn, err := d.(proxy.ContextDialer).DialContext(ctx, "tcp", "origin.invalid:443")
	if conn != nil {
		t.Cleanup(func() { _ = conn.Close() })
	}
	if (err == nil) != want || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("CONNECT success=%t, want %t, err=%v", err == nil, want, err)
	}
	if !want {
		return nil
	}
	if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	var reply [5]byte
	if _, err := io.ReadFull(conn, reply[:]); err != nil || string(reply[:]) != "hello" {
		t.Fatalf("echo %q, %v", reply, err)
	}
	return conn
}

func expectEnded(t *testing.T, conn net.Conn) {
	t.Helper()
	var b [1]byte
	_, err := conn.Read(b[:])
	if err == nil {
		t.Fatal("old stream remained usable")
	}
	if n, ok := err.(net.Error); ok && n.Timeout() {
		t.Fatal("stream was not interrupted")
	}
}

func TestLoopbackOnlyUntilExplicitRelease(t *testing.T) {
	f := readyPhone()
	c := controllerFor(t, f, idle)
	addr := startRemote(t, c)
	connect(t, addr, true)
	if !slices.Equal(f.history(), []string{"use A", "tcp origin.invalid:443"}) {
		t.Fatal(f.history())
	}
	if err := c.setEnabled(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	connect(t, addr, false)
	if err := c.setEnabled(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	connect(t, addr, false)
	f.update(func(st *device.Snapshot) { st.Blocked, st.Recovered = false, true })
	conn := connect(t, addr, true)
	old := f.Snapshot().Selection()
	old.PeerID = "different"
	if err := c.direct(t.Context(), old); !errors.Is(err, errChanged) {
		t.Fatal(err)
	}
	if e, _ := c.entry(); !c.Remote() || e.address != addr {
		t.Fatal("outage lost the port or local exclusion")
	}
	if err := c.direct(t.Context(), f.Snapshot().Selection()); err != nil {
		t.Fatal(err)
	}
	expectEnded(t, conn)
	if e, _ := c.entry(); c.Remote() || e.address != "" || f.Snapshot().Mode != device.Direct {
		t.Fatal(e)
	}
	c.Background()
	c.Foreground()
	if c.Remote() || slices.Contains(f.history(), "check") {
		t.Fatal("direct selection was reversed")
	}
}

type changedDuringRelease struct{ *fakeTerminal }

func (f changedDuringRelease) ConfirmDirectFor(ctx context.Context, expected device.ExitSelection, apply device.Takeover) error {
	f.update(func(st *device.Snapshot) { st.Blocked = true })
	f.update(func(st *device.Snapshot) { st.Blocked = false })
	return f.fakeTerminal.ConfirmDirectFor(ctx, expected, apply)
}

func TestDirectChangesAfterPageCheck(t *testing.T) {
	f := changedDuringRelease{readyPhone()}
	c := newController(f, idle)
	t.Cleanup(func() { _ = c.Close() })
	addr := startRemote(t, c)
	err := c.direct(t.Context(), f.Snapshot().Selection())
	if !errors.Is(err, device.ErrExitChanged) || !c.Remote() || slices.Contains(f.history(), "direct") {
		t.Fatal("release must be bound to the selected revision", err)
	}
	connect(t, addr, true)
}

func TestRemoteExclusionAndFailedActivation(t *testing.T) {
	for _, tc := range []struct {
		name string
		busy func() bool
	}{
		{"unknown", nil},
		{"busy", func() bool { return true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := readyPhone()
			c := controllerFor(t, f, tc.busy)
			if err := c.useRemote(t.Context(), "B", "A"); !errors.Is(err, errLocal) || c.Remote() || len(f.history()) != 0 {
				t.Fatal(err, f.history())
			}
		})
	}
	f := readyPhone()
	var c *Controller
	var reads atomic.Int32
	c = controllerFor(t, f, func() bool {
		n := reads.Add(1)
		if n <= 2 && !c.Remote() {
			t.Error("local state read before remote reservation")
		}
		return n == 2
	})
	if err := c.useRemote(t.Context(), "B", "A"); !errors.Is(err, errLocal) || c.Remote() {
		t.Fatal("missed intervening local start", err)
	}
	if err := c.useRemote(t.Context(), "other", "A"); !errors.Is(err, errChanged) || c.Remote() {
		t.Fatal(err)
	}
	f.exit.Permissions.Exit = false
	if err := c.useRemote(t.Context(), "B", "A"); !errors.Is(err, device.ErrDenied) || c.Remote() {
		t.Fatal(err)
	}
	if e, _ := c.entry(); e.address != "" {
		t.Fatal(e)
	}
	f.exit.Permissions.Exit = true
	addr := startRemote(t, c)
	f.update(func(st *device.Snapshot) {
		st.Peers = append(st.Peers, device.Peer{Node: device.Node{ID: "C", Online: true}})
	})
	if err := c.useRemote(t.Context(), "B", "C"); !errors.Is(err, device.ErrDenied) || !c.Remote() {
		t.Fatal(err)
	}
	connect(t, addr, true)
}

func waitFor(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for test event")
	}
}

func TestBackgroundPreservesPortAndRequiresFreshCheck(t *testing.T) {
	f := readyPhone()
	started, finish := make(chan struct{}), make(chan struct{})
	f.onCheck = func(ctx context.Context) error {
		close(started)
		select {
		case <-finish:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	c := controllerFor(t, f, idle)
	addr := startRemote(t, c)
	conn := connect(t, addr, true)
	c.Background()
	c.Background()
	expectEnded(t, conn)
	if e, _ := c.entry(); e.active || !e.background || !c.Remote() || e.address != addr {
		t.Fatal(e)
	}
	connect(t, addr, false)
	c.Foreground()
	c.Foreground()
	waitFor(t, started)
	connect(t, addr, false)
	if !slices.Equal(f.history(), []string{"use A", "tcp origin.invalid:443", "check"}) {
		t.Fatal(f.history())
	}
	_, changed := c.entry()
	close(finish)
	waitFor(t, changed)
	connect(t, addr, true)
}

func TestLocalStatusChangeSuspendsUntilRechecked(t *testing.T) {
	var busy atomic.Bool
	f := readyPhone()
	c := controllerFor(t, f, busy.Load)
	addr := startRemote(t, c)
	conn := connect(t, addr, true)
	busy.Store(true)
	connect(t, addr, false)
	expectEnded(t, conn)
	if err := c.check(t.Context()); !errors.Is(err, errLocal) {
		t.Fatal(err)
	}
	busy.Store(false)
	connect(t, addr, false)
	if err := c.check(t.Context()); err != nil {
		t.Fatal(err)
	}
	connect(t, addr, true)
	f.update(func(st *device.Snapshot) { st.Self.ID = "new-phone" })
	connect(t, addr, false)
}

func TestExistingStreamGuardedWithoutMountedPage(t *testing.T) {
	var busy atomic.Bool
	f := readyPhone()
	c := controllerFor(t, f, busy.Load)
	addr := startRemote(t, c)
	conn := connect(t, addr, true)
	busy.Store(true)
	// The regular status feed should suffice, without a new SOCKS request
	// or an extra health probe from the phone.
	f.update(func(st *device.Snapshot) { st.Exit.Latency++ })
	expectEnded(t, conn)
	if e, _ := c.entry(); e.active || !c.Remote() || e.address != addr || !slices.Equal(f.history(), []string{"use A", "tcp origin.invalid:443"}) {
		t.Fatal(e, f.history())
	}
	busy.Store(false)
	if err := c.check(t.Context()); err != nil {
		t.Fatal(err)
	}
	connect(t, addr, true)
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if len(f.watches) != 0 {
		t.Fatal("observer leaked past close")
	}
}

func TestCancelPendingDialAndConcurrentShutdown(t *testing.T) {
	f := readyPhone()
	dialed, checking := make(chan struct{}), make(chan struct{})
	f.onDial = func(ctx context.Context) (net.Conn, error) {
		close(dialed)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	f.onCheck = func(ctx context.Context) error {
		close(checking)
		<-ctx.Done()
		return ctx.Err()
	}
	c := controllerFor(t, f, idle)
	startRemote(t, c)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if _, err := c.dial(t.Context(), "tcp", "origin.invalid:443"); !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	}()
	waitFor(t, dialed)
	c.Background()
	waitFor(t, done)
	c.Foreground()
	waitFor(t, checking)
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			_ = c.Remote()
			if err := c.Close(); err != nil {
				t.Error(err)
			}
			c.Background()
			c.Foreground()
		})
	}
	wg.Wait()
	if e, _ := c.entry(); c.Remote() || !e.closed || e.address != "" || !slices.Equal(f.history(), []string{"use A", "tcp origin.invalid:443", "check", "close"}) {
		t.Fatal(e, f.history())
	}
}
