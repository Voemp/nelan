package client

import (
	"context"
	"errors"
	"net"
	"sync/atomic"

	"nelan/internal/access"
	"nelan/internal/network"
)

var (
	errTerminalRecovery = errors.New("设备出口未启用，系统代理未能恢复。请在设备页重试解除接管。")
	errTerminalChanged  = errors.New("系统代理入口已变化，请重新检查设备状态")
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
		return m.releaseTerminal(ctx)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := m.recoveryProblem(); err != nil {
		return err
	}
	if m.terminalRecovery != 0 {
		return errTerminalRecovery
	}
	if m.entry != nil {
		if m.proxy.Target() != m.entry.Address() {
			return errTerminalChanged
		}
		return nil
	}
	if m.journal || m.live != nil && m.live.Tun || m.legacy != nil && m.legacy.Active() {
		return errors.New("请先关闭 TUN 并确认路由恢复，再使用设备出口")
	}
	if err := m.checkProxyOwner(); err != nil {
		return err
	}
	if dial == nil {
		return errors.New("设备出口不可用")
	}
	// The OS can start sending requests during Enable, even if it later
	// fails. Only a successful PointAt can open this particular listener.
	var installed atomic.Bool
	entry, err := network.ListenHTTPProxy(func(ctx context.Context, network, address string) (net.Conn, error) {
		if !installed.Load() {
			return nil, errTerminalRecovery
		}
		return dial(ctx, network, address)
	})
	if err != nil {
		return err
	}
	var old string
	if m.proxy.Active() {
		old = m.ownedTarget()
		if err := m.trackProxy(old, m.proxy.ReleaseTarget(ctx, old)); err != nil {
			_ = entry.Close()
			return err
		}
	}
	if err := m.proxy.PointAt(ctx, entry.Address()); err != nil {
		if m.proxy.Target() == entry.Address() {
			// The backend could not compensate. Keep a deny-only endpoint
			// so the OS can never end up pointing at a reused local port.
			m.terminal, m.entry = entry.Address(), entry
			m.revision++
			m.terminalRecovery = m.revision
			m.undo = nil
			return errors.Join(err, errTerminalRecovery)
		}
		_ = entry.Close()
		if old != "" && !m.proxy.Active() {
			recoverCtx, cancel := recoveryContext(ctx)
			defer cancel()
			err = errors.Join(err, m.trackProxy(old, m.proxy.PointAt(recoverCtx, old)))
		}
		return err
	}
	m.entry, m.terminal = entry, entry.Address()
	m.undo = nil
	installed.Store(true)
	return nil
}

// RetryTerminalRelease handles an explicitly confirmed failed installation.
// A stale dialog must never release a later entry or an active remote exit.
func (m *Manager) RetryTerminalRelease(ctx context.Context, recovery uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return net.ErrClosed
	}
	if recovery == 0 || recovery != m.terminalRecovery {
		return errTerminalChanged
	}
	defer m.publish()
	return m.releaseTerminal(ctx)
}

func (m *Manager) releaseTerminal(ctx context.Context) error {
	if m.entry == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.proxy.Target() != m.entry.Address() {
		return errTerminalChanged
	}
	if err := m.proxy.ReleaseTarget(ctx, m.entry.Address()); err != nil {
		return err
	}
	_ = m.entry.Close()
	m.entry, m.terminal, m.terminalRecovery = nil, "", 0
	m.remember()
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
		wasEnabled := m.access.Status().Enabled
		if err := m.access.SetEnabled(true); err != nil {
			return err
		}
		if err := m.service.SetAccessEnabled(true); err != nil {
			if wasEnabled {
				return err
			}
			return errors.Join(err, m.access.SetEnabled(false))
		}
		return nil
	}
	// The service persists the gate before disconnecting sessions. A late
	// disconnect error must not leave the bridge enabled behind a closed gate.
	err := m.service.SetAccessEnabled(false)
	if err != nil && m.service.AccessEnabled() {
		return err
	}
	return errors.Join(err, m.access.SetEnabled(false))
}
