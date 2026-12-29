package app

import (
	"path/filepath"
	"testing"

	"github.com/egoist/mygo"
	"nelan/internal/store"
)

func TestAccessMigrationAndPersistedGate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	vault := &loginTestVault{maxSizedBaseSecrets: newMaxSizedBaseSecrets(mygo.MaxSecretSize)}
	open := func() *Service {
		s, err := Open(path, vault, nil)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	first := open()
	if first.AccessEnabled() {
		t.Fatal("fresh install enabled access")
	}
	first.Close()
	cfg := store.Config{Version: 1, Profiles: []store.Profile{{ID: "a", Name: "A", AutoLogin: true, Remember: true}}}
	if err := store.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	before := open()
	if !before.AccessEnabled() {
		t.Fatal("old profiles should remain available")
	}
	if err := before.SetAccessEnabled(false); err != nil {
		t.Fatal(err)
	}
	appearance := store.Appearance{Theme: "dark", Sidebar: 256, Collapsed: true}
	if err := before.SetAppearance(appearance); err != nil {
		t.Fatal(err)
	}
	if err := before.SetCorePaused(true); err != nil {
		t.Fatal(err)
	}
	before.Close()
	after := open()
	defer after.Close()
	if after.AccessEnabled() || after.Appearance() != appearance || !after.CorePaused() {
		t.Fatal("preferences were not persisted")
	}
	after.StartAutoLogin()
	if after.ConnectAll() != 0 || after.Connect("a", "") == nil || vault.passwordReads.Load() != 0 {
		t.Fatal("disabled access entered login")
	}
	if err := after.SetAccessEnabled(true); err != nil {
		t.Fatal(err)
	}
	if !after.AccessEnabled() || len(after.State().Profiles) != 1 || after.Appearance() != appearance {
		t.Fatal("lost old profiles or preferences")
	}
	if after.SetAppearance(store.Appearance{Theme: "http"}) == nil || after.SetAppearance(store.Appearance{Sidebar: 999}) == nil || after.Appearance() != appearance {
		t.Fatal("preference validation")
	}
}
