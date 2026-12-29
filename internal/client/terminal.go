package client

import (
	"context"
	"errors"
	"net"

	"nelan/internal/access"
	"nelan/internal/network"
)

// Takeover is called after the remote host and its authorization have been
// checked. The system proxy speaks HTTP, including CONNECT, rather than SOCKS.
// The listener is kept alive through outages. Its only dialer is the terminal,
// which refuses requests while blocked. It never dials a local fallback.
func (m *Manager) Takeover(ctx context.Context, remote bool, dial network.Dial) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	defer m.publish()
	if m.closed {
		return net.ErrClosed
	}
	if m.proxy == nil {
		return errors.New("系统代理不可用，请先检查权限和恢复日志")
	}
	if !remote {
		if m.entry == nil {
			return nil
		}
		if m.proxy.Target() != m.entry.Address() {
			return errors.New("系统代理入口已变化，请检查恢复状态")
		}
		if err := m.proxy.Set(ctx, false); err != nil {
			return err
		}
		entry := m.entry
		m.entry, m.terminal = nil, ""
		_ = entry.Close()
		m.remember()
		return nil
	}
	if m.entry != nil && m.proxy.Target() == m.terminal {
		return nil
	}
	if m.journal || m.live != nil && m.live.Tun || m.legacy != nil && m.legacy.Active() {
		return errors.New("请先关闭 TUN 并确认路由恢复，再使用设备出口")
	}
	if m.proxy.Active() && m.proxy.Target() == "" {
		return ErrAccessProxy
	}
	entry, err := network.ListenHTTPProxy(dial)
	if err != nil {
		return err
	}
	old := m.proxy.Target()
	if old != "" {
		if err := m.proxy.Set(ctx, false); err != nil {
			_ = entry.Close()
			return err
		}
	}
	if err := m.proxy.PointAt(ctx, entry.Address()); err != nil {
		if m.proxy.Active() {
			// The backend could not compensate. Keep a deny-only endpoint
			// so the OS can never end up pointing at a reused local port.
			m.terminal, m.entry = entry.Address(), entry
			m.problem = "系统代理未能恢复。请在设备页重试解除接管。"
			return err
		}
		_ = entry.Close()
		if old != "" {
			recoverCtx, cancel := recoveryContext(ctx)
			defer cancel()
			err = errors.Join(err, m.proxy.PointAt(recoverCtx, old))
		}
		return err
	}
	m.entry, m.terminal = entry, entry.Address()
	m.undo = nil
	m.problem = ""
	return nil
}

// SetAccess enables the standalone plugin, or turns it off only after all
// live forwarding references were replaced with explicit deny rules.
func (m *Manager) SetAccess(enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	defer m.publish()
	if m.closed {
		return net.ErrClosed
	}
	if m.access == nil || m.service == nil {
		return access.ErrUnavailable
	}
	if !enabled {
		if m.proxyActive() && m.proxy.Target() == "" || m.legacy != nil && m.legacy.Active() {
			return errors.New("请先关闭安全接入的系统代理和专用 TUN")
		}
		if m.doc != nil && m.access.Status().Forwarded != 0 {
			return errors.New("请先审阅并应用停用安全接入的阻断规则")
		}
	}
	if enabled {
		if err := m.access.SetEnabled(true); err != nil {
			return err
		}
		if err := m.service.SetAccessEnabled(true); err != nil {
			return errors.Join(err, m.access.SetEnabled(false))
		}
		return nil
	}
	if err := m.service.SetAccessEnabled(false); err != nil {
		return err
	}
	return m.access.SetEnabled(false)
}
