//go:build linux && !android && (desktopcheck || linuxnetcheck)

package testutil

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// PrivateDesktop runs the real desktop tools with a new database and a
// dedicated D-Bus. Never let a test command see the login session's bus,
// home directory, keys, or autostarted settings daemon.
func PrivateDesktop(t *testing.T, desktop, kde string) string {
	t.Helper()
	home, err := os.MkdirTemp("", "nl-dbus-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(home); err != nil {
			t.Error(err)
		}
	})
	profile := filepath.Join(home, "test.profile")
	if err := os.WriteFile(profile, []byte("user-db:nelantest\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// dconf keeps a change counter with the same name as the database in
	// the runtime tree. Keep the two roots separate even in a fixture.
	runtimeDir := filepath.Join(home, "run")
	if err := os.Mkdir(runtimeDir, 0700); err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{
		"HOME": home, "XDG_RUNTIME_DIR": runtimeDir, "XDG_CONFIG_HOME": home, "XDG_CACHE_HOME": home,
		"XDG_CONFIG_DIRS": home, "XDG_DATA_HOME": home, "XDG_STATE_HOME": home, "KDEHOME": home,
		"XDG_CURRENT_DESKTOP": desktop, "KDE_SESSION_VERSION": kde, "DCONF_PROFILE": profile,
		"GSETTINGS_BACKEND": "dconf", "DBUS_SYSTEM_BUS_ADDRESS": "unix:path=" + filepath.Join(home, "absent"),
		"DBUS_STARTER_ADDRESS": "", "DBUS_STARTER_BUS_TYPE": "", "DISPLAY": "", "WAYLAND_DISPLAY": "",
	} {
		t.Setenv(key, value)
	}

	address := "unix:path=" + filepath.Join(home, "session")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", address)
	// Testing cancels t.Context before invoking cleanup callbacks. The
	// manager must be able to restore its settings during those callbacks.
	cmd := exec.Command("dbus-daemon", "--session", "--nofork", "--print-address=1", "--address="+address)
	read, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.WaitDelay = 2 * time.Second
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	report, err := bufio.NewReader(read).ReadString('\n')
	if err != nil || !strings.HasPrefix(report, address+",guid=") {
		t.Fatal("could not establish a private desktop bus")
	}
	return home
}
