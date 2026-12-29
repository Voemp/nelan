package mihomo

import (
	"os"
	"os/exec"
	"syscall"
)

func configureParentDeath(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
}

func guardProcess(*os.Process) (func(), error) { return func() {}, nil }
