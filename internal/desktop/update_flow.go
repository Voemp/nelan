//go:build !android && !ios

package desktop

import (
	"context"
	"fmt"

	"nelan/internal/desktop/updater"
	"nelan/internal/store"
)

type updateFlowOptions struct {
	Manager        *updater.Manager
	Settings       func() store.Settings
	ManagerChanges <-chan struct{}
	ServiceChanges <-chan struct{}
	ShowWindow     func()
	Notify         func(id, title, body string, onClick func())
	SetTrayBadge   func(show bool)
	WakeScheduler  func()
	Logger         func(level, msg string)
	// Ready, when non-nil, is closed once the initial snapshot is captured.
	Ready chan<- struct{}
}

// runUpdateFlow reacts to updater state and settings changes: it updates the
// tray badge, sends optional system notifications, and starts auto-downloads.
func runUpdateFlow(ctx context.Context, opts updateFlowOptions) {
	if opts.Manager == nil || opts.Settings == nil {
		if opts.Ready != nil {
			close(opts.Ready)
		}
		return
	}
	mgr := opts.Manager
	logf := func(level, format string, args ...any) {
		if opts.Logger != nil {
			opts.Logger(level, fmt.Sprintf(format, args...))
		}
	}

	prev := mgr.State()
	settings := opts.Settings()
	if opts.Ready != nil {
		close(opts.Ready)
	}
	autoAttempted := false
	lastBadge := false
	badgeKnown := true // the tray is created with the plain icon

	applyTrayBadge := func(st updater.State, s store.Settings) {
		show := s.IsTrayUpdateBadge() && updater.ShouldShowUpdateBadge(st)
		if badgeKnown && show == lastBadge {
			return
		}
		badgeKnown = true
		lastBadge = show
		if opts.SetTrayBadge != nil {
			opts.SetTrayBadge(show)
		}
	}

	triggerAutoDownload := func(st updater.State, s store.Settings) {
		if !s.IsAutoDownloadUpdates() || autoAttempted {
			return
		}
		if st.Status != updater.StatusAvailable || st.LatestVersion == "" {
			return
		}
		autoAttempted = true
		ver := st.LatestVersion
		logf("INFO", "已开启自动下载更新，开始下载 v%s", ver)
		go func() {
			if err := mgr.Download(ctx); err != nil {
				logf("WARN", "自动下载更新 v%s 失败：%v", ver, err)
			}
		}()
	}

	applyTrayBadge(prev, settings)
	triggerAutoDownload(prev, settings)

	for {
		select {
		case <-ctx.Done():
			return
		case <-opts.ManagerChanges:
			settings = opts.Settings()
			next := mgr.State()
			newAvailable := next.Status == updater.StatusAvailable && next.LatestVersion != "" &&
				(prev.Status != updater.StatusAvailable || prev.LatestVersion != next.LatestVersion)
			if newAvailable {
				autoAttempted = false
				if settings.IsNotifyOnUpdate() && opts.Notify != nil {
					ver := next.LatestVersion
					opts.Notify(
						"nelan-update-available",
						"nelan 有新版本 v"+ver+" 可用",
						"点击查看更新并选择下载、稍后提醒或跳过此版本",
						opts.ShowWindow,
					)
				}
				triggerAutoDownload(next, settings)
			}
			if next.Status == updater.StatusReady && prev.Status != updater.StatusReady && next.LatestVersion != "" {
				if settings.IsNotifyOnUpdate() && opts.Notify != nil {
					ver := next.LatestVersion
					opts.Notify(
						"nelan-update-ready",
						"nelan 更新已就绪",
						"新版本 v"+ver+" 已下载完成，重启应用即可生效",
						opts.ShowWindow,
					)
				}
			}
			prev = next
			applyTrayBadge(next, settings)
		case <-opts.ServiceChanges:
			settings = opts.Settings()
			if opts.WakeScheduler != nil {
				opts.WakeScheduler()
			}
			st := mgr.State()
			triggerAutoDownload(st, settings)
			applyTrayBadge(st, settings)
		}
	}
}
