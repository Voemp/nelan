package mihomo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"testing"
	"time"
)

type crashFixture struct {
	Socket string
	Port   int
	PID    int
}

// Start an actual parent and kill it without running deferred cleanup. Only the
// test process owns the guard, so it cannot be kept alive by the test runner.
func TestRealParentExit(t *testing.T) {
	if len(os.Args) >= 3 && os.Args[len(os.Args)-2] == "--supervised-parent" {
		dir := os.Args[len(os.Args)-1]
		e := New(dir, os.Getenv("NELAN_MIHOMO_TEST_BINARY"))
		port := localPort(t)
		if err := e.Apply(t.Context(), localConfig(port)); err != nil {
			t.Fatal(err)
		}
		e.mu.Lock()
		report := crashFixture{Socket: e.current.socket, Port: port, PID: e.status.PID}
		e.mu.Unlock()
		if err := json.NewEncoder(os.Stdout).Encode(report); err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, os.Stdin)
		e.Stop(context.Background())
		return
	}
	e := realEngine(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestRealParentExit$", "--", "--supervised-parent", e.dir)
	cmd.Env = []string{"NELAN_MIHOMO_TEST_BINARY=" + e.executable}
	for _, key := range []string{"TMPDIR", "TEMP", "TMP", "SYSTEMROOT", "WINDIR", "HOME", "USERPROFILE"} {
		if v, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+v)
		}
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var fixture crashFixture
	if err := json.NewDecoder(out).Decode(&fixture); err != nil {
		in.Close()
		cmd.Wait()
		t.Fatal("parent did not start sidecar", err)
	}
	child, err := os.FindProcess(fixture.PID)
	if err != nil {
		in.Close()
		cmd.Wait()
		t.Fatal(err)
	}
	defer child.Release()
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	cmd.Wait()
	// Only the parent normally removes this temporary socket. Here it has
	// deliberately been killed, so the test owns its known temporary paths.
	defer os.Remove(filepath.Dir(fixture.Socket))
	defer os.Remove(fixture.Socket)
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(fixture.Port))
	tick := time.NewTicker(30 * time.Millisecond)
	defer tick.Stop()
	deadline := time.NewTimer(4 * time.Second)
	defer deadline.Stop()
	for {
		l, err := net.Listen("tcp4", addr)
		if err == nil {
			l.Close()
			t.Log("parent terminated without Stop; sidecar released its listener")
			return
		}
		select {
		case <-tick.C:
		case <-deadline.C:
			child.Kill()
			t.Fatal("listener survived abrupt parent exit")
		}
	}
}

func TestRealConcurrentStop(t *testing.T) {
	e := realEngine(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	applyCtx, cancelApply := context.WithCancel(ctx)
	if err := e.Apply(applyCtx, localConfig(localPort(t))); err != nil {
		t.Fatal(err)
	}
	cancelApply()
	if _, err := e.Snapshot(ctx); err != nil {
		t.Fatal("caller context killed the child", err)
	}
	done := e.Done()
	var wg sync.WaitGroup
	begin := make(chan struct{})
	for i := 0; i < 8; i++ {
		wg.Go(func() {
			<-begin
			_, err := e.Snapshot(ctx)
			if err != nil && !errors.Is(err, ErrController) && !errors.Is(err, ErrNotRunning) {
				t.Error(err)
			}
		})
		wg.Go(func() {
			<-begin
			if err := e.Stop(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	close(begin)
	wg.Wait()
	select {
	case <-done:
	default:
		t.Fatal("Stop returned before Wait")
	}
	if e.Status().Running {
		t.Fatal("still marked running")
	}
}

func TestRealStopDuringPreflight(t *testing.T) {
	e := realEngine(t)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	// Long, inert comment keeps parsing in flight without depending on a remote
	// resource or introducing a special test binary.
	raw := append([]byte("#"), bytes.Repeat([]byte("x"), 1<<20)...)
	raw = append(raw, []byte("\nmode: rule\n")...)
	result := make(chan error, 1)
	go func() { result <- e.Check(ctx, raw) }()
	for {
		e.mu.Lock()
		pending := e.pending
		e.mu.Unlock()
		if pending != nil {
			break
		}
		select {
		case err := <-result:
			t.Fatalf("preflight already completed: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		default:
			runtime.Gosched()
		}
	}
	if err := e.Apply(ctx, raw); !errors.Is(err, ErrBusy) {
		t.Fatal("overlapping operation accepted", err)
	}
	if err := e.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatal("standalone preflight not canceled", err)
	}
	if e.Status().Running || e.Done() != nil {
		t.Fatal("canceled operation started a core")
	}
	if err := e.Check(ctx, []byte("mode: rule\n")); err != nil {
		t.Fatal("not reusable after Stop", err)
	}
}

func TestRealBindFailure(t *testing.T) {
	e := realEngine(t)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	for _, network := range []string{"tcp4", "udp4"} {
		t.Run(network, func(t *testing.T) {
			port := localPort(t)
			addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
			if network == "tcp4" {
				occupied, err := net.Listen(network, addr)
				if err != nil {
					t.Fatal(err)
				}
				defer occupied.Close()
			} else {
				occupied, err := net.ListenPacket(network, addr)
				if err != nil {
					t.Fatal(err)
				}
				defer occupied.Close()
			}
			if err := e.Check(ctx, localConfig(port)); !errors.Is(err, ErrListener) {
				t.Errorf("preflight missed occupied port: %v", err)
			}
			if err := e.Apply(ctx, localConfig(port)); !errors.Is(err, ErrListener) {
				t.Errorf("expected ErrListener, got %v", err)
			}
			if e.Status().Running || e.Done() != nil {
				t.Error("failed launch was left running")
			}
		})
	}
}

func TestRealRollbackAfterLateUDPConflict(t *testing.T) {
	e := realEngine(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	original := localConfig(localPort(t))
	if err := e.Apply(ctx, original); err != nil {
		t.Fatal(err)
	}
	if err := e.Check(ctx, original); err != nil {
		t.Fatal("conflict with own ports", err)
	}
	before := e.Status()
	port := localPort(t)
	e.mu.Lock()
	s := e.current
	e.mu.Unlock()
	transport := s.http.Transport
	defer transport.(*http.Transport).CloseIdleConnections()
	var occupied net.PacketConn
	calls := 0
	s.http.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPut {
			calls++
			if calls == 1 {
				// Occupy the port between successful preflight and the real PUT.
				var err error
				occupied, err = net.ListenPacket("udp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { occupied.Close() })
			}
		}
		return transport.RoundTrip(r)
	})
	err := e.Apply(ctx, localConfig(port))
	if !errors.Is(err, ErrListener) || errors.Is(err, ErrRollback) || calls != 2 {
		t.Fatalf("expected rejected reload and one rollback, got %v after %d PUTs", err, calls)
	}
	want, _ := inspect(original)
	if e.Status() != before || s.verify(ctx, want) != nil {
		t.Fatal("original listener was not restored in the same process")
	}
}

func TestRealCanceledReload(t *testing.T) {
	for _, failure := range []bool{false, true} {
		name := "restored"
		if failure {
			name = "recovery-unavailable"
		}
		t.Run(name, func(t *testing.T) {
			e := realEngine(t)
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			raw := localConfig(localPort(t))
			if err := e.Apply(ctx, raw); err != nil {
				t.Fatal(err)
			}
			before := e.Status()
			e.mu.Lock()
			s := e.current
			e.mu.Unlock()
			transport := s.http.Transport
			defer transport.(*http.Transport).CloseIdleConnections()
			request, interrupt := context.WithCancel(ctx)
			defer interrupt()
			puts := 0
			s.http.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodPut {
					return transport.RoundTrip(r)
				}
				puts++
				if puts == 2 && failure {
					r.Body.Close()
					return nil, errors.New("simulated lost control channel")
				}
				response, err := transport.RoundTrip(r)
				if puts == 1 && err == nil {
					// The real core has already committed the change. Cancel before
					// verification to force recovery independent of this request.
					interrupt()
				}
				return response, err
			})
			err := e.Apply(request, localConfig(localPort(t)))
			if !errors.Is(err, context.Canceled) || puts != 2 {
				t.Fatalf("cancellation result %v after %d PUTs", err, puts)
			}
			if failure {
				if !errors.Is(err, ErrRollback) || e.Status().Running || e.Done() != nil {
					t.Fatalf("uncertain state left running after %v", err)
				}
				return
			}
			want, _ := inspect(raw)
			if e.Status() != before || s.verify(ctx, want) != nil {
				t.Fatal("canceled update displaced the previous listener")
			}
		})
	}
}
