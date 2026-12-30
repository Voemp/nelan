package tunguard

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"
)

var (
	ErrConflict   = errors.New("TUN 接管冲突，已保留原设置")
	ErrPermission = errors.New("运行内核的权限不足")
	ErrPending    = errors.New("上一轮 TUN 接管仍待恢复，已保留日志")
	ErrUnverified = errors.New("未能验证 TUN 状态")
)

// Guard serializes one sidecar's lifecycle. The controller must also
// serialize Apply and Stop. Run Recover at startup and after disabling TUN
// or stopping the owned child, including when Apply or Verify fails.
type Guard struct {
	mu       sync.Mutex
	path     string
	probe    Probe
	native   bool
	watch    ruleWatch
	session  *record
	evidence *Evidence
}

// A policy watch belongs to one live controller. No part of its authority
// is persisted in the journal or exposed through an injected Probe.
type ruleWatch interface {
	close()
	release(context.Context, *Guard, record, Snapshot) (Snapshot, error)
}

// New uses a native read-only probe when probe is nil. Use a dedicated
// journal path, distinct from the resource TUN's tun-routes.json.
func New(journalPath string, probe Probe) *Guard {
	native := probe == nil
	if native {
		probe = nativeProbe
	}
	return &Guard{path: journalPath, probe: probe, native: native}
}

func (g *Guard) snapshot(ctx context.Context) (Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	s, err := g.probe(ctx)
	if err != nil {
		return Snapshot{}, fmt.Errorf("读取系统接口和路由失败：%w", err)
	}
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	if err := s.validate(); err != nil {
		return Snapshot{}, err
	}
	return s, nil
}

// Preflight checks a prospective enable without writing. Prepare always
// repeats the checks, since an earlier preview cannot authorize an Apply.
func (g *Guard) Preflight(ctx context.Context, p Plan) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	_, err := g.preflight(ctx, p)
	return err
}

func (g *Guard) preflight(ctx context.Context, p Plan) (record, error) {
	if _, found, err := readRecord(g.path); err != nil {
		return record{}, err
	} else if found || g.session != nil {
		return record{}, ErrPending
	}
	s, err := g.snapshot(ctx)
	if err != nil {
		return record{}, err
	}
	p, err = p.resolve(s)
	if err != nil {
		return record{}, err
	}
	if !s.CanConfigure {
		switch s.Platform {
		case "windows":
			return record{}, fmt.Errorf("%w，Windows 创建 TUN 需要管理员权限", ErrPermission)
		case "linux":
			return record{}, fmt.Errorf("%w，Linux 需要 /dev/net/tun 和 CAP_NET_ADMIN", ErrPermission)
		default:
			return record{}, fmt.Errorf("%w，macOS 配置 utun 和路由需要管理员权限", ErrPermission)
		}
	}
	targets, err := p.targets(s.Platform)
	if err != nil {
		return record{}, err
	}
	before, _, err := s.inspect(p, targets, false)
	if err != nil {
		return record{}, err
	}
	j := record{Version: version, Platform: s.Platform, Plan: p, Targets: targets, Before: before}
	j.previous = make(map[int]uint64, len(s.Interfaces))
	for _, iface := range s.Interfaces {
		j.previous[iface.Index] = iface.Identity
	}
	return j, nil
}

// Prepare publishes a synced, exclusive write-ahead record. Only a nil
// return permits the controller to apply the exact YAML that produced p.
func (g *Guard) Prepare(ctx context.Context, p Plan) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	j, err := g.preflight(ctx, p)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	j.Token = rand.Text()
	var watch ruleWatch
	if g.native && j.Platform == "linux" && j.Plan.AutoRoute {
		watch, err = startRuleWatch()
		if err != nil {
			return fmt.Errorf("无法跟踪本次 Linux 策略变更：%w", err)
		}
	}
	if err := publish(g.path, &j, true); err != nil {
		if watch != nil {
			watch.close()
		}
		return fmt.Errorf("预写 Mihomo TUN 恢复日志失败：%w", err)
	}
	g.watch = watch
	g.session = &j
	g.evidence = nil
	return ctx.Err()
}

// Verify checks one current sample after Apply. A caller waiting for the
// kernel may retry ErrUnverified. A new guard cannot adopt a prior session.
func (g *Guard) Verify(ctx context.Context) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.evidence = nil
	j, found, err := readRecord(g.path)
	if err != nil {
		return err
	}
	if !found || g.session == nil || g.session.digest != j.digest {
		return fmt.Errorf("%w：没有本次接管的预写日志", ErrUnverified)
	}
	s, err := g.snapshot(ctx)
	if err != nil {
		return err
	}
	if s.Platform != j.Platform {
		return fmt.Errorf("%w：系统平台已变化", ErrConflict)
	}
	before, observed, err := s.inspect(j.Plan, j.Targets, true)
	if err != nil {
		return err
	}
	if !sameRows(j.Before, before) {
		return fmt.Errorf("%w：原默认路由已改变", ErrConflict)
	}
	for index, id := range g.session.previous {
		if index == observed.Index || id != 0 && id == observed.Identity {
			return fmt.Errorf("%w：TUN 使用了接管前已有的接口身份", ErrConflict)
		}
	}
	if j.Observed != nil {
		old := j.Observed
		if old.Device != observed.Device || old.Index != observed.Index || old.Identity != observed.Identity ||
			!sameRows(old.Routes, observed.Routes) || !sameRows(old.Rules, observed.Rules) {
			return fmt.Errorf("%w：已验证的设备、路由或策略规则已被替换", ErrConflict)
		}
		if err := j.unchanged(g.path); err != nil {
			return err
		}
	} else {
		j.Observed = &observed
		if err := publish(g.path, &j, false); err != nil {
			return fmt.Errorf("记录 TUN 验证结果失败：%w", err)
		}
		g.session.digest = j.digest
	}
	g.evidence = &observed
	return nil
}

// Evidence returns a copy of the most recent successful Verify sample.
// A failed Verify or a recovery attempt invalidates the sample.
func (g *Guard) Evidence() (Evidence, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.evidence == nil {
		return Evidence{}, false
	}
	e := *g.evidence
	e.Routes = slices.Clone(e.Routes)
	e.Rules = slices.Clone(e.Rules)
	return e, true
}

// Recover confirms the sidecar/OS released all reserved resources. This
// never kills a process or replays a route deletion from an untrusted file.
// A live native Linux session may release its witnessed policy additions
// after the interface disappears. Keep ambiguous or partial state pending.
func (g *Guard) Recover(ctx context.Context) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.evidence = nil
	j, found, err := readRecord(g.path)
	if err != nil {
		return err
	}
	if !found {
		if g.session != nil {
			return fmt.Errorf("%w：运行期间恢复日志丢失", ErrUnverified)
		}
		return nil
	}
	if g.session != nil && g.session.digest != j.digest {
		return ErrPending
	}
	s, err := g.snapshot(ctx)
	if err != nil {
		return errors.Join(ErrPending, err)
	}
	if s.Platform != j.Platform {
		return fmt.Errorf("%w：日志属于其他平台", ErrPending)
	}
	before, _, err := s.inspect(j.Plan, j.Targets, false)
	if err != nil && g.native && g.session != nil && g.watch != nil && j.Observed != nil && len(j.Observed.Rules) > 0 {
		s, err = g.watch.release(ctx, g, j, s)
		if err != nil {
			return errors.Join(ErrPending, err)
		}
		before, _, err = s.inspect(j.Plan, j.Targets, false)
	}
	if err != nil {
		return fmt.Errorf("%w，请先确认原内核已停止：%w", ErrPending, err)
	}
	if !sameRows(j.Before, before) {
		return fmt.Errorf("%w：原默认路由尚未恢复", ErrPending)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := j.unchanged(g.path); err != nil {
		return err
	}
	if err := os.Remove(g.path); err != nil {
		return fmt.Errorf("移除已恢复的 TUN 日志失败：%w", err)
	}
	g.session = nil
	if g.watch != nil {
		g.watch.close()
		g.watch = nil
	}
	return nil
}

func sameRows[T comparable](a, b []T) bool {
	if len(a) != len(b) {
		return false
	}
	counts := make(map[T]int, len(a))
	for _, row := range a {
		counts[row]++
	}
	for _, row := range b {
		if counts[row] == 0 {
			return false
		}
		counts[row]--
	}
	return true
}
