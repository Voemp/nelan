package device

import (
	"context"
	"io"
	"net"
	"net/netip"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"nelan/internal/store"
)

// loopNet replaces only the authenticated carrier. Each service uses its
// real listener, framing, policy, health checks, and bidirectional relay.
// Map socket endpoints out of band, not via anything sent by the client.
type loopNet struct {
	mu       sync.Mutex
	nodes    map[string]Node
	services map[string]net.Listener
	origins  map[string]string
}

type loopMesh struct {
	*loopNet
	id string
}

func newLoopNet() *loopNet {
	return &loopNet{
		nodes: map[string]Node{
			"A": {ID: "A", Name: "host", IP: netip.MustParseAddr("100.90.0.1"), Online: true},
			"B": {ID: "B", Name: "laptop", IP: netip.MustParseAddr("100.90.0.2"), Online: true},
			"C": {ID: "C", Name: "phone", IP: netip.MustParseAddr("100.90.0.3"), Online: true},
		},
		services: make(map[string]net.Listener), origins: make(map[string]string),
	}
}

func (n *loopNet) online(id string, value bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	p := n.nodes[id]
	p.Online = value
	n.nodes[id] = p
}

func (m *loopMesh) status(context.Context) (meshState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := meshState{self: m.nodes[m.id], state: "Running"}
	for _, id := range []string{"A", "B", "C"} {
		if id != m.id {
			st.peers = append(st.peers, m.nodes[id])
		}
	}
	return st, nil
}

func (m *loopMesh) listen() (net.Listener, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err == nil {
		m.services[m.id] = ln
	}
	return ln, err
}

func (m *loopMesh) dial(ctx context.Context, peer Node) (net.Conn, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ln := m.services[peer.ID]
	if ln == nil || !m.nodes[peer.ID].Online || !m.nodes[m.id].Online {
		return nil, ErrOffline
	}
	c, err := (&net.Dialer{}).DialContext(ctx, "tcp", ln.Addr().String())
	if err == nil {
		m.origins[c.LocalAddr().String()] = m.id
	}
	return c, err
}

func (m *loopMesh) identify(_ context.Context, addr net.Addr) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.origins[addr.String()]
	delete(m.origins, addr.String())
	if !ok {
		return "", ErrIdentity
	}
	return id, nil
}

func (m *loopMesh) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.services, m.id)
	return nil
}

func (n *loopNet) start(t *testing.T, id string, opts Options) *Service {
	t.Helper()
	if opts.Dir == "" {
		opts.Dir = t.TempDir()
	}
	s, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	if s.Snapshot().Enabled || s.Snapshot().Mode != Independent {
		t.Fatal("construction must have no network effects")
	}
	s.open = func(string, string, store.Secrets) (mesh, error) {
		return &loopMesh{n, id}, nil
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	must(t, s.SetEnabled(true))
	must(t, s.Check(t.Context()))
	return s
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

type echoHost struct {
	Options
	mu            sync.Mutex
	dials, secure []string
}

func newEcho(t *testing.T) *echoHost {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}()
		}
	}()
	h := &echoHost{}
	h.Ready = func(context.Context) bool { return true }
	h.SecureReady = func() bool { return true }
	h.IsProtected = func(addr string) bool { return addr == "protected.test:443" || addr == "10.1.1.1:80" }
	dial := func(log *[]string) func(context.Context, string, string) (net.Conn, error) {
		return func(ctx context.Context, network, addr string) (net.Conn, error) {
			h.mu.Lock()
			*log = append(*log, addr)
			h.mu.Unlock()
			if addr == "unreachable.test:443" {
				return nil, ErrTarget
			}
			return (&net.Dialer{}).DialContext(ctx, network, ln.Addr().String())
		}
	}
	h.DialContext, h.DialProtected = dial(&h.dials), dial(&h.secure)
	return h
}

func (h *echoHost) expect(t *testing.T, public, secure []string) {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if !slices.Equal(h.dials, public) || !slices.Equal(h.secure, secure) {
		t.Fatalf("unexpected host dials %v and %v", h.dials, h.secure)
	}
}

func transferred(t *testing.T, c net.Conn) {
	t.Helper()
	must(t, c.SetDeadline(time.Now().Add(2*time.Second)))
	const input = "bytes travel both ways\x00"
	_, err := io.WriteString(c, input)
	must(t, err)
	data := make([]byte, len(input))
	_, err = io.ReadFull(c, data)
	must(t, err)
	if string(data) != input {
		t.Fatalf("bad payload %q", data)
	}
	must(t, c.SetDeadline(time.Time{}))
}

func expectClosed(t *testing.T, c net.Conn) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	var b [1]byte
	if _, err := c.Read(b[:]); err == nil || os.IsTimeout(err) {
		t.Fatalf("expected stream to close, got %v", err)
	}
}

func acceptSwitch(context.Context, bool) error { return nil }
