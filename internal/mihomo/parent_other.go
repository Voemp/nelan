//go:build !windows && !linux

package mihomo

import (
	"os"
	"os/exec"
	"strconv"
)

func configureParentDeath(*exec.Cmd) {}

// macOS has no parent-death signal. A separate reader sees EOF if the desktop
// app dies. No configuration, paths or shell fragments are passed to the shell.
func guardProcess(process *os.Process) (func(), error) {
	guard := exec.Command("/bin/sh", "-c", `read -r done || kill -TERM "$1"`, "nelan-watch", strconv.Itoa(process.Pid))
	guard.Env = []string{}
	in, err := guard.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := guard.Start(); err != nil {
		in.Close()
		return nil, err
	}
	return func() {
		in.Write([]byte("done\n"))
		in.Close()
		guard.Wait()
	}, nil
}
