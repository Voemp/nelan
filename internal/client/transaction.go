package client

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"

	"nelan/internal/app"
	"nelan/internal/mihomo"
	"nelan/internal/profile"
)

func (m *Manager) validate(ctx context.Context, d *profile.Document) error {
	if d == nil {
		return ErrNoConfig
	}
	if _, err := plan(d); err != nil {
		return err
	}
	if d.Tun {
		if m.terminal != "" {
			return ErrTerminal
		}
		if m.guard == nil {
			return ErrNoGuard
		}
	}
	if m.legacy != nil && m.legacy.Active() {
		return ErrAccessTun
	}
	if m.access != nil {
		if err := m.access.Preflight(d.Raw); err != nil {
			return err
		}
	}
	if len(d.CheckPorts(nil)) > 0 {
		return mihomo.ErrListener
	}
	return m.core.Check(ctx, d.Raw)
}

func (m *Manager) Apply(ctx context.Context, r *Review) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	defer m.publish()
	if m.closed {
		return net.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if r == nil || r.File == nil || r.Diff == nil || r.Next == nil || Version(r.Before) != Version(m.doc) || !bytes.Equal(r.Diff.Raw(), r.File.Raw()) || !bytes.Equal(r.Next.Raw, r.File.Raw()) {
		return profile.ErrStale
	}
	if len(r.Blockers) > 0 {
		return errors.New(strings.Join(r.Blockers, "\n"))
	}
	if err := m.checkProxyOwner(); err != nil {
		return err
	}
	if err := m.recoveryProblem(); err != nil {
		return err
	}
	wasProxy := m.terminal == "" && m.proxyActive()
	if err := m.applyLocked(ctx, r.File, wasProxy && !r.Next.Tun); err != nil {
		return err
	}
	// A confirmed YAML edit can turn off the system proxy just like Switch.
	// Do not restore that displaced proxy when a later edit disables TUN.
	if wasProxy && !m.proxyActive() {
		m.remember()
	}
	m.undo = nil
	return nil
}

func (m *Manager) proxyActive() bool { return m.proxy != nil && m.proxy.Active() }

// Derive the expected address from our listener, never from the setting we
// are about to release. The legacy proxy shares the same ProxyMode.
func (m *Manager) ownedTarget() string {
	if m.terminal != "" {
		return m.terminal
	}
	if m.live != nil && !m.live.Tun {
		return Loopback(m.live.MixedPort)
	}
	return ""
}

func (m *Manager) checkProxyOwner() error {
	if !m.proxyActive() {
		return nil
	}
	if target := m.proxy.Target(); target == "" {
		return ErrAccessProxy
	} else if target != m.ownedTarget() {
		return app.ErrProxyTargetChanged
	}
	return nil
}

func (m *Manager) releaseOwnedProxy(ctx context.Context) error {
	target := m.ownedTarget()
	if m.proxyRecovery != "" {
		target = m.proxyRecovery
	}
	if target != "" && m.proxy != nil && m.proxy.Target() == target {
		return m.trackProxy(target, m.proxy.ReleaseTarget(ctx, target))
	}
	return nil
}

// ProxyMode retains an endpoint when the backend cannot roll back a partial
// write. Active then means the listener is needed, not a confirmed install.
func (m *Manager) trackProxy(target string, err error) error {
	if err != nil && target != "" && m.proxy.Target() == target {
		m.proxyRecovery = target
		m.undo = nil
	} else if m.proxyRecovery == target {
		m.proxyRecovery = ""
	}
	return err
}

// applyLocked is the sole write path, including immediate tun.enable edits.
// Only compensate with what was actually running. The previous disk bytes can
// be unapproved, invalid or absent, and must never be executed on failure.
func (m *Manager) applyLocked(ctx context.Context, p *profile.Preview, proxy bool) error {
	prev := m.live
	if prev != nil && !m.core.Status().Running {
		return m.handleExit(ctx)
	}
	wasProxy := m.proxyActive() && m.terminal == ""
	var rollbackAccess func() error
	if m.access != nil {
		rollbackAccess = m.access.Checkpoint()
	}
	next, err := profile.Parse(p.Raw())
	if err != nil {
		return err
	}
	if proxy && next.MixedPort == 0 {
		return ErrMixed
	}
	applied, coreAttempted := false, false
	var detail error
	d, err := m.files.Apply(ctx, p, profile.Hooks{
		Check: func(ctx context.Context, _ []byte) error {
			detail = m.validate(ctx, next)
			return detail
		},
		Apply: func(ctx context.Context, _ []byte) error {
			if !applied {
				applied = true
				detail = m.prepareActivation(ctx, next, proxy)
				if detail == nil {
					coreAttempted = true
					detail = m.loadCore(ctx, next, proxy)
				}
				return detail
			}
			if !coreAttempted {
				// A route conflict or a canceled preparation did not reload
				// the core. Leave its connections and the access policy alone.
				if prev != nil && !m.core.Status().Running {
					return m.handleExit(ctx)
				}
				if m.journal && (prev == nil || !prev.Tun) {
					if err := m.disarm(ctx); err != nil {
						return err
					}
				}
				if wasProxy && !m.proxyActive() {
					return m.setProxy(ctx, true)
				}
				return nil
			}
			if rollbackAccess != nil {
				if err := rollbackAccess(); err != nil {
					return errors.Join(err, m.stopLocked(ctx))
				}
			}
			if prev == nil {
				return m.stopLocked(ctx)
			}
			// Engine.Apply starts a new child when there is no live process.
			// Compensation may reload an existing child, never revive one.
			if !m.core.Status().Running {
				return errors.Join(mihomo.ErrExited, m.stopLocked(ctx))
			}
			if err := m.activate(ctx, prev, wasProxy); err != nil {
				return errors.Join(err, m.stopLocked(ctx))
			}
			return nil
		},
	})
	if err != nil {
		if errors.Is(err, profile.ErrRestore) {
			// A rollback may have restored the file but failed on the OS
			// side. The pending recovery has a separate, retryable warning.
			if m.recoveryProblem() == nil || m.checkDisk() != nil {
				m.problem = "未能完整还原。请检查当前网络状态与配置历史。"
			}
		}
		if errors.Is(err, profile.ErrStale) {
			m.external = true
		}
		if detail != nil {
			return errors.Join(err, detail)
		}
		return err
	}
	m.doc = d
	m.live = d
	m.index = NewIndex(d)
	m.external = false
	m.problem = ""
	m.sample(ctx)
	if m.service != nil {
		if err := m.service.SetCorePaused(false); err != nil {
			m.problem = "内核已启用，无法保存自动启动偏好。"
		}
	}
	return nil
}

// activate runs only under the serialized mutation lock.
func (m *Manager) activate(ctx context.Context, d *profile.Document, proxy bool) error {
	if err := m.prepareActivation(ctx, d, proxy); err != nil {
		return err
	}
	return m.loadCore(ctx, d, proxy)
}

func (m *Manager) prepareActivation(ctx context.Context, d *profile.Document, proxy bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d == nil {
		return ErrNoConfig
	}
	if d.Tun && m.terminal != "" {
		return ErrTerminal
	}
	if d.Tun && proxy {
		return errors.New("请只选择一种接管方式")
	}
	if err := m.checkProxyOwner(); err != nil {
		return err
	}
	if m.legacy != nil && m.legacy.Active() {
		return ErrAccessTun
	}
	if m.access != nil {
		if err := m.access.Preflight(d.Raw); err != nil {
			return err
		}
	}
	if m.terminal == "" && m.proxyActive() && (d.Tun || !proxy || m.proxy.Target() != Loopback(d.MixedPort)) {
		if err := m.setProxy(ctx, false); err != nil {
			return err
		}
	}
	if d.Tun {
		if m.guard == nil {
			return ErrNoGuard
		}
		// Restoring a TUN after a failed disable needs a fresh plan. The
		// previous journal may still be waiting for the OS to release it.
		if m.journal && (m.live == nil || !m.live.Tun) {
			if err := m.disarm(ctx); err != nil {
				return err
			}
		}
		if err := m.guard.Prepare(ctx, d, m.live); err != nil {
			// Prepare may observe cancellation after publishing the journal.
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				m.journal = true
			}
			return err
		}
		m.journal = true
	}
	return ctx.Err()
}

// During an in-flight reload the controller cannot prove the version of
// new dials. Mark that interval explicitly, including unsuccessful reloads.
func (m *Manager) loadCore(ctx context.Context, d *profile.Document, proxy bool) error {
	previous := m.live
	started := time.Now()
	apply := m.core.Apply
	if previous != nil {
		if !m.core.Status().Running {
			return mihomo.ErrExited
		}
		m.history.Change(started, "")
		apply = m.core.Reload
	}
	if err := apply(ctx, d.Raw); err != nil {
		if previous != nil && m.core.Status().Running {
			m.history.Change(time.Now(), previous.Version)
		}
		return err
	}
	if !m.core.Status().Running {
		return mihomo.ErrExited
	}
	m.live = d
	if previous != nil {
		started = time.Now()
	}
	m.history.Change(started, d.Version)
	if d.Tun {
		if err := m.guard.Verify(ctx); err != nil {
			return err
		}
	} else if m.journal {
		if err := m.disarm(ctx); err != nil {
			return err
		}
	}
	if m.access != nil {
		if err := m.access.Applied(d.Raw); err != nil {
			return err
		}
	}
	if proxy {
		if err := m.setProxy(ctx, true); err != nil {
			return err
		}
	}
	if !m.core.Status().Running {
		return mihomo.ErrExited
	}
	return ctx.Err()
}

func (m *Manager) setProxy(ctx context.Context, on bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.proxy == nil {
		return errors.New("当前系统代理不可用，请检查权限和恢复日志")
	}
	if !on {
		target := m.ownedTarget()
		return m.trackProxy(target, m.proxy.ReleaseTarget(ctx, target))
	}
	if m.terminal != "" {
		return m.proxy.PointAt(ctx, m.terminal)
	}
	if m.live == nil || !m.core.Status().Running {
		return mihomo.ErrNotRunning
	}
	if m.live.Tun || m.journal {
		return errors.New("TUN 路由仍在使用，未更改系统代理")
	}
	endpoint := Loopback(m.live.MixedPort)
	if endpoint == "" {
		return ErrMixed
	}
	for _, l := range m.live.Listeners {
		if l.Path == "mixed-port" && l.Network == "tcp" && l.Address != endpoint {
			return errors.New("请让 mixed-port 监听 127.0.0.1，再启用系统代理")
		}
	}
	if m.proxyRecovery == endpoint {
		return errProxyRecovery
	}
	return m.trackProxy(endpoint, m.proxy.PointAt(ctx, endpoint))
}

// A proxy-only switch has no Workspace.Apply callback to compensate a
// cancellation that arrives while the OS is writing the setting.
func (m *Manager) switchProxy(ctx context.Context, on bool) error {
	if err := m.setProxy(ctx, on); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		cleanup, cancel := recoveryContext(ctx)
		defer cancel()
		return errors.Join(err, m.setProxy(cleanup, !on))
	}
	return nil
}

type Mode string

const (
	System Mode = "系统代理"
	Tunnel Mode = "TUN"
)

type undo struct {
	Change
	old                                *profile.Document
	version, group, selected, previous string
	proxy, wasProxy                    bool
	tunBefore, tunAfter                []byte
	members                            []string
}

func sharedPrefix(a, b []byte) int {
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	return i
}

// MergeTun makes one contiguous edit. Remember just that edit, including
// any inserted mapping or original spelling, never the entire user draft.
func (u *undo) rememberTun(before, after []byte) {
	for len(before) > 0 && len(after) > 0 && before[len(before)-1] == after[len(after)-1] {
		before, after = before[:len(before)-1], after[:len(after)-1]
	}
	start := sharedPrefix(before, after)
	u.tunBefore, u.tunAfter = bytes.Clone(before[start:]), bytes.Clone(after[start:])
}

func (u *undo) restoreDraft(live, draft []byte) ([]byte, error) {
	_, toggled, err := profile.MergeTun(live, draft, u.old.Tun)
	if err != nil || draft == nil {
		return toggled, err
	}
	// Use the validated scalar's current position, even if later edits
	// moved it. A matching string in a comment cannot be an undo target.
	pos, n := sharedPrefix(draft, toggled), len(u.tunAfter)
	if n == 0 || pos >= len(draft) {
		return nil, profile.ErrDraftConflict
	}
	start := max(0, pos-n+1)
	window := draft[start:min(len(draft), pos+n)]
	at := bytes.Index(window, u.tunAfter)
	if at < 0 || at != bytes.LastIndex(window, u.tunAfter) {
		return nil, profile.ErrDraftConflict
	}
	at += start
	restored := slices.Replace(bytes.Clone(draft), at, at+n, u.tunBefore...)
	if !bytes.Equal(restored, toggled) {
		// Removing generated YAML must leave a valid draft compatible with
		// the original field, including inherited settings and aliases.
		if _, _, err := profile.MergeTun(u.old.Raw, restored, !u.old.Tun); err != nil {
			return nil, err
		}
	}
	return restored, nil
}

func setting(proxy, tun bool) string {
	if proxy {
		return "系统代理"
	}
	if tun {
		return "TUN"
	}
	return "均关闭"
}

func (m *Manager) Switch(ctx context.Context, mode Mode, enabled bool, base string, draft []byte) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	defer m.publish()
	if m.closed {
		return draft, net.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return draft, err
	}
	if base != Version(m.doc) {
		return draft, profile.ErrStale
	}
	if m.terminal != "" {
		return draft, ErrTerminal
	}
	if m.live == nil || !m.core.Status().Running {
		return draft, mihomo.ErrNotRunning
	}
	if err := m.checkProxyOwner(); err != nil {
		return draft, err
	}
	if err := m.recoveryProblem(); err != nil {
		if err == errProxyRecovery && mode == System && !enabled {
			if err := m.setProxy(ctx, false); err != nil {
				return draft, err
			}
			m.remember()
			return draft, nil
		}
		return draft, err
	}
	if err := m.checkDisk(); err != nil {
		return draft, err
	}
	before := m.doc
	wasProxy, wasTun := m.proxyActive(), before.Tun
	nextProxy, nextTun := wasProxy, wasTun
	switch mode {
	case System:
		nextProxy = enabled
		if enabled {
			nextTun = false
		}
	case Tunnel:
		nextTun = enabled
		if enabled {
			nextProxy = false
		}
	default:
		return draft, errors.New("未知接管模式")
	}
	if nextProxy == wasProxy && nextTun == wasTun {
		return draft, nil
	}
	if nextProxy && before.MixedPort == 0 {
		return draft, ErrMixed
	}
	path := "mixed-port"
	merged := draft
	if nextTun != wasTun {
		raw, edited, err := profile.MergeTun(before.Raw, draft, nextTun)
		if err != nil {
			return draft, err
		}
		p, err := m.files.PreviewAt(base, raw)
		if err != nil {
			return draft, err
		}
		if err := m.applyLocked(ctx, p, nextProxy); err != nil {
			return draft, err
		}
		path = "tun.enable"
		merged = edited
	} else {
		if err := m.switchProxy(ctx, nextProxy); err != nil {
			return draft, err
		}
	}
	m.revision++
	m.undo = &undo{Change: Change{Title: "接管方式", Path: path, Before: setting(wasProxy, wasTun), After: setting(nextProxy, nextTun), Revision: m.revision}, old: before, version: m.doc.Version, proxy: nextProxy, wasProxy: wasProxy}
	if nextTun != wasTun {
		if draft != nil {
			m.undo.rememberTun(draft, merged)
		} else {
			m.undo.rememberTun(before.Raw, m.doc.Raw)
		}
	}
	m.remember()
	return merged, nil
}

func (m *Manager) remember() {
	if m.service != nil {
		m.service.RecordNetworkMode(m.proxy, m.legacy)
	}
}

func (m *Manager) Undo(ctx context.Context, revision uint64, draft []byte) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	defer m.publish()
	u := m.undo
	if m.closed || u == nil || u.Revision != revision || m.live == nil || !m.core.Status().Running || u.version != Version(m.doc) || m.proxyActive() != u.proxy || m.terminal != "" {
		return draft, ErrUndo
	}
	if err := ctx.Err(); err != nil {
		return draft, err
	}
	if m.recoveryProblem() != nil || u.group == "" && m.checkProxyOwner() != nil {
		return draft, ErrUndo
	}
	if err := m.checkDisk(); err != nil {
		return draft, err
	}
	if u.group != "" {
		if err := m.sample(ctx); err != nil {
			return draft, err
		}
		if m.undo != u {
			return draft, ErrUndo
		}
		// Changing a selector must not alter the recorded network mode.
		return draft, m.selectAndConfirm(ctx, u.selectionReversal())
	} else if u.old.Tun != m.doc.Tun {
		merged, err := u.restoreDraft(m.doc.Raw, draft)
		if err != nil {
			return draft, err
		}
		p, err := m.files.PreviewAt(u.version, u.old.Raw)
		if err != nil {
			return draft, err
		}
		if err := m.applyLocked(ctx, p, u.wasProxy); err != nil {
			return draft, err
		}
		draft = merged
	} else if err := m.switchProxy(ctx, u.wasProxy); err != nil {
		return draft, err
	}
	m.undo = nil
	m.remember()
	return draft, nil
}

func (m *Manager) Select(ctx context.Context, base, group, node string) error {
	current := m.State().Proxies[group]
	return m.SelectFrom(ctx, SelectionRequest{
		Version: base, Group: group, Previous: current.Now, Next: node, Members: current.All, Reason: "手动选择",
	})
}

// SelectionRequest binds a manual choice or an approved measurement to the
// exact roster visible to the user, including members supplied by providers.
type SelectionRequest struct {
	Version, Group, Previous, Next, Reason string
	Members                                []string
}

func (r SelectionRequest) matches(g mihomo.Proxy) bool {
	return r.Previous != "" && r.Previous == g.Now && (g.Name == "" || g.Name == r.Group) &&
		(strings.EqualFold(g.Type, "Selector") || strings.EqualFold(g.Type, "select")) &&
		slices.Equal(g.All, r.Members) && slices.Contains(g.All, r.Previous) && slices.Contains(g.All, r.Next)
}

func (r SelectionRequest) confirmed(g mihomo.Proxy) bool {
	r.Previous, r.Next = r.Next, r.Previous
	return r.matches(g)
}

func (u *undo) selectionReversal() SelectionRequest {
	return SelectionRequest{Version: u.version, Group: u.group, Previous: u.selected, Next: u.previous, Members: u.members, Reason: "撤销切换"}
}

// Both forward and reverse requests require a fresh controller observation.
// A successful PUT alone does not establish either an outcome or an undo.
func (m *Manager) selectAndConfirm(ctx context.Context, r SelectionRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.undo = nil
	if err := m.core.Select(ctx, r.Group, r.Next); err != nil {
		return err
	}
	if err := m.sampleChoice(ctx, &r); err != nil {
		return err
	}
	if !r.confirmed(m.proxies[r.Group]) || !m.core.Status().Running {
		return fmt.Errorf("内核尚未确认 %s 的实际选择，请刷新", r.Group)
	}
	return nil
}

func (m *Manager) SelectFrom(ctx context.Context, r SelectionRequest) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	defer m.publish()
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.closed || m.live == nil || !m.core.Status().Running {
		return mihomo.ErrNotRunning
	}
	if err := m.recoveryProblem(); err != nil {
		return err
	}
	if m.terminal != "" {
		return ErrTerminal
	}
	if r.Version != Version(m.doc) {
		return profile.ErrStale
	}
	g, ok := m.index.Groups[r.Group]
	if !ok || !strings.EqualFold(g.Type, "select") {
		return errors.New("仅手动策略组可切换")
	}
	if err := m.sample(ctx); err != nil {
		return err
	}
	if !r.matches(m.proxies[r.Group]) {
		return errors.New("当前线路或策略组成员已变化，请重新选择")
	}
	if r.Next == r.Previous {
		return nil
	}
	if err := m.selectAndConfirm(ctx, r); err != nil {
		return err
	}
	path := g.Path
	for _, ref := range g.Members {
		if ref.Name == r.Next {
			path = ref.Path
			break
		}
	}
	m.revision++
	m.undo = &undo{Change: Change{Title: r.Group, Before: r.Previous, After: r.Next, Path: path, Revision: m.revision},
		group: r.Group, previous: r.Previous, selected: r.Next, version: r.Version, proxy: m.proxyActive(), members: slices.Clone(r.Members)}
	return nil
}
