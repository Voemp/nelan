//go:build !android

package diagnosis

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

func processIDs(ctx context.Context) ([]int32, error) {
	dirs, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	var pids []int32
	for _, d := range dirs {
		if n, err := strconv.ParseInt(d.Name(), 10, 32); err == nil && d.IsDir() {
			pids = append(pids, int32(n))
		}
	}
	return pids, ctx.Err()
}

// A stable offset for the app's lifetime prevents wall-clock adjustments
// between snapshots from changing the identity of an existing process.
var linuxClock = sync.OnceValues(func() (bootMillis, ticks int64) {
	var uptime unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_BOOTTIME, &uptime); err != nil {
		return 0, 0
	}
	bootMillis = time.Now().UnixMilli() - uptime.Nano()/int64(time.Millisecond)
	aux, _ := unix.Auxv()
	for _, pair := range aux {
		if pair[0] == unix.AT_CLKTCK {
			return bootMillis, int64(pair[1])
		}
	}
	return 0, 0
})

func application(ctx context.Context, pid int32) (Application, error) {
	if pid <= 0 || ctx.Err() != nil {
		return Application{}, ErrInstance
	}
	boot, hz := linuxClock()
	if hz <= 0 {
		return Application{}, ErrUnavailable
	}
	dir := "/proc/" + strconv.Itoa(int(pid))
	exe, err := os.Readlink(dir + "/exe")
	if err != nil || exe == "" {
		return Application{}, ErrInstance
	}
	stat, err := os.ReadFile(dir + "/stat")
	if err != nil {
		return Application{}, ErrInstance
	}
	// Field 2 (comm) may include spaces or parentheses. Field 22 is
	// starttime in clock ticks since boot, field 3 is the process state.
	end := strings.LastIndexByte(string(stat), ')')
	if end == -1 {
		return Application{}, ErrInstance
	}
	fields := strings.Fields(string(stat[end+1:]))
	if len(fields) < 20 || fields[0] == "Z" || fields[0] == "X" {
		return Application{}, ErrInstance
	}
	start, err := strconv.ParseInt(fields[19], 10, 64)
	if err != nil || start < 0 {
		return Application{}, ErrInstance
	}
	return Application{Name: strings.Clone(filepath.Base(exe)), PID: pid, Created: boot + start*1000/hz}, nil
}
