//go:build !ios

package diagnosis

import (
	"context"

	"golang.org/x/sys/unix"
)

func processIDs(ctx context.Context) ([]int32, error) {
	rows, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, err
	}
	pids := make([]int32, 0, len(rows))
	for _, row := range rows {
		pids = append(pids, row.Proc.P_pid)
	}
	return pids, ctx.Err()
}

func application(ctx context.Context, pid int32) (Application, error) {
	if pid <= 0 || ctx.Err() != nil {
		return Application{}, ErrInstance
	}
	info, err := unix.SysctlKinfoProc("kern.proc.pid", int(pid))
	if err != nil || info.Proc.P_pid != pid {
		return Application{}, ErrInstance
	}
	// Keep the kernel's short name. Do not read argv to extend it.
	name := unix.ByteSliceToString(info.Proc.P_comm[:])
	born := info.Proc.P_starttime
	if name == "" || born.Sec <= 0 {
		return Application{}, ErrInstance
	}
	return Application{Name: name, PID: pid, Created: born.Sec*1000 + int64(born.Usec)/1000}, nil
}
