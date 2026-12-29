//go:build !android && !ios

package desktop

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestHelpersUseOnlyPlatformResources(t *testing.T) {
	root := t.TempDir()
	name := "mihomo"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	forDev := filepath.Join(root, runtime.GOOS+"-"+runtime.GOARCH, "bin", name)
	if err := os.MkdirAll(filepath.Dir(forDev), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(forDev, []byte{1}, 0600); err != nil {
		t.Fatal(err)
	}
	if helperExecutable(root, "mihomo", false) != forDev || helperExecutable(root, "mihomo", true) != filepath.Join(root, "bin", name) {
		t.Fatal("unmerged resources used in package")
	}
	if !filepath.IsAbs(helperExecutable("", "mihomo", false)) {
		t.Fatal("relative program")
	}
}

func TestInitialSize(t *testing.T) {
	for _, tt := range [][4]int{{1920, 1080, 1360, 860}, {1280, 720, 1248, 688}, {0, 0, 1360, 860}, {880, 602, 848, 570}} {
		if w, h := initialSize(tt[0], tt[1]); w != tt[2] || h != tt[3] {
			t.Fatalf("work area %v -> %v x %v", tt, w, h)
		}
	}
}
