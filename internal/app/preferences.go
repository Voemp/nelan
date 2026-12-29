package app

import (
	"errors"
	"net"

	"nelan/internal/store"
)

// These preferences belong to this installation only. Serializing changes
// under the service lock also preserves simultaneous profile and tray edits.
func (s *Service) Appearance() store.Appearance {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.config.Appearance
}
func (s *Service) SetAppearance(a store.Appearance) error {
	if a.Theme != "" && a.Theme != "light" && a.Theme != "dark" {
		return errors.New("主题无效")
	}
	if a.Sidebar != 0 && (a.Sidebar < 180 || a.Sidebar > 480) {
		return errors.New("侧栏宽度超出范围")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if a == s.config.Appearance {
		return nil
	}
	next := s.config
	next.Appearance = a
	return s.savePreferences(next)
}
func (s *Service) CorePaused() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.config.CorePaused
}
func (s *Service) SetCorePaused(paused bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if paused == s.config.CorePaused {
		return nil
	}
	next := s.config
	next.CorePaused = paused
	return s.savePreferences(next)
}
func (s *Service) AccessEnabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.config.AccessEnabled()
}

// SetAccessEnabled persists the gate before canceling connections. A delayed
// auto-login that already copied its targets must still pass connectWithStatus.
func (s *Service) SetAccessEnabled(enabled bool) error {
	s.mu.Lock()
	next := s.config
	next.SecurityAccess = store.BoolPtr(enabled)
	err := s.savePreferences(next)
	s.mu.Unlock()
	if err == nil && !enabled {
		return s.DisconnectAll(false)
	}
	return err
}

func (s *Service) savePreferences(next store.Config) error {
	if s.closed {
		return net.ErrClosed
	}
	if err := store.Save(s.path, next); err != nil {
		return err
	}
	s.config = next
	s.signalLocked()
	return nil
}
