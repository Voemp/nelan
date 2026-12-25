package store_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nelan/internal/store"
)

func TestProfileIDsCannotAliasOrLoseStoredCredentials(t *testing.T) {
	for name, id := range map[string]string{
		"missing": "", "blank": "  \t", "duplicate": "office",
		"nul": "a\x00b", "oversized": strings.Repeat("x", 256-len(".password")+1),
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			cfg := store.Config{Version: 1, Profiles: []store.Profile{
				{ID: "office", Name: "Campus", Gateway: "https://a.example.test"},
				{ID: id, Name: "Campus", Gateway: "https://b.example.test"},
			}}
			data, err := json.Marshal(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := store.Load(path); err == nil {
				t.Error("Load accepted an invalid profile ID")
			}
			if err := store.Save(path, cfg); err == nil {
				t.Error("Save accepted an invalid profile ID")
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != string(data) {
				t.Fatal("invalid profile IDs must not cause the original file to be rewritten")
			}
		})
	}
}

func TestLoadMissingConfigReturnsDefaults(t *testing.T) {
	cfg, err := store.Load(filepath.Join(t.TempDir(), "missing.json"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Version != 1 {
		t.Fatalf("version = %d, want 1", cfg.Version)
	}
	s := cfg.Settings
	if s.ListenAddress != "127.0.0.1" || s.SOCKSPort != 1080 || !s.IsSOCKSEnabled() ||
		s.HealthCheckIntervalSeconds != 60 || !s.IsAutoReconnect() || !s.IsNotifyOnDisconnect() ||
		s.UpdateCheckIntervalSeconds != store.DefaultUpdateCheckIntervalSeconds ||
		s.IsNotifyOnUpdate() || !s.IsTrayUpdateBadge() || s.IsAutoDownloadUpdates() {
		t.Fatalf("unexpected default settings: %+v", s)
	}
}

func TestLoadLegacyV1ConfigPopulatesSettingsDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	legacy := `{
  "version": 1,
  "profiles": [
    {"id": "p1", "name": "Campus", "gateway": "https://vpn.example.edu", "method": "auth/psw", "remember": true}
  ]
}`
	if err := os.WriteFile(path, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := store.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Profiles) != 1 || cfg.Profiles[0].AutoLogin {
		t.Fatalf("unexpected profiles: %+v", cfg.Profiles)
	}
	s := cfg.Settings
	if s.ListenAddress != "127.0.0.1" || s.SOCKSPort != 1080 || !s.IsSOCKSEnabled() ||
		s.HealthCheckIntervalSeconds != 60 || !s.IsAutoReconnect() ||
		s.UpdateCheckIntervalSeconds != store.DefaultUpdateCheckIntervalSeconds ||
		s.IsNotifyOnUpdate() || !s.IsTrayUpdateBadge() || s.IsAutoDownloadUpdates() {
		t.Fatalf("legacy config settings not defaulted: %+v", s)
	}
}

func TestLoadLegacyConfigIgnoresRoutingMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	legacy := `{
  "version": 1,
  "profiles": [],
  "settings": {
    "listen_address": "::1",
    "socks_port": 2080,
    "socks_enabled": false,
    "health_check_interval_seconds": 90,
    "routing_mode": "bypass_direct",
    "auto_reconnect": false
  }
}`
	if err := os.WriteFile(path, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := store.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s := cfg.Settings
	if s.ListenAddress != "::1" || s.SOCKSPort != 2080 || s.IsSOCKSEnabled() ||
		s.HealthCheckIntervalSeconds != 90 || s.IsAutoReconnect() {
		t.Fatalf("unexpected settings loaded from legacy config with routing_mode: %+v", s)
	}
}

func TestSaveAndLoadPreservesSettingsAndAutoLogin(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	want := store.Config{
		Version: 1,
		Profiles: []store.Profile{{
			ID:        "p1",
			Name:      "Work",
			Gateway:   "https://vpn.work.test",
			Method:    "auth/psw",
			Remember:  true,
			AutoLogin: true,
		}},
		Settings: store.Settings{
			ListenAddress:              "::1",
			SOCKSPort:                  2080,
			SOCKSEnabled:               store.BoolPtr(false),
			HealthCheckIntervalSeconds: 120,
			AutoReconnect:              store.BoolPtr(false),
			NotifyOnDisconnect:         store.BoolPtr(false),
			UpdateCheckIntervalSeconds: 6 * 60 * 60,
			NotifyOnUpdate:             store.BoolPtr(true),
			TrayUpdateBadge:            store.BoolPtr(false),
			AutoDownloadUpdates:        store.BoolPtr(true),
		},
	}
	if err := store.Save(path, want); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Profiles[0].AutoLogin {
		t.Fatal("AutoLogin not persisted")
	}
	if got.Settings.ListenAddress != "::1" || got.Settings.SOCKSPort != 2080 ||
		got.Settings.IsSOCKSEnabled() || got.Settings.HealthCheckIntervalSeconds != 120 ||
		got.Settings.IsAutoReconnect() || got.Settings.IsNotifyOnDisconnect() ||
		got.Settings.UpdateCheckIntervalSeconds != 6*60*60 || !got.Settings.IsNotifyOnUpdate() ||
		got.Settings.IsTrayUpdateBadge() || !got.Settings.IsAutoDownloadUpdates() {
		t.Fatalf("settings mismatch: %+v", got.Settings)
	}
}

func TestNormalizeSettingsHandlesInvalidValues(t *testing.T) {
	got := store.NormalizeSettings(store.Settings{
		ListenAddress:              "   ",
		SOCKSPort:                  70000,
		HealthCheckIntervalSeconds: 5,
		UpdateCheckIntervalSeconds: 12,
	})
	if got.ListenAddress != "127.0.0.1" || got.SOCKSPort != 1080 || !got.IsSOCKSEnabled() ||
		got.HealthCheckIntervalSeconds != 60 || !got.IsAutoReconnect() ||
		got.UpdateCheckIntervalSeconds != store.DefaultUpdateCheckIntervalSeconds ||
		got.IsNotifyOnUpdate() || !got.IsTrayUpdateBadge() || got.IsAutoDownloadUpdates() {
		t.Fatalf("normalized unexpected: %+v", got)
	}
}

func TestProfileProtocolDefaultsAndPersistence(t *testing.T) {
	if (store.Profile{}).NormalizedProtocol() != store.ProtocolATrust {
		t.Fatal("empty protocol should normalize to atrust")
	}
	if (store.Profile{Protocol: "EasyConnect"}).NormalizedProtocol() != store.ProtocolEasyConnect {
		t.Fatal("EasyConnect should normalize to easyconnect")
	}
	path := filepath.Join(t.TempDir(), "config.json")
	cfg := store.Config{
		Version: 1,
		Profiles: []store.Profile{
			{
				ID: "ec1", Name: "EC", Protocol: store.ProtocolEasyConnect,
				Gateway: "https://ec.example.edu", Method: "auth/psw", Username: "alice",
				HIDMAC: "02-ab-00-00-00-01", HIDHostname: "DEV-PC", HIDRegister: true,
				Remember: true,
			},
		},
		Settings: store.DefaultSettings(),
	}
	if err := store.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Profiles) != 1 || loaded.Profiles[0].NormalizedProtocol() != store.ProtocolEasyConnect {
		t.Fatalf("loaded profiles unexpected: %+v", loaded.Profiles)
	}
	got := loaded.Profiles[0]
	if got.HIDMAC != "02-ab-00-00-00-01" || got.HIDHostname != "DEV-PC" || !got.HIDRegister {
		t.Fatalf("loaded EasyConnect HID fields unexpected: %+v", got)
	}
}
