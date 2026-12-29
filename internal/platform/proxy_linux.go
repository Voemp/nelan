//go:build linux && !android

package platform

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	gnomeProxy = "GNOME"
	kdeProxy   = "KDE"
)

type desktopCommand func(context.Context, string, ...string) (string, error)

// Proxy serializes all calls. observed is the read that authorized the next
// write, updated only after an individual change has been read back.
type desktopProxy struct {
	name     string
	version  string
	run      desktopCommand
	observed ServiceProxy
}

// ProxySupported is a build capability. Report a missing session, unsupported
// desktop or unavailable settings tool through OpenProxy, not a silent no-op.
func ProxySupported() bool { return true }

func newProxyBackend() (proxyBackend, error) {
	return linuxDesktop(os.Getenv, exec.LookPath, runDesktopCommand)
}

func linuxDesktop(env func(string) string, lookPath func(string) (string, error), run desktopCommand) (*desktopProxy, error) {
	if env("DBUS_SESSION_BUS_ADDRESS") == "" {
		return nil, errors.New("Linux 系统代理需要当前桌面用户的 D-Bus 会话")
	}
	desktop := env("XDG_CURRENT_DESKTOP")
	if desktop == "" {
		desktop = env("DESKTOP_SESSION")
	}
	var gnome, kde bool
	for _, token := range strings.Split(strings.ToLower(desktop), ":") {
		switch token {
		case "gnome", "gnome-classic", "unity", "ubuntu":
			gnome = true
		case "kde", "plasma", "plasmawayland", "plasmax11":
			kde = true
		}
	}
	if gnome == kde {
		return nil, errors.New("无法确定 Linux 桌面，系统代理仅支持 GNOME 或 KDE Plasma")
	}
	if gnome {
		if backend := env("GSETTINGS_BACKEND"); backend != "" && backend != "dconf" {
			return nil, errors.New("GNOME 未使用 dconf，无法确认系统代理设置会持久生效")
		}
		if _, err := lookPath("gsettings"); err != nil {
			return nil, errors.New("GNOME 系统代理需要 gsettings 和 org.gnome.system.proxy 架构")
		}
		return &desktopProxy{name: gnomeProxy, run: run}, nil
	}
	for _, version := range []string{"6", "5"} {
		if preferred := env("KDE_SESSION_VERSION"); preferred != "" && version != preferred {
			continue
		}
		_, readErr := lookPath("kreadconfig" + version)
		_, writeErr := lookPath("kwriteconfig" + version)
		if readErr == nil && writeErr == nil {
			return &desktopProxy{name: kdeProxy, version: version, run: run}, nil
		}
	}
	return nil, errors.New("KDE 系统代理需要与 Plasma 版本匹配的 kreadconfig 和 kwriteconfig（5 或 6）")
}

func runDesktopCommand(ctx context.Context, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		// stderr can include a PAC URL, credentials or rejected key values.
		return "", fmt.Errorf("%s 未能读写当前用户的桌面代理设置：%w", name, err)
	}
	return strings.TrimSuffix(string(out), "\n"), nil
}

func (b *desktopProxy) Read(ctx context.Context) (*ProxySettings, error) {
	current, err := b.read(ctx)
	if err != nil {
		return nil, err
	}
	b.observed = current
	return &ProxySettings{Services: []ServiceProxy{current}}, nil
}

func (b *desktopProxy) read(ctx context.Context) (ServiceProxy, error) {
	if b.name == gnomeProxy {
		return b.readGNOME(ctx)
	}
	return b.readKDE(ctx)
}

// Each desktop activates both endpoints with one key. Turn that key on last
// and undo the steps in reverse. Every crash state on either path is then a
// prefix of the same forward sequence, including a single GNOME host write.
type desktopStep struct {
	next ServiceProxy
	args []string
}

func (b *desktopProxy) steps(from, to ServiceProxy) []desktopStep {
	var steps []desktopStep
	appendStep := func(next ServiceProxy, args ...string) {
		if next != from {
			steps = append(steps, desktopStep{next, args})
			from = next
		}
	}
	mode := func() {
		next := from
		next.Web.Enabled, next.Secure.Enabled = to.Web.Enabled, to.Secure.Enabled
		if b.name == gnomeProxy {
			value := "'none'"
			if to.Web.Enabled {
				value = "'manual'"
			}
			appendStep(next, "gsettings", "set", gnomeSchema, "mode", value)
		} else {
			next.UnsetKeys = next.UnsetKeys&^kdeMode | to.UnsetKeys&kdeMode
			value := "0"
			if to.Web.Enabled {
				value = "1"
			}
			appendStep(next, b.kdeWrite("ProxyType", value, next.UnsetKeys&kdeMode != 0)...)
		}
	}
	if !to.Web.Enabled {
		mode()
	}
	protocols := []string{"http", "https"}
	if !to.Web.Enabled {
		slices.Reverse(protocols)
	}
	for _, protocol := range protocols {
		target, mask := to.Web, kdeHTTP
		field := func(s *ServiceProxy) *Endpoint { return &s.Web }
		if protocol == "https" {
			target, mask = to.Secure, kdeHTTPS
			field = func(s *ServiceProxy) *Endpoint { return &s.Secure }
		}
		if b.name == kdeProxy {
			next := from
			field(&next).Server, field(&next).Port = target.Server, target.Port
			next.UnsetKeys = next.UnsetKeys&^mask | to.UnsetKeys&mask
			appendStep(next, b.kdeWrite(protocol+"Proxy", kdeEndpoint(target), next.UnsetKeys&mask != 0)...)
			continue
		}
		schema := gnomeSchema + "." + protocol
		host := func() {
			next := from
			field(&next).Server = target.Server
			appendStep(next, "gsettings", "set", schema, "host", "'"+target.Server+"'")
		}
		port := func() {
			next := from
			field(&next).Port = target.Port
			appendStep(next, "gsettings", "set", schema, "port", strconv.Itoa(target.Port))
		}
		if to.Web.Enabled {
			host()
			port()
		} else {
			port()
			host()
		}
	}
	if to.Web.Enabled {
		mode()
	}
	return steps
}

func (b *desktopProxy) restoreTargets(j journal, current *ProxySettings) ([]ServiceProxy, error) {
	if len(j.Written.Services) != 1 || len(j.Saved.Services) != 1 || j.Written.Services[0].Name != b.name {
		return nil, errors.New("恢复日志属于其他桌面，请在原桌面会话中恢复")
	}
	saved, written, cur := j.Saved.Services[0], j.Written.Services[0], current.Services[0]
	if saved.Name != b.name || saved.Web.Enabled || saved.Secure.Enabled ||
		saved.PACEnabled || saved.PACURL != "" || written.UnsetKeys != 0 || written.PACEnabled || written.PACURL != "" ||
		!b.validSaved(saved) {
		return nil, errors.New("桌面代理恢复日志包含无效的原始设置")
	}
	if cur == saved {
		return nil, nil
	}
	for _, step := range b.steps(saved, written) {
		if cur == step.next {
			return []ServiceProxy{saved}, nil
		}
	}
	return nil, errors.New("桌面代理在接管期间已被其他程序修改，已保留当前设置")
}

func (b *desktopProxy) validSaved(s ServiceProxy) bool {
	if !validDesktopHost(s.Web.Server) || !validDesktopHost(s.Secure.Server) ||
		s.Web.Port < 0 || s.Web.Port > 65535 || s.Secure.Port < 0 || s.Secure.Port > 65535 {
		return false
	}
	if b.name == gnomeProxy {
		return s.UnsetKeys == 0
	}
	return s.UnsetKeys&^(kdeMode|kdeHTTP|kdeHTTPS) == 0 &&
		(s.UnsetKeys&kdeHTTP == 0 || s.Web == (Endpoint{})) &&
		(s.UnsetKeys&kdeHTTPS == 0 || s.Secure == (Endpoint{})) &&
		(s.Web.Server == "") == (s.Web.Port == 0) && (s.Secure.Server == "") == (s.Secure.Port == 0)
}

func validDesktopHost(host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Zone() == ""
	}
	if len(host) > 253 || strings.HasPrefix(host, "-") {
		return false
	}
	for _, c := range host {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == '_') {
			return false
		}
	}
	return true
}

func (b *desktopProxy) WriteService(ctx context.Context, target ServiceProxy) error {
	if target.Name != b.name || b.observed.Name != b.name {
		return errors.New("未读取对应的桌面代理设置")
	}
	steps := b.steps(b.observed, target)
	if b.name == gnomeProxy {
		for _, step := range steps {
			writable, err := b.run(ctx, "gsettings", "writable", step.args[2], step.args[3])
			if err != nil {
				return err
			}
			if writable != "true" {
				return fmt.Errorf("GNOME 代理设置 %s %s 不可写", step.args[2], step.args[3])
			}
		}
	}
	current, err := b.read(ctx)
	if err != nil {
		return err
	}
	if current != b.observed {
		return errors.New("桌面代理设置在写入前已改变，已停止接管")
	}
	for _, step := range steps {
		if _, err := b.run(ctx, step.args[0], step.args[1:]...); err != nil {
			return err
		}
		current, err = b.read(ctx)
		if err != nil {
			return err
		}
		if current != step.next {
			return errors.New("桌面代理写入后校验失败，设置未生效或已被其他程序修改")
		}
		b.observed = current
	}
	return nil
}

func (b *desktopProxy) Notify() {
	if b.name == kdeProxy {
		_, _ = b.run(context.Background(), "dbus-send", "--session", "--type=signal", "/KIO/Scheduler",
			"org.kde.KIO.Scheduler.reparseSlaveConfiguration", "string:")
	}
}
