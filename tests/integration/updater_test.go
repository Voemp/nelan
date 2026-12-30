package integration_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"nelan/internal/app"
	"nelan/internal/desktop/updater"
	"nelan/internal/network"
	"nelan/internal/store"
	"nelan/internal/ui"
)

func scrollSettingsToBottom(tt *ui.Tester) {
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, 2000)
	tt.Frame()
	tt.Frame()
}

func TestControllerShowSettingsOpensSettingsPage(t *testing.T) {
	service, err := app.Open(filepath.Join(t.TempDir(), "config.json"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	ctrl := &workspace.Controller{}
	tt := ui.NewTester(workspace.View(service, network.DefaultSOCKSAddress, workspace.NetworkOptions{
		Controller: ctrl,
	}), 1080, 700)
	defer tt.Close()

	ctrl.ShowSettings()
	waitUntil(t, tt, "settings page opened by controller", func() bool {
		return tt.HasText("应用更新") && tt.HasText("检查更新间隔")
	})
	assertCleanUI(t, tt)
}

func TestSettingsPageUpdatePreferencesDefaultsAndToggles(t *testing.T) {
	service, err := app.Open(filepath.Join(t.TempDir(), "config.json"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	tt := ui.NewTester(workspace.View(service, network.DefaultSOCKSAddress, workspace.NetworkOptions{
		SetTrayIcon: func(bool) error { return nil },
	}), 1080, 700)
	defer tt.Close()

	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	scrollSettingsToBottom(tt)

	for _, want := range []string{
		"应用更新",
		"检查更新间隔",
		"有新版本时发送系统通知",
		"托盘图标显示新版角标",
		"自动下载更新",
		"24 小时",
	} {
		if !tt.HasText(want) {
			t.Fatalf("设置页缺少 %q，当前文本：%v", want, tt.Texts())
		}
	}
	if switchChecked(tt, "有新版本时发送系统通知") {
		t.Fatal("系统通知默认应为关闭")
	}
	if !switchChecked(tt, "托盘图标显示新版角标") {
		t.Fatal("托盘新版角标默认应为开启")
	}
	if switchChecked(tt, "自动下载更新") {
		t.Fatal("自动下载更新默认应为关闭")
	}
	saved := service.Settings()
	if saved.UpdateCheckIntervalSeconds != store.DefaultUpdateCheckIntervalSeconds || saved.IsNotifyOnUpdate() || !saved.IsTrayUpdateBadge() || saved.IsAutoDownloadUpdates() {
		t.Fatalf("unexpected default update settings: %+v", saved)
	}

	if err := tt.Click("有新版本时发送系统通知"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if saved := service.Settings(); !saved.IsNotifyOnUpdate() {
		t.Fatalf("开启更新系统通知后未持久化：%+v", saved)
	}
	if err := tt.Click("托盘图标显示新版角标"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if saved := service.Settings(); saved.IsTrayUpdateBadge() {
		t.Fatalf("关闭托盘角标后未持久化：%+v", saved)
	}
	if err := tt.Click("自动下载更新"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if saved := service.Settings(); !saved.IsAutoDownloadUpdates() {
		t.Fatalf("开启自动下载更新后未持久化：%+v", saved)
	}

	if err := tt.Click("24 小时"); err != nil {
		t.Fatalf("open update interval select: %v", err)
	}
	tt.Frame()
	if err := tt.Click("6 小时"); err != nil {
		t.Fatalf("choose update interval option: %v", err)
	}
	tt.Frame()
	if saved := service.Settings(); saved.UpdateCheckIntervalSeconds != 6*60*60 {
		t.Fatalf("选择 6 小时后未持久化：got=%d", saved.UpdateCheckIntervalSeconds)
	}
	if !tt.HasText("6 小时") {
		t.Fatalf("检查更新间隔选择器未显示新值：%v", tt.Texts())
	}

	assertCleanUI(t, tt)
}

func TestSettingsUpdateSnoozeAndSkipButtons(t *testing.T) {
	service, err := app.Open(filepath.Join(t.TempDir(), "config.json"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	mgr := updater.NewManager(updater.Options{
		CurrentVersion: "0.1.0",
		StatePath:      filepath.Join(t.TempDir(), "update-state.json"),
		Backend: &fakeUpdaterBackend{
			enabled: true,
			checkFn: func(context.Context) (*updater.Release, error) {
				return &updater.Release{
					Version: "v9.9.0",
					Notes:   "Mock release v9.9.0",
					Date:    time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC),
					Install: func(context.Context, func(int64, int64)) error { return nil },
				}, nil
			},
		},
	})
	tt := ui.NewTester(workspace.View(service, network.DefaultSOCKSAddress, workspace.NetworkOptions{
		Updater:     mgr,
		SetTrayIcon: func(bool) error { return nil },
	}), 1080, 700)
	defer tt.Close()

	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	scrollSettingsToBottom(tt)

	if err := tt.Click("检查更新"); err != nil {
		t.Fatalf("click check update: %v", err)
	}
	waitUntil(t, tt, "update available with snooze/skip buttons", func() bool {
		return tt.HasText("发现新版本 v9.9.0 · 点击下载") &&
			tt.HasText("稍后提醒") && tt.HasText("跳过此版本")
	})

	scrollSettingsToBottom(tt)
	if err := tt.Click("稍后提醒"); err != nil {
		t.Fatalf("click snooze: %v", err)
	}
	waitUntil(t, tt, "snooze hides update badge", func() bool {
		st := mgr.State()
		return st.Status == updater.StatusUpToDate && !tt.HasText("发现新版本 v9.9.0") && tt.HasText("已设置稍后提醒")
	})

	if err := tt.Click("检查更新"); err != nil {
		t.Fatalf("click check update after snooze: %v", err)
	}
	waitUntil(t, tt, "manual check reveals snoozed update", func() bool {
		return tt.HasText("发现新版本 v9.9.0 · 点击下载") && !tt.HasText("已设置稍后提醒")
	})

	// Do not wait for notifications to time out. The newly displayed
	// action should be clickable, even if the pointer is still over it.
	scrollSettingsToBottom(tt)
	if err := tt.Click("跳过此版本"); err != nil {
		t.Fatalf("click skip: %v", err)
	}
	waitUntil(t, tt, "skip hides update badge", func() bool {
		st := mgr.State()
		return st.Status == updater.StatusUpToDate && !tt.HasText("发现新版本 v9.9.0") && tt.HasText("已跳过此版本")
	})

	// Silent auto check keeps skipping, while manual check surfaces it again.
	if err := mgr.CheckSilent(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st := mgr.State(); st.Status != updater.StatusUpToDate {
		t.Fatalf("silent check should respect skipped version: %+v", st)
	}
	if err := tt.Click("检查更新"); err != nil {
		t.Fatalf("click check update after skip: %v", err)
	}
	waitUntil(t, tt, "manual check reveals skipped update", func() bool {
		return tt.HasText("发现新版本 v9.9.0 · 点击下载") && !tt.HasText("已跳过此版本")
	})

	assertCleanUI(t, tt)
}
