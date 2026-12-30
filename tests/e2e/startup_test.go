//go:build e2e

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"nelan/internal/store"
)

func TestStartupVisibility(t *testing.T) {
	bin := desktopBinary(t)
	for _, tc := range []struct {
		name                   string
		login, silent, visible bool
	}{
		{"manual", false, true, true},
		{"login", true, false, true},
		{"silent login", true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.login && tc.silent && runtime.GOOS == "linux" && os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
				t.Skip("silent login needs a desktop session bus for the tray")
			}
			dir := t.TempDir()
			if err := store.Save(filepath.Join(dir, "config.json"), store.Config{Version: 1, SilentStartup: tc.silent}); err != nil {
				t.Fatal(err)
			}
			sockDir, err := os.MkdirTemp("", "mg-")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(sockDir)
			sock := filepath.Join(sockDir, "a.sock")
			cmd := exec.Command(bin)
			if tc.login {
				cmd.Args = append(cmd.Args, "--mygo-opened-at-login")
			}
			cmd.Env = append(os.Environ(), "NELAN_CONFIG_DIR="+dir, "NELAN_DISABLE_AUTO_UPDATE=1", "MYGO_AUTOMATION="+sock)
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait(); close(done) }()
			defer func() { _ = cmd.Process.Kill(); <-done }()
			client := dialAutomationSocket(t, sock, done)
			defer client.Close()
			start := time.Now()
			deadline := start.Add(5 * time.Second)
			for {
				for _, w := range client.windows(t) {
					if w.Kind != "content" {
						continue
					}
					if !tc.visible && w.Visible {
						t.Fatal("silent startup showed the main window")
					}
					if w.Visible == tc.visible && (tc.visible || time.Since(start) >= time.Second) {
						return
					}
				}
				if time.Now().After(deadline) {
					t.Fatalf("want visible=%v, windows=%+v", tc.visible, client.windows(t))
				}
				time.Sleep(50 * time.Millisecond)
			}
		})
	}
}
