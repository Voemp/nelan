//go:build unix

package profile

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func privateTemp(dir string) (*os.File, error) {
	return os.CreateTemp(dir, ".profile-*.tmp")
}

func tryLock(f *os.File) error {
	err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return ErrBusy
	}
	return err
}
