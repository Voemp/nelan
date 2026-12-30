package peers

import (
	"context"
	"io"
	"net"
	"net/netip"
	"slices"
	"sync"
	"testing"
	"time"

	"nelan/internal/device"
)

// No transport or login is available to these tests. A successful CONNECT
// has a net.Pipe echo at the other end of the real SOCKS listener.
type fakeTerminal struct {
	mu       sync.Mutex
	st       device.Snapshot
	exit     device.Exit
	watches  map[chan struct{}]struct{}
	calls    []string
	onCheck  func(context.Context) error
	onConfig func(context.Context) ([]byte, error)
	onDial   func(context.Context) (net.Conn, error)
}

func readyPhone() *fakeTerminal {
	a := device.Node{ID: "A", Name: "家中主机", IP: netip.MustParseAddr("100.72.0.1"), OS: "linux", Online: true}
	b := device.Node{ID: "B", Name: "随身手机", IP: netip.MustParseAddr("100.72.0.2"), Online: true}
	return &fakeTerminal{
		watches: make(map[chan struct{}]struct{}),
		st:      device.Snapshot{Enabled: true, Self: b, Peers: []device.Peer{{Node: a}}},
		exit: device.Exit{Node: a, Permissions: device.Permissions{Exit: true, Diagnostics: true, Config: true},
			Sharing: true, Ready: true, Sessions: true, Details: true, Latency: 18 * time.Millisecond},
	}
}

func controllerFor(t *testing.T, f *fakeTerminal, localBusy func() bool) *Controller {
	t.Helper()
	c := newController(f, localBusy)
	t.Cleanup(func() {
		if err := c.Close(); err != nil {
			t.Error(err)
		}
	})
	return c
}

func idle() bool { return false }

func (f *fakeTerminal) Snapshot() device.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	st := f.st
	st.Peers = slices.Clone(st.Peers)
	st.Forwarded = slices.Clone(st.Forwarded)
	return st
}

func (f *fakeTerminal) update(edit func(*device.Snapshot)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	prev := f.st.Selection()
	edit(&f.st)
	if next := f.st.Selection(); f.st.Mode == device.Remote && prev != next && prev.Revision == next.Revision {
		f.st.ExitRevision++
	}
	for events := range f.watches {
		select {
		case events <- struct{}{}:
		default:
		}
	}
}

func (f *fakeTerminal) record(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s)
}

func (f *fakeTerminal) history() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *fakeTerminal) Subscribe() (<-chan struct{}, func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	events := make(chan struct{}, 1)
	f.watches[events] = struct{}{}
	events <- struct{}{}
	return events, func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		delete(f.watches, events)
		close(events)
	}
}
func (f *fakeTerminal) Close() error { f.record("close"); return nil }
func (f *fakeTerminal) LoginURL() string {
	f.record("login")
	return "https://login.tailscale.com/a/placeholder"
}
func (f *fakeTerminal) SetEnabled(on bool) error {
	f.record("toggle")
	f.update(func(st *device.Snapshot) {
		st.Enabled = on
		if !on && st.Mode == device.Remote {
			st.Blocked, st.Reason = true, device.ErrOffline.Error()
		}
	})
	return nil
}
func (f *fakeTerminal) Check(ctx context.Context) error {
	f.record("check")
	if f.onCheck != nil {
		return f.onCheck(ctx)
	}
	return ctx.Err()
}
func (f *fakeTerminal) CheckExit(ctx context.Context, expected device.ExitSelection) error {
	if expected.Revision == 0 || expected != f.Snapshot().Selection() {
		return device.ErrExitChanged
	}
	return f.Check(ctx)
}
func (f *fakeTerminal) Probe(ctx context.Context, id string) (device.Exit, error) {
	f.record("probe " + id)
	if id != f.exit.ID {
		return device.Exit{}, device.ErrDenied
	}
	return f.exit, ctx.Err()
}
func (f *fakeTerminal) UseRemote(ctx context.Context, id string, apply device.Takeover) error {
	f.record("use " + id)
	if !f.exit.Permissions.Exit || id != f.exit.ID {
		return device.ErrDenied
	}
	if f.Snapshot().Mode != device.Remote {
		if err := apply(ctx, true); err != nil {
			return err
		}
	}
	f.update(func(st *device.Snapshot) { st.Mode, st.Exit = device.Remote, f.exit })
	return nil
}
func (f *fakeTerminal) ConfirmDirectFor(ctx context.Context, expected device.ExitSelection, apply device.Takeover) error {
	if expected.Revision == 0 || f.Snapshot().Selection() != expected {
		return device.ErrExitChanged
	}
	f.record("direct")
	if err := apply(ctx, false); err != nil {
		return err
	}
	f.update(func(st *device.Snapshot) { st.Mode, st.Exit, st.Blocked = device.Direct, device.Exit{}, false })
	return nil
}
func (f *fakeTerminal) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	f.record(network + " " + address)
	if st := f.Snapshot(); st.Mode != device.Remote || st.Blocked {
		return nil, device.ErrBlocked
	}
	if f.onDial != nil {
		return f.onDial(ctx)
	}
	local, remote := net.Pipe()
	go func() { defer remote.Close(); _, _ = io.Copy(remote, remote) }()
	return local, nil
}
func (f *fakeTerminal) DownloadConfig(ctx context.Context, id string) ([]byte, error) {
	f.record("config " + id)
	if f.onConfig != nil {
		return f.onConfig(ctx)
	}
	return []byte("mode: rule\n"), ctx.Err()
}
func (f *fakeTerminal) Diagnostics(ctx context.Context, id string) ([]byte, error) {
	f.record("diagnostics " + id)
	return []byte(`{"running":true,"kernelVersion":"fake","tunnel":false,"systemProxy":true,"attention":false,"other":"private"}`), ctx.Err()
}
