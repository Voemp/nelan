package app

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"time"

	"nelan/internal/network"
)

type SystemProxy interface {
	Enable(context.Context, string) error
	Disable(context.Context) error
}

var ErrProxyTargetChanged = errors.New("系统代理入口已变化，请重新检查网络设置")

// ProxyMode owns the local HTTP listener and the system settings pointing to it.
type ProxyMode struct {
	mu       sync.Mutex
	enableMu *sync.Mutex
	settings SystemProxy
	dial     network.Dial
	peer     Mode
	listener *network.HTTPProxy
	address  string
	logs     *LogStore
	closed   bool
}

func NewProxyMode(settings SystemProxy, dial network.Dial) *ProxyMode {
	return &ProxyMode{settings: settings, dial: dial}
}

// WithLogger attaches an optional LogStore to record proxy mode lifecycle events.
func (m *ProxyMode) WithLogger(logs *LogStore) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.logs = logs
}

func (m *ProxyMode) Set(ctx context.Context, enabled bool) error {
	return m.set(ctx, enabled, "")
}

// PointAt uses a loopback HTTP or mixed listener owned by another part of
// nelan. Going directly to the core preserves the requesting process identity.
// The caller keeps that listener alive until Disable has restored the journal.
func (m *ProxyMode) PointAt(ctx context.Context, address string) error {
	endpoint, err := netip.ParseAddrPort(address)
	if err != nil || !endpoint.Addr().IsLoopback() || endpoint.Port() == 0 || endpoint.Addr().Zone() != "" {
		return errors.New("系统代理只能使用本机回环地址和有效端口")
	}
	return m.set(ctx, true, endpoint.String())
}

// Target returns the external loopback endpoint in use, or the empty string
// for the built-in security access proxy and for the disabled state.
func (m *ProxyMode) Target() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.listener != nil {
		return ""
	}
	return m.address
}

// ReleaseTarget restores only a PointAt endpoint. Keep the ownership check
// and the restore under one lock so a stale action cannot disable a newer
// endpoint or the built-in security access listener.
func (m *ProxyMode) ReleaseTarget(ctx context.Context, address string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if address == "" || m.listener != nil || m.address != "" && m.address != address {
		return ErrProxyTargetChanged
	}
	return m.disable(ctx)
}

func (m *ProxyMode) set(ctx context.Context, enabled bool, address string) error {
	if enabled && m.enableMu != nil {
		m.enableMu.Lock()
		defer m.enableMu.Unlock()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("客户端正在退出")
	}
	if !enabled {
		return m.disable(ctx)
	}
	if m.address != "" {
		if address != m.address && (address != "" || m.listener == nil) {
			return errors.New("请先还原当前系统代理，再更换代理入口")
		}
		return nil
	}
	if m.peer != nil && m.peer.Active() {
		return errors.New("TUN 正在使用，请先关闭 TUN 再启用系统代理")
	}
	if address == "" {
		listener, err := network.ListenHTTPProxy(m.dial)
		if err != nil {
			m.logs.Addf(LogError, "启用系统代理失败：%v", err)
			return err
		}
		m.listener = listener
		address = listener.Address()
	}
	m.address = address
	if err := m.settings.Enable(ctx, address); err != nil {
		// Keep the listener available if rollback cannot yet restore the setting.
		rollback, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		m.logs.Addf(LogError, "写入系统代理设置失败：%v", err)
		return errors.Join(err, m.disable(rollback))
	}
	m.logs.Addf(LogInfo, "系统代理已启用：%s", address)
	return nil
}

func (m *ProxyMode) Active() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.address != ""
}

func (m *ProxyMode) Close(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	return m.disable(ctx)
}

func (m *ProxyMode) disable(ctx context.Context) error {
	if m.address == "" {
		return nil
	}
	if err := m.settings.Disable(ctx); err != nil {
		m.logs.Addf(LogError, "还原系统代理失败：%v", err)
		return err
	}
	m.address = ""
	var err error
	if m.listener != nil {
		err = m.listener.Close()
		m.listener = nil
	}
	if err != nil {
		m.logs.Addf(LogWarn, "关闭系统代理监听时出现错误：%v", err)
	} else {
		m.logs.Add(LogInfo, "系统代理已关闭")
	}
	return err
}
