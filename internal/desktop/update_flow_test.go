//go:build !android && !ios

package desktop

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nelan/internal/app"
	"nelan/internal/desktop/updater"
	"nelan/internal/store"
)

func waitForTest(t *testing.T, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("等待超时（%s）", desc)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type flowFakeBackend struct {
	enabled  bool
	checkFn  func(context.Context) (*updater.Release, error)
	relaunch func()
}

func (f *flowFakeBackend) Enabled() bool { return f.enabled }
func (f *flowFakeBackend) Check(ctx context.Context) (*updater.Release, error) {
	return f.checkFn(ctx)
}
func (f *flowFakeBackend) Relaunch() {
	if f.relaunch != nil {
		f.relaunch()
	}
}

func TestRunUpdateFlowNotificationsAutoDownloadAndTrayBadge(t *testing.T) {
	service, err := app.Open(filepath.Join(t.TempDir(), "config.json"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	var installCalls atomic.Int32
	mgr := updater.NewManager(updater.Options{
		CurrentVersion: "0.1.0",
		StatePath:      filepath.Join(t.TempDir(), "update-state.json"),
		Backend: &flowFakeBackend{
			enabled: true,
			checkFn: func(context.Context) (*updater.Release, error) {
				return &updater.Release{
					Version: "v0.2.0",
					Notes:   "Test release",
					Install: func(context.Context, func(int64, int64)) error {
						installCalls.Add(1)
						return nil
					},
				}, nil
			},
		},
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	notifications := make(chan string, 16)
	trayChanges := make(chan bool, 16)
	serviceCh, unsubSvc := service.Subscribe()
	mgrCh, unsubMgr := mgr.Subscribe()
	defer unsubSvc()
	defer unsubMgr()
	ready := make(chan struct{})
	go runUpdateFlow(ctx, updateFlowOptions{
		Manager:        mgr,
		Settings:       service.Settings,
		ManagerChanges: mgrCh,
		ServiceChanges: serviceCh,
		ShowWindow:     func() {},
		Notify: func(id, title, body string, _ func()) {
			notifications <- id + "|" + title + "|" + body
		},
		SetTrayBadge: func(show bool) {
			trayChanges <- show
		},
		Ready: ready,
	})
	<-ready

	// Defaults: tray badge on, system notifications off, auto download off.
	if err := mgr.Check(ctx); err != nil {
		t.Fatalf("manual Check failed: %v", err)
	}
	select {
	case show := <-trayChanges:
		if !show {
			t.Fatal("new version should turn on tray badge by default")
		}
	case <-time.After(time.Second):
		t.Fatal("tray badge was not updated for available update")
	}
	time.Sleep(40 * time.Millisecond)
	if len(notifications) != 0 {
		t.Fatalf("system notifications should be off by default, got %v", notifications)
	}
	if installCalls.Load() != 0 {
		t.Fatalf("auto download should be off by default, installCalls=%d", installCalls.Load())
	}

	// Snoozing hides the prompt and clears the tray badge.
	if err := mgr.Snooze(time.Hour); err != nil {
		t.Fatalf("Snooze failed: %v", err)
	}
	select {
	case show := <-trayChanges:
		if show {
			t.Fatal("snooze should hide tray badge")
		}
	case <-time.After(time.Second):
		t.Fatal("tray badge was not cleared after snooze")
	}

	// Enabling notifications and auto download while snoozed takes effect on
	// the next surfaced update.
	settings := service.Settings()
	settings.NotifyOnUpdate = store.BoolPtr(true)
	settings.AutoDownloadUpdates = store.BoolPtr(true)
	if err := service.UpdateSettings(settings); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)

	if err := mgr.Check(ctx); err != nil {
		t.Fatalf("manual Check after snooze failed: %v", err)
	}
	waitForTest(t, "auto download install call", func() bool { return installCalls.Load() == 1 })

	var gotNotifications []string
	deadline := time.After(2 * time.Second)
	for len(gotNotifications) < 2 {
		select {
		case n := <-notifications:
			gotNotifications = append(gotNotifications, n)
		case <-deadline:
			t.Fatalf("expected available and ready notifications, got %v", gotNotifications)
		}
	}
	joined := strings.Join(gotNotifications, "\n")
	if !strings.Contains(joined, "nelan-update-available") || !strings.Contains(joined, "nelan 有新版本 v0.2.0 可用") {
		t.Fatalf("missing available notification: %s", joined)
	}
	if !strings.Contains(joined, "nelan-update-ready") || !strings.Contains(joined, "新版本 v0.2.0 已下载完成") {
		t.Fatalf("missing ready notification: %s", joined)
	}
	select {
	case show := <-trayChanges:
		if !show {
			t.Fatal("ready update should keep tray badge visible")
		}
	case <-time.After(time.Second):
		t.Fatal("tray badge was not kept for ready update")
	}

	// Toggling the tray badge setting off/on immediately updates the icon.
	settings = service.Settings()
	settings.TrayUpdateBadge = store.BoolPtr(false)
	if err := service.UpdateSettings(settings); err != nil {
		t.Fatal(err)
	}
	select {
	case show := <-trayChanges:
		if show {
			t.Fatal("disabling tray badge setting should remove badge")
		}
	case <-time.After(time.Second):
		t.Fatal("tray badge setting off did not apply")
	}
	settings.TrayUpdateBadge = store.BoolPtr(true)
	if err := service.UpdateSettings(settings); err != nil {
		t.Fatal(err)
	}
	select {
	case show := <-trayChanges:
		if !show {
			t.Fatal("enabling tray badge setting should show badge for ready update")
		}
	case <-time.After(time.Second):
		t.Fatal("tray badge setting on did not apply")
	}
}
