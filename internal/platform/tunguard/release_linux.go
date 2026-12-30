//go:build linux && !android

package tunguard

import (
	"context"
	"errors"
	"fmt"
	"syscall"

	"github.com/mdlayher/netlink"
	"golang.org/x/sys/unix"

	"nelan/internal/platform/ruleowner"
)

// The descriptor subscribes before the sidecar can create any rules. There
// is no background task or persisted delete request. Overflow or a replaced
// rule invalidates the entire lease, even if today's dump looks identical.
type policyWatch struct {
	fd      int
	pending map[Rule][]byte
}

func startRuleWatch() (ruleWatch, error) {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, unix.NETLINK_ROUTE)
	if err != nil {
		return nil, err
	}
	const groups = 1<<(unix.RTNLGRP_IPV4_RULE-1) | 1<<(unix.RTNLGRP_IPV6_RULE-1)
	if err := unix.Bind(fd, &unix.SockaddrNetlink{Family: unix.AF_NETLINK, Groups: groups}); err != nil {
		unix.Close(fd)
		return nil, err
	}
	return &policyWatch{fd: fd}, nil
}

func (w *policyWatch) close() {
	if w.fd >= 0 {
		unix.Close(w.fd)
		w.fd = -1
	}
}

func (w *policyWatch) observe(action uint16, data []byte) error {
	if action != unix.RTM_NEWRULE && action != unix.RTM_DELRULE {
		return errors.New("Linux 策略变更记录不完整")
	}
	row, err := parseRule(data)
	if err != nil {
		return err
	}
	body, tracked := w.pending[row.Rule]
	if !tracked {
		return nil
	}
	if action != unix.RTM_NEWRULE || body != nil || row.protocol != ruleowner.Protocol() {
		return fmt.Errorf("%w：优先级 %d 的策略已替换或来源不符", ErrConflict, row.Priority)
	}
	w.pending[row.Rule] = row.body
	return nil
}

func (w *policyWatch) drain() error {
	if w.fd < 0 {
		return errors.New("本次 Linux 策略跟踪已失效")
	}
	var buf [32768]byte
	for i := 0; i < 4096; i++ {
		n, _, flags, from, err := unix.Recvmsg(w.fd, buf[:], nil, unix.MSG_DONTWAIT)
		if errors.Is(err, unix.EAGAIN) {
			return nil
		}
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return err
		}
		src, ok := from.(*unix.SockaddrNetlink)
		if !ok || src.Pid != 0 || flags&unix.MSG_TRUNC != 0 || n <= 0 {
			return errors.New("无法确认 Linux 策略通知来源和完整性")
		}
		msgs, err := syscall.ParseNetlinkMessage(buf[:n])
		if err != nil {
			return err
		}
		for _, m := range msgs {
			if err := w.observe(m.Header.Type, m.Data); err != nil {
				return err
			}
		}
	}
	return errors.New("Linux 策略通知过多，无法确认连续性")
}

func (w *policyWatch) check(j record, s Snapshot) error {
	if s.Platform != "linux" || !s.CanConfigure || j.Observed == nil {
		return ErrUnverified
	}
	for _, dev := range s.Interfaces {
		if dev.Index == j.Observed.Index || dev.Name == j.Observed.Device {
			return fmt.Errorf("%w：原 TUN 接口仍在或已复用", ErrConflict)
		}
	}
	// The entire verified group must still be present and otherwise
	// unchanged. A partial group is only valid after our own delete ACKs.
	seen := make(map[Rule]bool, len(w.pending))
	for _, rule := range s.Rules {
		if !j.Plan.touches(rule) {
			continue
		}
		if _, ok := w.pending[rule]; !ok || seen[rule] {
			return fmt.Errorf("%w：优先级 %d 的策略与本次记录不符", ErrConflict, rule.Priority)
		}
		seen[rule] = true
	}
	if len(seen) != len(w.pending) {
		return errors.New("原 Linux 策略组不完整")
	}
	s.Rules = nil // All rules relevant to inspectRules were checked above.
	before, _, err := s.inspect(j.Plan, j.Targets, false)
	if err != nil {
		return err
	}
	if !sameRows(j.Before, before) {
		return errors.New("原默认路由尚未恢复")
	}
	return nil
}

func (w *policyWatch) release(ctx context.Context, g *Guard, j record, s Snapshot) (Snapshot, error) {
	if w.pending == nil {
		w.pending = make(map[Rule][]byte, len(j.Observed.Rules))
		for _, r := range j.Observed.Rules {
			w.pending[r] = nil
		}
		if len(w.pending) != len(j.Observed.Rules) {
			w.close()
			return s, ErrConflict
		}
	}
	for _, rule := range j.Observed.Rules {
		if _, pending := w.pending[rule]; !pending {
			continue
		}
		if err := w.check(j, s); err != nil {
			return s, err
		}
		if err := j.unchanged(g.path); err != nil {
			return s, err
		}
		if err := w.drain(); err != nil {
			w.close()
			return s, err
		}
		for _, raw := range w.pending {
			if raw == nil {
				w.close()
				return s, errors.New("未能确认本次内核添加了全部残留策略")
			}
		}
		// A delete is built solely from the witnessed kernel event, never
		// from a priority or a journal. Include action, protocol and selectors.
		_, err := policyRequest(ctx, netlink.Message{
			Header: netlink.Header{Type: unix.RTM_DELRULE, Flags: netlink.Request | netlink.Acknowledge},
			Data:   w.pending[rule],
		})
		if err != nil {
			return s, fmt.Errorf("释放本次 Linux 策略失败：%w", err)
		}
		delete(w.pending, rule)
		s, err = g.snapshot(ctx)
		if err != nil {
			return s, err
		}
	}
	return s, nil
}
