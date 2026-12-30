//go:build e2e

package e2e

import (
	"debug/buildinfo"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// This lets an isolated desktop run a cross-compiled test and app without a
// development toolchain. A release build would lack the isolated backends.
var prebuilt = flag.String("nelan.e2e-binary", "", "absolute path to a matching nelan binary built with -tags e2e")

func desktopBinary(t *testing.T) string {
	t.Helper()
	if bin := *prebuilt; bin != "" {
		if !filepath.IsAbs(bin) {
			t.Fatal("e2e requires an absolute executable path")
		}
		info, err := buildinfo.ReadFile(bin)
		if err != nil || info.Path != "nelan" {
			t.Fatal("expected the nelan executable built with -tags e2e")
		}
		var tags, platform, arch bool
		for _, option := range info.Settings {
			switch option.Key {
			case "-tags":
				tags = slices.Contains(strings.Split(option.Value, ","), "e2e")
			case "GOOS":
				platform = option.Value == runtime.GOOS
			case "GOARCH":
				arch = option.Value == runtime.GOARCH
			}
		}
		if !tags || !platform || !arch {
			t.Fatal("refusing to run a desktop without matching e2e isolation and architecture")
		}
		return bin
	}
	bin := filepath.Join(t.TempDir(), "nelan-e2e")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.CommandContext(t.Context(), "go", "build", "-mod=readonly", "-tags", "e2e", "-o", bin, "../..")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("构建 e2e 可执行文件失败：%v\n%s", err, out)
	}
	return bin
}
