//go:build linux && !android && desktopcheck

package platform

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"nelan/tests/testutil"
)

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
			home := testutil.PrivateDesktop(t, desktop.name, desktop.version)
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
