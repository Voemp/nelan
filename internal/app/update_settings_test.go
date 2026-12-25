package app_test

import (
	"path/filepath"
	"testing"

	"nelan/internal/app"
	"nelan/internal/store"
)

func TestUpdateSettingsPersistsUpdatePreferences(t *testing.T) {
	service, err := app.Open(filepath.Join(t.TempDir(), "config.json"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	next := store.DefaultSettings()
	next.UpdateCheckIntervalSeconds = 6 * 60 * 60
	next.NotifyOnUpdate = store.BoolPtr(true)
	next.TrayUpdateBadge = store.BoolPtr(false)
	next.AutoDownloadUpdates = store.BoolPtr(true)
	if err := service.UpdateSettings(next); err != nil {
		t.Fatalf("UpdateSettings failed: %v", err)
	}
	got := service.Settings()
	if got.UpdateCheckIntervalSeconds != 6*60*60 || !got.IsNotifyOnUpdate() ||
		got.IsTrayUpdateBadge() || !got.IsAutoDownloadUpdates() {
		t.Fatalf("update preferences not persisted: %+v", got)
	}

	// Zero interval falls back to the default for legacy callers, while
	// out-of-range values are rejected.
	legacy := store.Settings{
		ListenAddress:              "127.0.0.1",
		SOCKSPort:                  1080,
		HealthCheckIntervalSeconds: 60,
	}
	if err := service.UpdateSettings(legacy); err != nil {
		t.Fatalf("legacy settings without update fields should be accepted: %v", err)
	}
	got = service.Settings()
	if got.UpdateCheckIntervalSeconds != store.DefaultUpdateCheckIntervalSeconds ||
		got.IsNotifyOnUpdate() || !got.IsTrayUpdateBadge() || got.IsAutoDownloadUpdates() {
		t.Fatalf("unexpected normalized update defaults: %+v", got)
	}
	got.UpdateCheckIntervalSeconds = 12
	if err := service.UpdateSettings(got); err == nil {
		t.Fatal("expected invalid update interval to be rejected")
	}
}
