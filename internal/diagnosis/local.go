package diagnosis

import (
	"cmp"
	"context"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	psnet "github.com/shirou/gopsutil/v4/net"
	"github.com/shirou/gopsutil/v4/process"
)

// Applications lists inspectable local process instances for the explicit
// picker. Do not read socket tables, command lines or environment variables.
func Applications(ctx context.Context) ([]Application, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	pids, err := process.PidsWithContext(ctx)
	if err != nil {
		return nil, ErrUnavailable
	}
	apps := make([]Application, 0, len(pids))
	for _, pid := range pids {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if app, err := application(ctx, pid); err == nil {
			apps = append(apps, app)
		}
	}
	slices.SortFunc(apps, func(a, b Application) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.PID, b.PID))
	})
	return apps, nil
}

func application(ctx context.Context, pid int32) (Application, error) {
	if pid <= 0 || ctx.Err() != nil {
		return Application{}, ErrInstance
	}
	// Use a fresh handle on both sides of each sample. Process caches the
	// creation time, so reading the same handle twice cannot detect PID reuse.
	p := &process.Process{Pid: pid}
	created, err := p.CreateTimeWithContext(ctx)
	if err != nil || created <= 0 {
		return Application{}, ErrInstance
	}
	exe, err := p.ExeWithContext(ctx)
	if err != nil || exe == "" {
		return Application{}, ErrInstance
	}
	return Application{Name: filepath.Base(exe), PID: pid, Created: created}, nil
}

func localSample(ctx context.Context, scope Scope) (SocketState, error) {
	return scopedSample(ctx, scope, application, psnet.ConnectionsPidWithContext)
}

func scopedSample(ctx context.Context, scope Scope,
	identity func(context.Context, int32) (Application, error),
	sockets func(context.Context, string, int32) ([]psnet.ConnectionStat, error),
) (SocketState, error) {
	same := func() bool {
		app, err := identity(ctx, scope.App.PID)
		return err == nil && app == scope.App
	}
	if !same() {
		return NoSocket, ErrInstance
	}
	kind := "tcp4"
	if scope.Target.Addr().Is6() {
		kind = "tcp6"
	}
	if err := ctx.Err(); err != nil {
		return NoSocket, err
	}
	rows, err := sockets(ctx, kind, scope.App.PID)
	if err != nil {
		return NoSocket, ErrUnavailable
	}
	if ctx.Err() != nil || !same() {
		return NoSocket, ErrInstance
	}
	// The OS may return other peers or omit short-lived connections. Only
	// expose a bounded state for the *remote* address and discard all rows.
	state := NoSocket
	for _, row := range rows {
		if row.Pid != scope.App.PID || row.Type != syscall.SOCK_STREAM ||
			row.Raddr.Port != uint32(scope.Target.Port()) || row.Status == "LISTEN" {
			continue
		}
		ip, err := netip.ParseAddr(row.Raddr.IP)
		if err != nil || ip != scope.Target.Addr() {
			continue
		}
		switch row.Status {
		case "ESTABLISHED":
			return Established, nil
		case "SYN_SENT":
			state = Connecting
		case "CLOSE_WAIT", "FIN_WAIT_1", "FIN_WAIT_2", "CLOSING", "LAST_ACK", "TIME_WAIT":
			if state != Connecting {
				state = Closing
			}
		default:
			if state == NoSocket {
				state = SocketSeen
			}
		}
	}
	return state, nil
}
