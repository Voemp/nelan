package mihomo

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"

	"nelan/internal/platform/ruleowner"
)

func configureParentDeath(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	cmd.Env = append(cmd.Env, "NELAN_RULE_PROTOCOL="+strconv.Itoa(int(ruleowner.Protocol())))
}

func guardProcess(*os.Process) (func(), error) { return func() {}, nil }
