//go:build !android && !ios

package desktop

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"nelan/internal/app"
	"nelan/internal/client"
)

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
