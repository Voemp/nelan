//go:build !android && !ios

package desktop

import (
	"fmt"
	"sync"

	"github.com/egoist/mygo"

	"nelan/internal/app"
	"nelan/internal/assets"
)

func trayOptions(goos, tip string, monochrome bool) mygo.TrayOptions {
	return trayOptionsWithBadge(goos, tip, monochrome, false)
}

func trayOptionsWithBadge(goos, tip string, monochrome, badge bool) mygo.TrayOptions {
	opts := mygo.TrayOptions{ID: "nelan-tray", Icon: assets.TrayIconPNG, ToolTip: tip}
	if goos == "darwin" || (goos == "windows" && monochrome) {
		opts.Icon, opts.IconIsTemplate = assets.TrayTemplatePNG, true
		if badge {
			opts.Icon = assets.TrayTemplateBadgePNG()
		}
	} else if badge {
		opts.Icon = assets.TrayIconBadgePNG()
	}
	return opts
}

// trayIconState serializes tray icon updates from setting changes and update
// notifications without holding a lock across main-thread dispatch.
type trayIconState struct {
	mu         sync.Mutex
	tray       *mygo.Tray
	goos       string
	monochrome bool
	badge      bool
	version    uint64
}

func (s *trayIconState) attach(t *mygo.Tray, goos string, monochrome bool) {
	s.mu.Lock()
	s.tray = t
	s.goos = goos
	s.monochrome = monochrome
	s.badge = false
	s.version++
	s.mu.Unlock()
}

func (s *trayIconState) detach() {
	s.mu.Lock()
	s.tray = nil
	s.version++
	s.mu.Unlock()
}

func (s *trayIconState) setMonochrome(monochrome bool) error {
	s.mu.Lock()
	s.monochrome = monochrome
	s.version++
	s.mu.Unlock()
	return s.apply()
}

func (s *trayIconState) setBadge(badge bool) error {
	s.mu.Lock()
	if s.badge == badge {
		s.mu.Unlock()
		return nil
	}
	s.badge = badge
	s.version++
	s.mu.Unlock()
	return s.apply()
}

func (s *trayIconState) apply() error {
	for {
		s.mu.Lock()
		t := s.tray
		version := s.version
		opts := trayOptionsWithBadge(s.goos, "", s.monochrome, s.badge)
		s.mu.Unlock()
		if t == nil {
			return fmt.Errorf("系统托盘不可用")
		}
		if err := t.SetIcon(opts.Icon, opts.IconIsTemplate); err != nil {
			return err
		}
		s.mu.Lock()
		done := s.version == version
		s.mu.Unlock()
		if done {
			return nil
		}
	}
}

func countOnlineProfiles(st app.State) int {
	n := 0
	for _, p := range st.Profiles {
		if p.Status == app.Online {
			n++
		}
	}
	return n
}

func trayToolTipText(st app.State) string {
	online := countOnlineProfiles(st)
	if len(st.Profiles) == 0 || online == 0 {
		return "nelan · 待机"
	}
	return fmt.Sprintf("nelan · %d/%d 在线", online, len(st.Profiles))
}

const (
	trayMenuShowWindowLabel  = "显示窗口"
	trayMenuSystemProxyLabel = "系统代理"
	trayMenuQuitLabel        = "退出"
)

func trayMenuStatusText(st app.State) string {
	if len(st.Profiles) == 0 {
		return "nelan · 待机"
	}
	return fmt.Sprintf("%d/%d 在线", countOnlineProfiles(st), len(st.Profiles))
}

func trayMenuLabels(st app.State, hasProxy bool) []string {
	labels := []string{
		trayMenuStatusText(st),
		trayMenuShowWindowLabel,
	}
	if hasProxy {
		labels = append(labels, trayMenuSystemProxyLabel)
	}
	return append(labels, trayMenuQuitLabel)
}
