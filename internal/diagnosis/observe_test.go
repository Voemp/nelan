package diagnosis

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"runtime"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	psnet "github.com/shirou/gopsutil/v4/net"
)

func exampleScope() Scope {
	return Scope{App: Application{Name: "game", PID: 12, Created: 88},
		Target: netip.MustParseAddrPort("127.0.0.1:7890"), Duration: DefaultDuration}
}

func TestGrantMustBeExplicitAndNarrow(t *testing.T) {
	sample := func(context.Context, Scope) (SocketState, error) {
		t.Error("sampler ran without a valid grant")
		return NoSocket, nil
	}
	scope := exampleScope()
	if _, err := Start(t.Context(), scope, false, sample); !errors.Is(err, ErrConsent) {
		t.Fatal(err)
	}
	for _, change := range []func(*Scope){
		func(s *Scope) { s.App.PID = 0 },
		func(s *Scope) { s.App.Created = 0 },
		func(s *Scope) { s.App.Name = " " },
		func(s *Scope) { s.Target = netip.AddrPort{} },
		func(s *Scope) { s.Target = netip.MustParseAddrPort("127.0.0.1:0") },
		func(s *Scope) { s.Target = netip.MustParseAddrPort("[::]:80") },
		func(s *Scope) { s.Target = netip.MustParseAddrPort("[fe80::1%eth0]:80") },
		func(s *Scope) { s.Duration = 0 },
		func(s *Scope) { s.Duration = MaxDuration + 1 },
	} {
		bad := scope
		change(&bad)
		if session, err := Start(t.Context(), bad, true, sample); err == nil {
			session.Delete()
			t.Fatalf("accepted scope %+v", bad)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Start(ctx, scope, true, sample); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestObservationExpiresWithoutUIAndDropsLateSamples(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		scope := exampleScope()
		calls := 0
		s, err := Start(t.Context(), scope, true, func(ctx context.Context, g Scope) (SocketState, error) {
			calls++
			if g != scope {
				t.Error("scope changed")
			}
			if calls == 1 {
				return Connecting, nil
			}
			<-ctx.Done()
			return Established, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		first := s.Snapshot()
		if first.Hits != 1 || first.Phase != Running || first.Until.Sub(first.Started) != 30*time.Second {
			t.Fatal(first)
		}
		<-time.After(31 * time.Second)
		synctest.Wait()
		end := s.Snapshot()
		if end.Phase != Expired || end.Samples != 1 || end.LastState != Connecting || calls != 2 || !end.StoppedAt.Equal(end.Until) {
			t.Fatalf("late write after timeout: %+v", end)
		}
		s.Stop()
		if s.Snapshot() != end {
			t.Fatal("a later stop replaced the deadline")
		}
		s.Delete()
		if s.Snapshot() != (Observation{}) {
			t.Fatal("metadata retained after deletion")
		}
	})
}

func TestStopDeleteAndCancellationDoNotResurrectObservations(t *testing.T) {
	for _, op := range []string{"stop", "delete", "cancel"} {
		t.Run(op, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				unblock := make(chan struct{})
				calls := 0
				s, err := Start(ctx, exampleScope(), true, func(ctx context.Context, g Scope) (SocketState, error) {
					calls++
					if calls == 2 {
						<-unblock
					}
					return Established, nil
				})
				if err != nil {
					t.Fatal(err)
				}
				<-time.After(1500 * time.Millisecond)
				synctest.Wait()
				switch op {
				case "delete":
					s.Delete()
				case "cancel":
					cancel()
				case "stop":
					s.Stop()
				}
				synctest.Wait()
				atStop := s.Snapshot()
				close(unblock)
				<-time.After(time.Minute)
				synctest.Wait()
				if calls != 2 || atStop != s.Snapshot() {
					t.Fatalf("late callback: %+v", s.Snapshot())
				}
				if op == "delete" && atStop != (Observation{}) || op != "delete" && (atStop.Phase != Stopped || atStop.Hits != 1) {
					t.Fatalf("%s: %+v", op, atStop)
				}
				s.Delete()
			})
		})
	}
}

// Simulate a delayed timer without changing the host clock or suspending it.
type delayedDeadline struct {
	context.Context
	until time.Time
}

func (c delayedDeadline) Deadline() (time.Time, bool) { return c.until, true }

func TestPastDeadlineWithoutTimerDoesNotReadOrRetain(t *testing.T) {
	for _, late := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s := &Session{value: Observation{Phase: Running}, cancel: cancel}
			deadline := time.Now()
			if late {
				deadline = deadline.Add(time.Second)
			}
			called := false
			s.collect(delayedDeadline{ctx, deadline}, exampleScope(), func(context.Context, Scope) (SocketState, error) {
				called = true
				<-time.After(2 * time.Second)
				return Established, nil
			})
			if got := s.Snapshot(); called != late || got.Phase != Expired || got.Hits != 0 || got.Samples != 0 {
				t.Fatalf("delayed context timer: called=%v got=%+v", called, got)
			}
		})
	}
}

func TestAdapterFailureCannotLeakTextOrContinueSampling(t *testing.T) {
	for _, tc := range []struct {
		state SocketState
		err   error
		want  Phase
	}{
		{"unexpected text", nil, Unavailable},
		{NoSocket, ErrInstance, InstanceChanged},
		{Established, errors.New("unexpected text"), Unavailable},
	} {
		synctest.Test(t, func(t *testing.T) {
			calls := 0
			s, err := Start(t.Context(), exampleScope(), true, func(context.Context, Scope) (SocketState, error) {
				calls++
				return tc.state, tc.err
			})
			if err != nil {
				t.Fatal(err)
			}
			<-time.After(time.Minute)
			synctest.Wait()
			if got := s.Snapshot(); calls != 1 || got.Phase != tc.want || got.LastState != NoSocket || got.Hits != 0 {
				t.Fatalf("calls=%d got=%+v", calls, got)
			}
		})
	}
}

func TestInstanceCheckedAgainAfterSocketLookup(t *testing.T) {
	scope := exampleScope()
	for _, changeAt := range []int{1, 2, 3} {
		seen, reads := 0, 0
		readIdentity := func(_ context.Context, pid int32) (Application, error) {
			seen++
			app := scope.App
			if seen == changeAt {
				app.Created++
			}
			return app, nil
		}
		readRows := func(_ context.Context, kind string, pid int32) ([]psnet.ConnectionStat, error) {
			reads++
			if kind != "tcp4" || pid != scope.App.PID {
				t.Errorf("read outside scope %s %d", kind, pid)
			}
			return []psnet.ConnectionStat{{
				Type: syscall.SOCK_STREAM, Pid: pid,
				Raddr: psnet.Addr{IP: "127.0.0.1", Port: 7890}, Status: "ESTABLISHED",
			}}, nil
		}
		state, err := scopedSample(t.Context(), scope, readIdentity, readRows)
		if changeAt < 3 && (state != NoSocket || !errors.Is(err, ErrInstance)) ||
			changeAt == 1 && reads != 0 || changeAt == 3 && (err != nil || state != Established) {
			t.Errorf("%d: state=%s err=%v reads=%d", changeAt, state, err, reads)
		}
	}
}

func TestOnlyExactTCPPeerCanMatch(t *testing.T) {
	scope := exampleScope()
	scope.Target = netip.MustParseAddrPort("[::1]:7890")
	identity := func(context.Context, int32) (Application, error) { return scope.App, nil }
	target := psnet.Addr{IP: "::1", Port: 7890}
	pid := scope.App.PID
	rows := []psnet.ConnectionStat{
		{Pid: pid, Type: syscall.SOCK_STREAM, Laddr: target, Status: "LISTEN"},
		{Pid: pid + 1, Type: syscall.SOCK_STREAM, Raddr: target},
		{Pid: pid, Type: syscall.SOCK_DGRAM, Raddr: target},
		{Pid: pid, Type: syscall.SOCK_STREAM, Raddr: psnet.Addr{IP: "::1", Port: 80}},
		{Pid: pid, Type: syscall.SOCK_STREAM, Raddr: psnet.Addr{IP: "127.0.0.1", Port: 7890}},
	}
	readRows := func(_ context.Context, kind string, _ int32) ([]psnet.ConnectionStat, error) {
		if kind != "tcp6" {
			t.Fatalf("wrong address family: %s", kind)
		}
		return rows, nil
	}
	if got, err := scopedSample(t.Context(), scope, identity, readRows); err != nil || got != NoSocket {
		t.Fatalf("unexpected match %q %v", got, err)
	}
	rows = append(rows, psnet.ConnectionStat{Pid: pid, Type: syscall.SOCK_STREAM, Raddr: target, Status: "SYN_SENT"})
	if got, err := scopedSample(t.Context(), scope, identity, readRows); err != nil || got != Connecting {
		t.Fatalf("missing match %q %v", got, err)
	}
}

func TestLocalAdapterOnlyOwnLoopbackPeer(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("desktop platforms only")
	}
	app, err := application(t.Context(), int32(os.Getpid()))
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := net.DialTimeout("tcp4", listener.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	server, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	scope := Scope{App: app, Target: listener.Addr().(*net.TCPAddr).AddrPort(), Duration: DefaultDuration}
	if state, err := localSample(t.Context(), scope); err != nil || state != Established {
		t.Fatalf("test-owned loopback not observed: state=%q err=%v", state, err)
	}
}
