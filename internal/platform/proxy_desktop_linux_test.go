//go:build linux && !android && desktopcheck

package platform

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Use the actual desktop utilities with a new settings database and a
// dedicated D-Bus. Never let a test command see the login session's bus,
// home directory, keys, or autostarted settings daemon.
func privateDesktop(t *testing.T, desktop, kde string) string {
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
	cmd := exec.CommandContext(t.Context(), "dbus-daemon", "--session", "--nofork", "--print-address=1", "--address="+address)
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

func TestDesktopProxyPrivateSession(t *testing.T) {
	for _, desktop := range []struct{ name, version string }{{"GNOME", ""}, {"KDE", "5"}, {"KDE", "6"}} {
		t.Run(desktop.name+desktop.version, func(t *testing.T) {
			tools := []string{"dbus-daemon", "gsettings"}
			if desktop.name == "KDE" {
				tools = []string{"dbus-daemon", "kreadconfig" + desktop.version, "kwriteconfig" + desktop.version, "dbus-send"}
			}
			for _, tool := range tools {
				if _, err := exec.LookPath(tool); err != nil {
					t.Skipf("missing %s", tool)
				}
			}
			home := privateDesktop(t, desktop.name, desktop.version)
			ctx := t.Context()
			command := func(name string, args ...string) string {
				t.Helper()
				got, err := runDesktopCommand(ctx, name, args...)
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
			var setPAC func()
			var store string
			if desktop.name == "GNOME" {
				store = filepath.Join(home, "dconf", "nelantest")
				command("gsettings", "set", gnomeSchema+".http", "port", "31380")
				setPAC = func() {
					command("gsettings", "set", gnomeSchema, "autoconfig-url", "'https://policy.invalid/desktop.pac'")
				}
			} else {
				store = filepath.Join(home, "kioslaverc")
				write := func(key, value string) {
					command("kwriteconfig"+desktop.version, "--file", "kioslaverc", "--group", "Proxy Settings", "--key", key, value)
				}
				write("httpProxy", "http://old.invalid 31380")
				setPAC = func() { write("Proxy Config Script", "https://policy.invalid/desktop.pac") }
			}
			if stat, err := os.Stat(store); err != nil || stat.Size() == 0 {
				t.Fatal("temporary settings store was not created", err)
			}

			path := filepath.Join(home, "system-proxy.json")
			open := func() *Proxy {
				t.Helper()
				p, err := OpenProxy(path)
				if err != nil {
					t.Fatal(err)
				}
				return p
			}
			read := func(p *Proxy) ServiceProxy {
				t.Helper()
				s, err := p.backend.Read(ctx)
				if err != nil {
					t.Fatal(err)
				}
				return s.Services[0]
			}
			p := open()
			before := read(p)
			if before.Web.Enabled || before.Web.Port != 31380 {
				t.Fatal("failed to load the test desktop")
			}
			for _, crash := range []bool{false, true} {
				if err := p.Enable(ctx, "127.0.0.1:31923"); err != nil {
					t.Fatal(err)
				}
				current := read(p)
				if current.Web != (Endpoint{Enabled: true, Server: "127.0.0.1", Port: 31923}) || current.Secure != current.Web {
					t.Fatal("endpoints differ")
				}
				if _, err := os.Stat(path); err != nil {
					t.Fatal("missing recovery journal", err)
				}
				if crash {
					p = open() // previous instance never disabled the proxy
				} else if err := p.Disable(ctx); err != nil {
					t.Fatal(err)
				}
				if after := read(p); after != before {
					t.Fatal("desktop settings were not restored")
				}
				journalGone(t, path)
			}
			setPAC()
			data, err := os.ReadFile(store)
			if err != nil {
				t.Fatal(err)
			}
			if err := p.Enable(ctx, "127.0.0.1:31923"); err == nil || !strings.Contains(err.Error(), "PAC") {
				t.Fatal("expected PAC conflict", err)
			}
			if after, err := os.ReadFile(store); err != nil || string(data) != string(after) {
				t.Fatal("PAC configuration changed")
			}
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("unexpected journal after rejection")
			}
		})
	}
}
