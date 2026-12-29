//go:build !windows

package assist

import "os"

// Mkdir fails if the session path exists, including a symlink.
func privateDir(dir string) error { return os.Mkdir(dir, 0700) }
