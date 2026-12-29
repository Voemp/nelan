//go:build e2e && !android && !ios

package desktop

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/egoist/mygo"
	_ "github.com/egoist/mygo/plugins/automation"

	"nelan/internal/store"
	"nelan/internal/ui"
)

type memorySecrets struct{ entries sync.Map }

func (m *memorySecrets) Get(key string) ([]byte, error) {
	if b, ok := m.entries.Load(key); ok {
		return bytes.Clone(b.([]byte)), nil
	}
	return nil, mygo.ErrSecretNotFound
}
func (m *memorySecrets) Set(key string, b []byte) error {
	m.entries.Store(key, bytes.Clone(b))
	return nil
}
func (m *memorySecrets) Delete(key string) error { m.entries.Delete(key); return nil }

func init() {
	if os.Getenv("NELAN_CONFIG_DIR") != "" {
		isolatedDesktop = true
		var width, height int
		if _, err := fmt.Sscanf(os.Getenv("NELAN_E2E_SIZE"), "%dx%d", &width, &height); err == nil &&
			width >= 840 && width <= 1600 && height >= 560 && height <= 1000 {
			mygo.App.OnWindowCreated(func(w *mygo.Window) { w.SetSize(width, height) })
		}
		secretBackend = func() store.Secrets { return &memorySecrets{} }
		configureDesktop = func(r *runtimeOptions, c *workspace.ClientOptions) {
			r.guard = nil
			if file := os.Getenv("NELAN_MIHOMO_TEST_BINARY"); filepath.IsAbs(file) {
				r.binary = file
			}
			if c != nil {
				c.PickYAML = func(context.Context) (string, error) {
					return filepath.Join(r.dir, "sample.yaml"), nil
				}
				c.SaveAs = func(_ context.Context, name string) (string, error) {
					return filepath.Join(r.dir, "export-"+filepath.Base(name)), nil
				}
			}
		}
	}
	if os.Getenv("NELAN_E2E_REQUEST_QUIT") == "1" {
		mygo.App.WhenReady(func() {
			time.AfterFunc(800*time.Millisecond, func() { mygo.App.Quit() })
		})
	}
}
