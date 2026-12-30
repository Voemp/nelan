//go:build linux && !android && linuxnetcheck

package workspace

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"nelan/internal/app"
	"nelan/internal/client"
	"nelan/internal/mihomo"
	"nelan/internal/platform"
	"nelan/internal/platform/tunguard"
	"nelan/tests/testutil"
)

// The tester drives the same home controls as a desktop window. GNOME's
// settings service and the kernel TUN both live in disposable environments.
func TestIsolatedHomeSwitches(t *testing.T) {
	testutil.IsolatedNetwork(t, func(t *testing.T, bin string) {
		dir := testutil.PrivateDesktop(t, "GNOME", "")
		t.Setenv("NELAN_CONFIG_DIR", dir)
		ctx := t.Context()
		run := func(command string, args ...string) string {
			t.Helper()
			out, err := exec.CommandContext(ctx, command, args...).CombinedOutput()
			if err != nil {
				t.Fatalf("%s %v: %s %v", command, args, out, err)
			}
			return strings.TrimSpace(string(out))
		}
		const schema = "org.gnome.system.proxy"
		run("gsettings", "set", schema+".http", "port", "31380")
		if f, err := os.Stat(filepath.Join(dir, "dconf", "nelantest")); err != nil || f.Size() == 0 {
			t.Fatal("private dconf database missing", err)
		}
		run("ip", "link", "add", "lab0", "type", "dummy")
		run("ip", "link", "set", "lab0", "up")
		run("ip", "addr", "add", "192.0.2.11/24", "dev", "lab0")
		run("ip", "route", "add", "default", "via", "192.0.2.1", "dev", "lab0")
		rules := run("ip", "rule", "show")
		proxyLog := filepath.Join(dir, "system-proxy.json")
		tunLog := filepath.Join(dir, "mihomo-tun.json")
		p, err := platform.OpenProxy(proxyLog)
		if err != nil {
			t.Fatal(err)
		}
		secrets := testSecrets{}
		svc, err := app.Open(filepath.Join(dir, "config.json"), secrets, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(svc.Close)
		proxy := app.NewProxyMode(p, svc.DialHTTPContext)
		core := mihomo.New(filepath.Join(dir, "resources"), bin)
		m, err := client.Open(client.Options{Dir: filepath.Join(dir, "mihomo"), Core: core, Service: svc, Proxy: proxy,
			Guard: client.RouteGuard{Guard: tunguard.New(tunLog, nil)}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := m.Close(context.Background()); err != nil {
				t.Error(err)
			}
			if err := proxy.Close(context.Background()); err != nil {
				t.Error(err)
			}
		})
		port := testutil.MixedLoopback(t).Port
		raw := fmt.Sprintf(`# original
mixed-port: %d
mode: rule
geo-auto-update: false
ipv6: false
allow-lan: false
tun:
  enable: false # mode
  auto-route: true
  device: ui-test0
  stack: gvisor
  dns-mode: disabled
  route-address: [198.18.0.0/16]
rules:
  - IP-CIDR,127.0.0.1/32,DIRECT,no-resolve
  - MATCH,REJECT
`, port)
		path := filepath.Join(dir, "input.yaml")
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		o := &ClientOptions{Manager: m, Dir: dir, Secrets: secrets, PickYAML: func(context.Context) (string, error) { return path, nil }}
		w := &clientTester{ClientOptions: o, service: svc, t: t}
		w.Tester = ui.NewTester(View(svc, "", NetworkOptions{Client: o, Proxy: proxy}), 1360, 860)
		t.Cleanup(func() { assertCleanUI(t, w.Tester); w.Close() })
		w.awaitLive("启动检查", func() bool { return !w.has("正在检查启动状态") })
		w.press("导入已有 YAML")
		w.awaitLive("导入预览", func() bool { return w.has("确认应用全部") })
		w.press("确认应用全部")
		w.awaitLive("内核启动", func() bool { return w.has("停止内核") })
		check := func(system, tun, undo bool) {
			t.Helper()
			w.awaitLive("系统接管变化", func() bool {
				p, ok := w.AccessByRole(ui.RoleSwitch, "系统代理")
				v, found := w.AccessByRole(ui.RoleSwitch, "TUN")
				return ok && found && !p.Disabled && !v.Disabled && p.Checked == system && v.Checked == tun && w.has("撤销切换") == undo
			})
			state := m.State()
			if !state.Running || state.Proxy != system || state.Tun != tun || state.NetworkRecovery != 0 {
				t.Fatal("controller and UI disagree", state.Problem)
			}
			mode := run("gsettings", "get", schema, "mode")
			httpPort := run("gsettings", "get", schema+".http", "port")
			if system {
				if mode != "'manual'" || httpPort != fmt.Sprint(port) || run("gsettings", "get", schema+".https", "port") != httpPort || run("gsettings", "get", schema+".http", "host") != "'127.0.0.1'" {
					t.Fatal("not the expected proxy", mode, httpPort)
				}
			} else if mode != "'none'" || httpPort != "31380" {
				t.Fatal("proxy not restored", mode, httpPort)
			}
			for name, present := range map[string]bool{proxyLog: system, tunLog: tun} {
				if _, err := os.Stat(name); present && err != nil || !present && !os.IsNotExist(err) {
					t.Fatal("journal mismatch", name, err)
				}
			}
			_, ifaceErr := net.InterfaceByName("ui-test0")
			if (ifaceErr == nil) != tun || (run("ip", "rule", "show") != rules) != tun {
				t.Fatal("kernel state differs from UI", ifaceErr)
			}
			want := strings.Replace(raw, "enable: false", "enable: "+strconv.FormatBool(tun), 1)
			data, err := os.ReadFile(filepath.Join(m.Dir(), "config.yaml"))
			if err != nil || string(data) != want || !bytes.Equal(data, client.Raw(state.Document)) {
				t.Fatalf("unexpected change to approved YAML: %q %v", data, err)
			}
			t.Logf("system=%v tun=%v undo=%v; controls, GNOME, RPDB, original YAML and journals agree", system, tun, undo)
		}
		check(false, false, false)
		w.press("系统代理")
		check(true, false, true)

		// A competing policy rule must be left in place.
		// Keep one request stream open through the mixed port so we also
		// detect a core restart hidden by otherwise successful rollback.
		peer := liveLoopbackStream(t, port)
		before, change := peer(), m.State().Change
		run("ip", "rule", "add", "priority", "9001", "to", "203.0.113.0/24", "lookup", "main")
		occupied := run("ip", "rule", "show")
		w.press("TUN")
		w.awaitLive("路由冲突提示", func() bool {
			return strings.Contains(strings.Join(w.Texts(), " "), "TUN 接管冲突")
		})
		if occupied == rules || run("ip", "rule", "show") != occupied || peer() != before || m.State().Change != change {
			t.Fatal("failed takeover changed policy, live connection or undo")
		}
		run("ip", "rule", "del", "priority", "9001", "to", "203.0.113.0/24", "lookup", "main")
		check(true, false, true)
		w.press("撤销切换")
		check(false, false, false)
		w.press("系统代理")
		check(true, false, true)
		w.press("TUN")
		check(false, true, true)
		w.press("撤销切换")
		check(true, false, false)
		w.press("TUN")
		check(false, true, true)
		w.press("系统代理")
		check(true, false, true)
		w.press("撤销切换")
		check(false, true, false)
		w.press("TUN")
		check(false, false, true)

		const pac = "https://policy.invalid/desktop.pac"
		run("gsettings", "set", schema, "autoconfig-url", pac)
		change = m.State().Change
		w.press("系统代理")
		w.awaitLive("PAC 冲突提示", func() bool {
			return strings.Contains(strings.Join(w.Texts(), " "), "PAC 自动配置")
		})
		check(false, false, true)
		if run("gsettings", "get", schema, "autoconfig-url") != "'"+pac+"'" || m.State().Change != change ||
			strings.Contains(strings.Join(w.Texts(), " "), pac) {
			t.Fatal("failed takeover changed or exposed PAC address or changed undo")
		}
		run("gsettings", "set", schema, "autoconfig-url", "")
		w.press("撤销切换")
		check(false, true, false)
		w.press("TUN")
		check(false, false, true)
	})
}

func liveLoopbackStream(t *testing.T, port int) func() string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Peer", r.RemoteAddr)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	tr := &http.Transport{Proxy: http.ProxyURL(&url.URL{Scheme: "socks5", Host: client.Loopback(port)})}
	c := &http.Client{Transport: tr, Timeout: 5 * time.Second}
	t.Cleanup(c.CloseIdleConnections)
	return func() string {
		t.Helper()
		resp, err := c.Get(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		addr := resp.Header.Get("X-Peer")
		if resp.StatusCode != http.StatusNoContent || addr == "" {
			t.Fatal("missing loopback response")
		}
		return addr
	}
}
