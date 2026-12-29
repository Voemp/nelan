//go:build linux && !android

package platform

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A fake command runner models persistent desktop settings across new Proxy
// instances. No installed desktop, shell, session bus or network is involved.
type fakeDesktop struct {
	t       *testing.T
	desktop string
	path    string
	values  map[string]string
	writes  []string
	onWrite func(key string) error
	locked  string
	ignore  string
	notify  int
}

func newFakeDesktop(t *testing.T, name string) *fakeDesktop {
	f := &fakeDesktop{t: t, desktop: name, path: filepath.Join(t.TempDir(), "system-proxy.json")}
	if name == gnomeProxy {
		f.values = map[string]string{
			"mode": "'none'", "autoconfig-url": "''", "http.use-authentication": "false",
			"socks.host": "''", "ftp.host": "''",
			"http.host": "'old.test'", "http.port": "8080", "https.host": "''", "https.port": "0",
		}
	} else {
		f.values = map[string]string{"httpsProxy": "http://old.test 8443"}
	}
	return f
}

func (f *fakeDesktop) backend() *desktopProxy {
	return &desktopProxy{name: f.desktop, version: "6", run: f.run}
}

func (f *fakeDesktop) run(ctx context.Context, name string, args ...string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var key, value string
	switch name {
	case "gsettings":
		key = strings.TrimPrefix(strings.TrimPrefix(args[1], gnomeSchema)+"."+args[2], ".")
		v, exists := f.values[key]
		if !exists {
			f.t.Fatalf("unexpected key %s", key)
		}
		switch args[0] {
		case "get":
			return v, nil
		case "writable":
			if f.locked == key {
				return "false", nil
			}
			return "true", nil
		case "set":
			value = args[3]
		default:
			f.t.Fatalf("unexpected gsettings command %v", args)
		}
	case "kreadconfig6", "kwriteconfig6":
		if !slices.Equal(args[:5], []string{"--file", "kioslaverc", "--group", "Proxy Settings", "--key"}) {
			f.t.Fatalf("unexpected KDE flags %v", args)
		}
		key = args[5]
		if name == "kreadconfig6" {
			if v, ok := f.values[key]; ok {
				return v, nil
			}
			if args[6] != "--default" {
				f.t.Fatalf("missing default %v", args)
			}
			return args[7], nil
		}
		value = args[6]
	case "dbus-send":
		f.notify++
		return "", nil
	default:
		f.t.Fatalf("unexpected command %s", name)
	}
	if _, found, err := readJournal(f.path); !found || err != nil {
		f.t.Fatalf("write %s without valid journal: %v", key, err)
	}
	f.writes = append(f.writes, key)
	if f.ignore != key {
		if value == "--delete" {
			delete(f.values, key)
		} else {
			f.values[key] = value
		}
	}
	if f.onWrite != nil {
		return "", f.onWrite(key)
	}
	return "", nil
}

func TestLinuxDesktopSelection(t *testing.T) {
	for _, tc := range []struct{ desktop, version, missing, want string }{
		{"ubuntu:GNOME", "", "", gnomeProxy}, {"GNOME", "", "gsettings", ""},
		{"KDE", "5", "kwriteconfig6", kdeProxy}, {"plasma", "6", "kreadconfig6", ""},
		{"KDE", "", "kreadconfig6", kdeProxy}, {"GNOME:KDE", "", "", ""}, {"XFCE", "", "", ""},
	} {
		env := map[string]string{"XDG_CURRENT_DESKTOP": tc.desktop, "DBUS_SESSION_BUS_ADDRESS": "mock", "KDE_SESSION_VERSION": tc.version}
		b, err := linuxDesktop(func(k string) string { return env[k] }, func(name string) (string, error) {
			if name == tc.missing {
				return "", os.ErrNotExist
			}
			return name, nil
		}, nil)
		if tc.want == "" && err == nil || tc.want != "" && (err != nil || b.name != tc.want) {
			t.Fatalf("%+v: backend=%v err=%v", tc, b, err)
		}
	}
	if _, err := linuxDesktop(func(string) string { return "" }, nil, nil); err == nil || !strings.Contains(err.Error(), "D-Bus") {
		t.Fatalf("no desktop session: %v", err)
	}
}

func TestLinuxProxyRefusesForeignSettings(t *testing.T) {
	for _, tc := range []struct{ desktop, key, value string }{
		{kdeProxy, "Proxy Config Script", kdeAbsent},
		{gnomeProxy, "mode", "'auto'"}, {gnomeProxy, "mode", "'manual'"}, {gnomeProxy, "mode", "'other'"},
		{gnomeProxy, "autoconfig-url", "'https://hidden@pac/'"}, {gnomeProxy, "http.use-authentication", "true"},
		{gnomeProxy, "socks.host", "'test'"}, {gnomeProxy, "ftp.host", "'test'"}, {gnomeProxy, "https.port", "70000"},
		{gnomeProxy, "http.host", "'http://hidden@proxy/'"},
		{kdeProxy, "ProxyType", "1"}, {kdeProxy, "ProxyType", "2"}, {kdeProxy, "ProxyType", "3"}, {kdeProxy, "ProxyType", "4"},
		{kdeProxy, "ProxyType", ""}, {kdeProxy, "Proxy Config Script", "https://hidden@pac/"}, {kdeProxy, "socksProxy", "socks5://proxy 1080"},
		{kdeProxy, "ftpProxy", "http://example 8080"}, {kdeProxy, "httpProxy", "http://hidden@test 8080"},
	} {
		f := newFakeDesktop(t, tc.desktop)
		f.values[tc.key] = tc.value
		p, err := openProxy(f.path, f.backend())
		if err != nil {
			t.Fatal(err)
		}
		err = p.Enable(t.Context(), "127.0.0.1:7890")
		if err == nil || strings.Contains(err.Error(), "hidden") || len(f.writes) != 0 {
			t.Fatalf("%+v unexpectedly changed settings or exposed values: %v", tc, err)
		}
		journalGone(t, f.path)
	}
}

func TestLinuxProxyRecoversEveryInterruptedWrite(t *testing.T) {
	for _, name := range []string{gnomeProxy, kdeProxy} {
		t.Run(name, func(t *testing.T) {
			n := 5
			mode := "mode"
			if name == kdeProxy {
				n, mode = 3, "ProxyType"
			}
			for cut := 1; cut <= 2*n; cut++ {
				f := newFakeDesktop(t, name)
				before := maps.Clone(f.values)
				p, err := openProxy(f.path, f.backend())
				if err != nil {
					t.Fatal(err)
				}
				crash := errors.New("simulated process exit")
				f.onWrite = func(key string) error {
					if (key == mode) != (len(f.writes) == n || len(f.writes) == n+1) {
						t.Fatalf("unsafe ordering: %v", f.writes)
					}
					if len(f.writes) == cut {
						panic(crash)
					}
					return nil
				}
				func() {
					defer func() {
						if r := recover(); r != crash {
							t.Fatalf("write %d did not simulate exit: %v", cut, r)
						}
					}()
					if err := p.Enable(t.Context(), "[::1]:7890"); err != nil {
						t.Fatal(err)
					}
					if err := p.Disable(t.Context()); err != nil {
						t.Fatal(err)
					}
				}()
				f.onWrite = nil
				if _, err := openProxy(f.path, f.backend()); err != nil {
					t.Fatalf("cut %d: %v", cut, err)
				}
				if !maps.Equal(f.values, before) {
					t.Fatalf("cut %d lost desktop settings: %+v", cut, f.values)
				}
				journalGone(t, f.path)
			}
		})
	}
}

func TestLinuxProxyRollsBackUnknownOutcome(t *testing.T) {
	for _, name := range []string{gnomeProxy, kdeProxy} {
		f := newFakeDesktop(t, name)
		before := maps.Clone(f.values)
		p, err := openProxy(f.path, f.backend())
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		f.onWrite = func(string) error {
			if len(f.writes) == 2 {
				cancel()
				return context.Canceled
			}
			return nil
		}
		if err := p.Enable(ctx, "127.0.0.1:7890"); err == nil {
			t.Fatal("expected failure")
		}
		if !maps.Equal(f.values, before) {
			t.Fatalf("%s partial rollback failed: %v", name, f.values)
		}
		journalGone(t, f.path)
	}
}

func TestLinuxProxyRefusesDriftAndWrongDesktop(t *testing.T) {
	f := newFakeDesktop(t, gnomeProxy)
	p, err := openProxy(f.path, f.backend())
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Enable(t.Context(), "127.0.0.1:7890"); err != nil {
		t.Fatal(err)
	}
	kde := newFakeDesktop(t, kdeProxy)
	if _, err := openProxy(f.path, kde.backend()); err == nil || len(kde.writes) != 0 {
		t.Fatalf("cross-desktop recovery: %v", err)
	}
	f.values["https.host"] = "'other.test'"
	n := len(f.writes)
	if err := p.Disable(t.Context()); err == nil || len(f.writes) != n {
		t.Fatalf("overrode another proxy: %v", err)
	}
	if _, found, err := readJournal(f.path); !found || err != nil {
		t.Fatalf("journal lost: %v", err)
	}
	f.values["https.host"] = "'127.0.0.1'"
	f.values["mode"] = "'auto'"
	if err := p.Disable(t.Context()); err == nil || len(f.writes) != n {
		t.Fatalf("overrode PAC: %v", err)
	}
	f.values["mode"] = "'none'"
	if err := p.Disable(t.Context()); err != nil {
		t.Fatal(err)
	}
	journalGone(t, f.path)
}

func TestLinuxProxyChecksPolicyAndReadback(t *testing.T) {
	for _, locked := range []bool{true, false} {
		f := newFakeDesktop(t, gnomeProxy)
		if locked {
			f.locked = "mode"
		} else {
			f.ignore = "http.port"
		}
		before := maps.Clone(f.values)
		p, err := openProxy(f.path, f.backend())
		if err != nil {
			t.Fatal(err)
		}
		if err := p.Enable(t.Context(), "127.0.0.1:7890"); err == nil {
			t.Fatal("ignored policy or verification failure")
		}
		if !maps.Equal(f.values, before) || locked && len(f.writes) > 0 {
			t.Fatalf("policy or failed rollback: %v", f.writes)
		}
		journalGone(t, f.path)
	}
}
