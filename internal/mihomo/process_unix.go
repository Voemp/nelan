//go:build !windows

package mihomo

import (
	"os"
	"os/exec"
	"syscall"
)

func configureProcess(cmd *exec.Cmd) {
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	configureParentDeath(cmd)
}

func protectDirectory(path string) error {
	return os.Chmod(path, 0o700)
}
