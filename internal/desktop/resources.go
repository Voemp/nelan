//go:build !android && !ios

package desktop

import (
	"os"
	"path/filepath"
	"runtime"
)

// MyGo merges the target's platform directory into PathResources in a
// packaged app. Under go run it points at the unmerged project resources.
// Never launch a bare command from PATH or a file found in a profile.
func helperExecutable(resources, name string, packaged bool) string {
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	bundled := filepath.Join(resources, "bin", name)
	if packaged && filepath.IsAbs(resources) {
		return bundled
	}
	if filepath.IsAbs(resources) {
		for _, file := range []string{filepath.Join(resources, runtime.GOOS+"-"+runtime.GOARCH, "bin", name), bundled} {
			if info, err := os.Stat(file); err == nil && info.Mode().IsRegular() {
				return file
			}
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Join(filepath.Dir(exe), name)
}

func initialSize(workWidth, workHeight int) (int, int) {
	width, height := 1360, 860
	if workWidth > 0 {
		width = min(width, max(840, workWidth-32))
	}
	if workHeight > 0 {
		height = min(height, max(560, workHeight-32))
	}
	return width, height
}
