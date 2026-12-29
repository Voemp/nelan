package mihomo

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

var (
	ErrExecutable = errors.New("找不到或无法运行 Mihomo，请检查内核安装及执行权限")
	errDirectory  = errors.New("无法建立 Mihomo 工作目录")
)

func (e *Engine) command(ctx context.Context, args ...string) (*exec.Cmd, error) {
	binary := e.executable
	if binary == "" {
		self, err := os.Executable()
		if err != nil {
			return nil, ErrExecutable
		}
		binary = filepath.Join(filepath.Dir(self), "mihomo")
		if runtime.GOOS == "windows" {
			binary += ".exe"
		}
	}
	// No PATH lookup or ambient CLASH_* overrides, shell hooks, personal
	// credentials, proxy settings or bypasses for the core's safe-path checks.
	binary, err := filepath.Abs(binary)
	if err != nil {
		return nil, ErrExecutable
	}
	dir, err := filepath.Abs(e.dir)
	if err != nil || e.dir == "" || os.MkdirAll(dir, 0o700) != nil {
		return nil, errDirectory
	}
	cmd := exec.CommandContext(ctx, binary, append([]string{"-d", dir}, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "USERPROFILE=" + dir, "XDG_CONFIG_HOME=" + dir}
	for _, key := range []string{"SystemRoot", "WINDIR", "TMP", "TEMP", "TMPDIR", "LANG", "TZ"} {
		if val, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+val)
		}
	}
	cmd.WaitDelay = 1500 * time.Millisecond
	configureProcess(cmd)
	return cmd, nil
}

// Both -t and a long-lived core can be busy parsing external resources. Guard
// them before delivering any configuration, then join the writer after Wait.
func startGuarded(cmd *exec.Cmd, raw []byte) (func(), error) {
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, ErrExecutable
	}
	if err := cmd.Start(); err != nil {
		in.Close()
		return nil, ErrExecutable
	}
	release, err := guardProcess(cmd.Process)
	if err != nil {
		cmd.Process.Kill()
		in.Close()
		cmd.Wait()
		return nil, ErrController
	}
	sent := make(chan struct{})
	go func() {
		in.Write(raw)
		in.Close()
		close(sent)
	}()
	return func() {
		release()
		<-sent
	}, nil
}
