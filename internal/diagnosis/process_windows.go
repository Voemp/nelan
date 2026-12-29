package diagnosis

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

// Do not import gopsutil/process on Windows. Its init attempts to enable
// SeDebugPrivilege, even before the user opens the application picker.
func processIDs(ctx context.Context) ([]int32, error) {
	for size := 1024; ; size *= 2 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		raw := make([]uint32, size)
		var bytes uint32
		if err := windows.EnumProcesses(raw, &bytes); err != nil {
			return nil, err
		}
		if int(bytes)/4 == len(raw) {
			continue
		}
		pids := make([]int32, bytes/4)
		for i := range pids {
			pids[i] = int32(raw[i])
		}
		return pids, nil
	}
}

func application(ctx context.Context, pid int32) (Application, error) {
	if pid <= 0 || ctx.Err() != nil {
		return Application{}, ErrInstance
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return Application{}, ErrInstance
	}
	defer windows.CloseHandle(h)
	var born, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &born, &exit, &kernel, &user); err != nil || born.Nanoseconds() <= 0 {
		return Application{}, ErrInstance
	}
	var buf [32768]uint16
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil || size == 0 {
		return Application{}, ErrInstance
	}
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil || code != uint32(windows.STATUS_PENDING) {
		return Application{}, ErrInstance
	}
	return Application{
		Name: strings.Clone(filepath.Base(windows.UTF16ToString(buf[:size]))),
		PID:  pid, Created: born.Nanoseconds() / int64(time.Millisecond),
	}, nil
}
