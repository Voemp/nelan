//go:build !android && !ios

package desktop

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"nelan/internal/app"
	"nelan/internal/client"
	"nelan/internal/device"
)

func TestTrayShowsRecoveryBeforeTerminalState(t *testing.T) {
	mesh, err := device.New(device.Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer mesh.Close()
	s := &client.State{Terminal: true, TerminalRecovery: 1, Problem: "pending", Proxy: true}
	if got := trayConnection(s, mesh); got != "nelan · 系统代理待恢复" {
		t.Fatal(got)
	}
	s.TerminalRecovery = 0
	if got := trayConnection(s, mesh); got != "nelan · 设备出口已暂停" {
		t.Fatal(got)
	}
	s.Terminal = false
	if got := trayConnection(s, mesh); got != "nelan · 需要检查" {
		t.Fatal(got)
	}
	s.NetworkRecovery = 2
	if got := trayConnection(s, mesh); got != "nelan · 本机网络待恢复" {
		t.Fatal(got)
	}
}

func TestOpenClientStartsNoServicesOrDefaultProfile(t *testing.T) {
	dir := t.TempDir()
	svc, err := app.Open(filepath.Join(dir, "config.json"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	for _, broken := range []bool{false, true} {
		if broken {
			if err = os.WriteFile(filepath.Join(dir, "device-grants.json"), []byte("{"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		o, err := newClient(runtimeOptions{service: svc, dir: dir, binary: filepath.Join(dir, "absent")})
		if err != nil {
			t.Fatal(err)
		}
		if err = o.Manager.Start(t.Context(), true); err != nil {
			t.Fatal(err)
		}
		if o.Manager.State().Running || o.Manager.State().Document != nil || o.Manager.Access().Status().Enabled {
			t.Fatal("unexpected startup")
		}
		if !errors.Is(o.Manager.Start(t.Context(), false), client.ErrNoConfig) {
			t.Fatal("started without config")
		}
		if broken {
			if o.Mesh != nil || o.DeviceError == "" {
				t.Fatal("accepted invalid permissions")
			}
		} else if o.Mesh == nil || o.Mesh.Snapshot().Enabled || o.Mesh.Snapshot().Sharing || o.Takeover == nil {
			t.Fatal("not initialized safely")
		}
		if err = closeClient(o); err != nil {
			t.Fatal(err)
		}
	}
}
