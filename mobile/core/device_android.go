package core

import (
	"errors"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// Duplicate only a nonblocking TUN without packet-info headers. The service
// owns the original ParcelFileDescriptor. Never change its shared flags.
func borrowTUN(fd int) (io.ReadWriteCloser, error) {
	refused := errors.New("需要系统授权的非阻塞 Android TUN 描述符")
	if fd < 3 {
		return nil, refused
	}
	dup, err := unix.FcntlInt(uintptr(fd), unix.F_DUPFD_CLOEXEC, 3)
	if err != nil {
		return nil, refused
	}
	flags, err := unix.FcntlInt(uintptr(dup), unix.F_GETFL, 0)
	req, _ := unix.NewIfreq("")
	if err != nil || flags&unix.O_NONBLOCK == 0 || unix.IoctlIfreq(dup, unix.TUNGETIFF, req) != nil ||
		req.Uint16()&(unix.IFF_TUN|unix.IFF_NO_PI) != unix.IFF_TUN|unix.IFF_NO_PI {
		_ = unix.Close(dup)
		return nil, refused
	}
	return os.NewFile(uintptr(dup), "nelan-vpn"), nil
}
