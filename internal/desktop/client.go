//go:build !android && !ios

package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"nelan/internal/access"
	"nelan/internal/app"
	"nelan/internal/client"
	"nelan/internal/device"
	"nelan/internal/mihomo"
	"nelan/internal/platform/tunguard"
	"nelan/internal/store"
	"nelan/internal/ui"
)

type runtimeOptions struct {
	dir, binary string
	secrets     store.Secrets
	service     *app.Service
	modes       workspace.NetworkOptions
	notify      func(device.Notification)
	retire      func(uint64)
	guard       client.Guard
}

func clientTrayText(c *workspace.ClientOptions) string {
	return trayConnection(c.Manager.State(), c.Mesh)
}

func trayConnection(s *client.State, mesh interface{ Snapshot() device.Snapshot }) string {
	switch {
	case s.TerminalRecovery != 0:
		return "nelan · 系统代理待恢复"
	case s.NetworkRecovery != 0:
		return "nelan · 本机网络待恢复"
	case s.Terminal:
		if mesh == nil {
			return "nelan · 设备出口已暂停"
		}
		if status := mesh.Snapshot(); status.Blocked || status.Mode != device.Remote {
			return "nelan · 设备出口已暂停"
		}
		return "nelan · 设备出口"
	case s.Problem != "":
		return "nelan · 需要检查"
	case s.Tun:
		return "nelan · TUN"
	case s.Proxy:
		if s.ProxyTarget == "" {
			return "nelan · 安全接入系统代理"
		}
		return "nelan · 系统代理"
	case s.Running:
		return "nelan · 内核运行中"
	case s.Document != nil:
		return "nelan · 内核已停止"
	}
	return ""
}

func newClient(o runtimeOptions) (*workspace.ClientOptions, error) {
	dir := filepath.Join(o.dir, "mihomo")
	engine := mihomo.New(filepath.Join(dir, "resources"), o.binary)
	bridge := access.New(o.service)
	m, err := client.Open(client.Options{Dir: dir, Core: engine, Proxy: o.modes.Proxy, Legacy: o.modes.TUN,
		Guard: o.guard, Service: o.service, Access: bridge})
	if err != nil {
		_ = bridge.Close()
		return nil, err
	}
	opts := &workspace.ClientOptions{Manager: m, Dir: o.dir, Secrets: o.secrets, SetTheme: applyTheme}
	mesh, err := device.New(device.Options{
		Dir: o.dir, Secrets: o.secrets, Notify: o.notify, RetireNotification: o.retire,
		Ready: m.Ready, DialContext: m.DialContext, MihomoSnapshot: engine.Snapshot,
		IsProtected: func(address string) bool { return bridge.Protected("tcp", address) },
		DialPeer:    bridge.DialDevice,
		SecureReady: func() bool {
			status := bridge.Status()
			if !status.Enabled || status.Guarding || status.Forwarded == 0 {
				return false
			}
			for _, p := range o.service.AccessScope().Profiles {
				if p.Online {
					return true
				}
			}
			return false
		},
		Config: func(ctx context.Context) ([]byte, error) {
			s := m.State()
			if s.Document == nil || s.DiskChanged {
				return nil, client.ErrNoConfig
			}
			return bytes.Clone(s.Document.Raw), ctx.Err()
		},
		Diagnostics: func(ctx context.Context) ([]byte, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			s := m.State()
			// Device-wide health only. Per-flow evidence is handled by the
			// authenticated relay. No foreign targets, logs or account data.
			return json.Marshal(struct {
				Running   bool   `json:"running"`
				Version   string `json:"kernelVersion"`
				Tunnel    bool   `json:"tunnel"`
				Proxy     bool   `json:"systemProxy"`
				Attention bool   `json:"attention"`
				Recovery  bool   `json:"recovery,omitempty"`
			}{s.Running, s.Process.Version, s.Tun, s.Proxy, s.Problem != "", s.NetworkRecovery != 0 || s.TerminalRecovery != 0})
		},
	})
	if err != nil {
		opts.DeviceError = err.Error()
		return opts, nil
	}
	bridge.SetAuthorizer(func(id string) bool {
		s := mesh.Snapshot()
		peer, ok := s.Peer(id)
		return ok && s.Enabled && s.Sharing && s.Self.Online && peer.Online && peer.Permissions.Exit && peer.Permissions.Secure
	})
	opts.Mesh = mesh
	opts.Takeover = func(ctx context.Context, remote bool) error { return m.Takeover(ctx, remote, mesh.DialContext) }
	return opts, nil
}

func closeClient(options *workspace.ClientOptions) error {
	if options == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// Release the system proxy before tearing down the terminal service.
	err := options.Manager.Close(ctx)
	if options.Mesh != nil {
		err = errors.Join(err, options.Mesh.Close())
	}
	return err
}

func applyTheme(theme string) {
	switch theme {
	case "light":
		mygo.Theme.SetSource(mygo.ThemeLight)
	case "dark":
		mygo.Theme.SetSource(mygo.ThemeDark)
	default:
		mygo.Theme.SetSource(mygo.ThemeSystem)
	}
}

func newGuard(dir string) client.Guard {
	return client.RouteGuard{Guard: tunguard.New(filepath.Join(dir, "mihomo-tun.json"), nil)}
}

func attachDialogs(o *workspace.ClientOptions, window func() *mygo.Window) {
	yaml := mygo.FileFilter{Name: "Mihomo YAML", Extensions: []string{"yaml", "yml"}}
	o.PickYAML = func(ctx context.Context) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: window(), Title: "导入已有 YAML", Filters: []mygo.FileFilter{yaml}})
		if err != nil || len(paths) == 0 {
			return "", err
		}
		return paths[0], ctx.Err()
	}
	o.SaveAs = func(ctx context.Context, name string) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		filter := yaml
		if strings.HasSuffix(name, ".csv") {
			filter = mygo.FileFilter{Name: "CSV", Extensions: []string{"csv"}}
		}
		if strings.HasSuffix(name, ".json") {
			filter = mygo.FileFilter{Name: "JSON", Extensions: []string{"json"}}
		}
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: window(), Title: "导出到本机", DefaultPath: name, Filters: []mygo.FileFilter{filter}})
		if err != nil {
			return "", err
		}
		return path, ctx.Err()
	}
}
