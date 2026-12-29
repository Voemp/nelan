//go:build !windows

package diagnosis

import (
	"context"
	"path/filepath"

	"github.com/shirou/gopsutil/v4/process"
)

func processIDs(ctx context.Context) ([]int32, error) {
	return process.PidsWithContext(ctx)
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
