package client

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"nelan/internal/access"
	"nelan/internal/app"
	"nelan/internal/mihomo"
	"nelan/internal/network"
	"nelan/internal/profile"
	"nelan/internal/store"
	"nelan/internal/traffic"
)

var (
	ErrNoGuard     = errors.New("当前平台无法验证 TUN 路由，已保留原设置")
	ErrMixed       = errors.New("请先在 YAML 中设置可用的 mixed-port")
	ErrTerminal    = errors.New("正在使用设备出口。请先在设备页确认切回本机")
	ErrAccessTun   = errors.New("安全接入专用 TUN 正在运行，请先在安全接入中关闭")
	ErrAccessProxy = errors.New("安全接入正在使用系统代理，请先关闭该入口再切换分流方式")
	ErrNoConfig    = errors.New("请先导入配置或选择设备出口")
	ErrUndo        = errors.New("连接状态或配置已变化，无法撤销此操作")

	errProxyRecovery  = errors.New("系统代理未能完整恢复，请在首页重试恢复")
	errTunRecovery    = errors.New("TUN 路由仍待恢复，请在首页重试恢复")
	errStopRequired   = errors.New("本机内核未能完整还原，请在首页重试恢复")
	errNetworkChanged = errors.New("本机网络状态已变化，请重新检查首页")
)

type Engine interface {
	Status() mihomo.Status
	Snapshot(context.Context) (mihomo.Snapshot, error)
	Check(context.Context, []byte) error
	Apply(context.Context, []byte) error
	Reload(context.Context, []byte) error
	Stop(context.Context) error
	Select(context.Context, string, string) error
	Delay(context.Context, string, string, time.Duration) (time.Duration, error)
	GroupDelay(context.Context, string, string, time.Duration) (map[string]time.Duration, error)
	Disconnect(context.Context, string) error
}

type Guard interface {
	// Prepare journals a new plan or checks compatibility with an active plan.
	Prepare(context.Context, *profile.Document, *profile.Document) error
	Verify(context.Context) error
	Recover(context.Context) error
}

type Options struct {
	Dir     string
	Core    Engine
	Proxy   *app.ProxyMode
	Legacy  *app.TunMode
	Guard   Guard
	Service *app.Service
	Access  *access.Bridge
}

type Change struct {
	Title, Path, Before, After string
	Revision                   uint64
}

type Selection struct {
	Time                          time.Time
	Group, Previous, Next, Reason string
}

// State is an immutable snapshot. Polling and configuration changes are
// serialized off the UI thread. Readers never block on a core or OS call.
type State struct {
	Document                                   *profile.Document
	Index                                      *Index
	Running, Proxy, Tun, Terminal, DiskChanged bool
	ProxyTarget, Problem                       string
	Process                                    mihomo.Status
	Traffic                                    traffic.Snapshot
	Proxies                                    map[string]mihomo.Proxy
	Selections                                 []Selection
	Change                                     Change

	// Nonzero only when a failed takeover left a deny-only entry. A release
	// confirmation is valid for this particular attempt, even across polls.
	TerminalRecovery uint64
	// Identifies one outstanding local cleanup. A new incident needs a new
	// confirmation, even if its error and mixed port are the same.
	NetworkRecovery uint64
}

type Manager struct {
	mu               sync.Mutex
	published        atomic.Pointer[State]
	files            *profile.Workspace
	core             Engine
	proxy            *app.ProxyMode
	legacy           *app.TunMode
	guard            Guard
	access           *access.Bridge
	service          *app.Service
	doc, live        *profile.Document
	index            *Index
	journal          bool
	proxyRecovery    string
	haltPending      bool
	terminal         string
	entry            *network.HTTPProxy
	terminalRecovery uint64
	networkRecovery  uint64
	history          traffic.History
	proxies          map[string]mihomo.Proxy
	selections       []Selection
	undo             *undo
	revision         uint64
	problem          string
	external, closed bool
}

func Open(options Options) (*Manager, error) {
	if options.Dir == "" || options.Core == nil {
		return nil, errors.New("缺少配置目录或内核")
	}
	files, err := profile.Open(options.Dir)
	if err != nil {
		return nil, err
	}
	m := &Manager{core: options.Core, files: files, proxy: options.Proxy, legacy: options.Legacy, guard: options.Guard, access: options.Access, service: options.Service}
	// Never treat an externally replaced profile as approved on launch.
	good, err := files.LastGood()
	if err != nil {
		return nil, err
	}
	disk, readErr := files.Load()
	m.doc = good
	m.index = NewIndex(good)
	if readErr != nil || Version(good) != Version(disk) {
		m.external = true
		m.problem = "配置文件在应用外发生变化，请先审阅磁盘版本。"
	}
	if m.access != nil {
		if err := m.access.Restore(Raw(good)); err != nil {
			return nil, err
		}
		if m.service != nil {
			if err := m.access.SetEnabled(m.service.AccessEnabled()); err != nil {
				m.problem = err.Error()
			}
		}
	}
	m.publish()
	return m, nil
}

func (m *Manager) State() *State          { return m.published.Load() }
func (m *Manager) Dir() string            { return filepath.Dir(m.files.Path()) }
func (m *Manager) Access() *access.Bridge { return m.access }

func (m *Manager) recoveryProblem() error {
	switch {
	case m.haltPending || m.live != nil && m.live.Version != Version(m.doc):
		return errStopRequired
	case m.proxyRecovery != "":
		return errProxyRecovery
	case m.journal && (m.live == nil || !m.live.Tun):
		return errTunRecovery
	}
	return nil
}

func (m *Manager) publish() {
	st := m.core.Status()
	s := &State{Document: m.doc, Index: m.index, Running: st.Running && m.live != nil, Process: st, Terminal: m.terminal != "", Problem: m.problem,
		Traffic: m.history.Snapshot(), Proxies: m.proxies, Selections: slices.Clone(m.selections), DiskChanged: m.external}
	if m.terminalRecovery != 0 {
		s.TerminalRecovery = m.terminalRecovery
		s.Problem = errTerminalRecovery.Error()
		if m.problem != "" {
			s.Problem += "\n" + m.problem
		}
	}
	s.Tun = s.Running && m.live.Tun
	if m.proxy != nil {
		s.Proxy = m.proxy.Active()
		s.ProxyTarget = m.proxy.Target()
	}
	if s.ProxyTarget != m.proxyRecovery {
		m.proxyRecovery = ""
	}
	if recovery := m.recoveryProblem(); recovery != nil {
		if m.networkRecovery == 0 {
			m.revision++
			m.networkRecovery = m.revision
		}
		s.NetworkRecovery = m.networkRecovery
		m.undo = nil
		if s.Problem != "" {
			s.Problem += "\n"
		}
		s.Problem += recovery.Error()
	} else {
		m.networkRecovery = 0
	}
	if m.undo != nil {
		s.Change = m.undo.Change
	}
	m.published.Store(s)
}

// Start is called after startup recovery and by an explicit resume. It only
// accepts the exact known-good file, even if a newer disk file parses.
func (m *Manager) Start(ctx context.Context, automatic bool) (err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return net.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !automatic && m.networkRecovery != 0 {
		return m.recoveryProblem()
	}
	if (m.live != nil || m.haltPending) && m.core.Status().Running {
		return m.recoveryProblem()
	}
	defer func() {
		// A pending cleanup has its own status, cleared on successful retry.
		if err != nil && m.recoveryProblem() == nil {
			m.problem = err.Error()
		}
		m.publish()
	}()
	if m.live != nil || m.haltPending {
		// An explicit resume can race the poll that normally cleans up a
		// crashed process. Do not reuse its TUN plan or proxy endpoint.
		if automatic {
			return m.handleExit(ctx)
		}
		if err := m.stopLocked(ctx); err != nil {
			return err
		}
	}
	if m.guard != nil {
		if err = m.guard.Recover(ctx); err != nil {
			m.journal = true
			return err
		}
		m.journal = false
	}
	if automatic && (m.doc == nil || m.external || m.service != nil && m.service.CorePaused()) {
		return nil
	}
	if m.doc == nil {
		return ErrNoConfig
	}
	if err = m.checkDisk(); err != nil {
		return err
	}
	if m.legacy != nil && m.legacy.Active() {
		return ErrAccessTun
	}
	if m.terminal != "" && m.doc.Tun {
		return ErrTerminal
	}
	if m.proxy != nil && m.proxy.Active() && m.terminal == "" {
		return ErrAccessProxy
	}
	if err = m.validate(ctx, m.doc); err != nil {
		return err
	}
	proxy := automatic && m.service != nil && m.service.LastNetworkMode() == store.ModeProxy && !m.doc.Tun && m.terminal == ""
	err = m.activate(ctx, m.doc, proxy)
	if err == nil && !automatic && m.service != nil {
		err = m.service.SetCorePaused(false)
	}
	if err != nil {
		cleanup, cancel := recoveryContext(ctx)
		defer cancel()
		return errors.Join(err, m.stopLocked(cleanup))
	}
	m.problem = ""
	m.sample(ctx)
	return nil
}

func recoveryContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 35*time.Second)
}

func (m *Manager) checkDisk() error {
	disk, err := m.files.Load()
	if err != nil || Version(disk) != Version(m.doc) {
		m.external = true
		return profile.ErrStale
	}
	m.external = false
	return nil
}

func (m *Manager) Stop(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	defer m.publish()
	if m.closed {
		return net.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := m.stopLocked(ctx); err != nil {
		return err
	}
	if m.service != nil {
		return m.service.SetCorePaused(true)
	}
	return nil
}

// RetryNetworkRecovery finishes the failed steps without starting a process,
// loading a file or changing startup preferences. Keep a healthy, approved
// core running when only the OS proxy or an old route journal needs cleanup.
func (m *Manager) RetryNetworkRecovery(ctx context.Context, recovery uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return net.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if recovery == 0 || recovery != m.networkRecovery || m.terminal != "" || m.recoveryProblem() == nil {
		return errNetworkChanged
	}
	defer m.publish()
	if target := m.proxyRecovery; target != "" {
		if m.proxy == nil || m.proxy.Target() != target {
			return errNetworkChanged
		}
		if err := m.trackProxy(target, m.proxy.ReleaseTarget(ctx, target)); err != nil {
			return err
		}
	}
	if m.haltPending || m.live != nil && (m.live.Version != Version(m.doc) || !m.core.Status().Running) {
		return m.stopLocked(ctx)
	}
	if m.journal && (m.live == nil || !m.live.Tun) {
		return m.disarm(ctx)
	}
	return nil
}

// Shutdown restores the OS while the owned listeners are still available.
// The platform journal is retained if the setting cannot be restored.
func (m *Manager) Close(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	first := !m.closed
	if !first && !m.haltPending && !m.journal && m.proxyRecovery == "" {
		return nil
	}
	m.closed = true
	var errs []error
	// A retry must only finish the unfinished steps. In particular, never
	// stop a new process started by a later owner of the same engine.
	if first || m.proxyRecovery != "" {
		errs = append(errs, m.releaseOwnedProxy(ctx))
	}
	if first || m.haltPending {
		errs = append(errs, m.halt(ctx))
	} else if m.journal {
		errs = append(errs, m.disarm(ctx))
	}
	if m.entry != nil {
		errs = append(errs, m.entry.Close())
		m.terminal, m.entry, m.terminalRecovery = "", nil, 0
	}
	if m.access != nil && !m.haltPending {
		errs = append(errs, m.access.Close())
	}
	m.publish()
	return errors.Join(errs...)
}

func (m *Manager) stopLocked(ctx context.Context) error {
	if m.terminal == "" {
		if err := m.releaseOwnedProxy(ctx); err != nil {
			return err
		}
	}
	return m.halt(ctx)
}
func (m *Manager) halt(ctx context.Context) error {
	err := m.core.Stop(ctx)
	m.haltPending = m.core.Status().Running
	if m.haltPending {
		if err == nil {
			err = errors.New("内核仍在运行，请重试停止")
		}
		return err
	}
	m.live = nil
	m.history.Close(time.Now())
	m.proxies = nil
	m.undo = nil
	if m.journal {
		err = errors.Join(err, m.disarm(ctx))
	}
	return err
}
func (m *Manager) disarm(ctx context.Context) error {
	if m.guard == nil {
		return ErrNoGuard
	}
	if err := m.guard.Recover(ctx); err != nil {
		return err
	}
	m.journal = false
	return nil
}

// Poll is skipped during mutations. Transient controller failure cannot turn
// every live connection into a historical record.
func (m *Manager) Poll(ctx context.Context) error {
	if !m.mu.TryLock() {
		return nil
	}
	defer m.mu.Unlock()
	if m.closed {
		return net.ErrClosed
	}
	if m.live == nil {
		if m.proxyActive() != m.State().Proxy || m.proxy != nil && m.proxy.Target() != m.State().ProxyTarget {
			m.publish()
		}
		return nil
	}
	defer m.publish()
	if !m.core.Status().Running {
		return m.handleExit(ctx)
	}
	return m.sample(ctx)
}

func (m *Manager) handleExit(ctx context.Context) error {
	m.problem = mihomo.ErrExited.Error()
	if err := m.stopLocked(ctx); err != nil {
		return errors.Join(mihomo.ErrExited, err)
	}
	return mihomo.ErrExited
}

func (m *Manager) sample(ctx context.Context) error {
	return m.sampleChoice(ctx, nil)
}

func (m *Manager) sampleChoice(ctx context.Context, request *SelectionRequest) error {
	s, err := m.core.Snapshot(ctx)
	if err != nil {
		if ctx.Err() == nil {
			m.problem = mihomo.ErrController.Error()
		}
		return err
	}
	if m.problem == mihomo.ErrController.Error() {
		m.problem = ""
	}
	if u := m.undo; u != nil && u.group != "" && !u.selectionReversal().matches(s.Proxies[u.group]) {
		// Once the core has changed this group, a later coincidence of
		// names cannot turn the previous request back into a valid undo.
		m.undo = nil
	}
	m.history.Observe(Frame(s))
	if m.live != nil {
		for _, g := range m.live.Groups {
			prev, now := m.proxies[g.Name].Now, s.Proxies[g.Name].Now
			if prev != "" && now != "" && prev != now {
				reason := "内核切换，未提供触发原因"
				if request != nil && request.Group == g.Name && request.Previous == prev && request.confirmed(s.Proxies[g.Name]) {
					reason = request.Reason
				}
				m.selections = append(m.selections, Selection{Time: s.At, Group: g.Name, Previous: prev, Next: now, Reason: reason})
			}
		}
		if len(m.selections) > 64 {
			m.selections = slices.Clone(m.selections[len(m.selections)-64:])
		}
	}
	m.proxies = s.Proxies
	return nil
}
func (m *Manager) ClearHistory() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.history.ClearClosed()
	m.selections = nil
	m.publish()
}

func (m *Manager) Disconnect(ctx context.Context, r traffic.Record) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.State().Traffic.Find(r.ID)
	if !ok || old.State != traffic.Active || old.CoreID != r.CoreID || m.live == nil {
		return errors.New("这条连接已结束")
	}
	if err := m.core.Disconnect(ctx, old.CoreID); err != nil {
		return err
	}
	err := m.sample(ctx)
	m.publish()
	return err
}
func (m *Manager) Delay(ctx context.Context, name, target string, group bool) (map[string]time.Duration, error) {
	if group {
		return m.core.GroupDelay(ctx, name, target, 10*time.Second)
	}
	d, err := m.core.Delay(ctx, name, target, 10*time.Second)
	if err != nil {
		return nil, err
	}
	return map[string]time.Duration{name: d}, nil
}
