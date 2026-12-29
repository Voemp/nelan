//go:build linux && !android

package platform

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/netip"
	"slices"
	"syscall"
)

// A per-install metric distinguishes our exact netlink entry from a later
// replacement. A saved interface name alone cannot prove ownership when a
// device is reused. The kernel drops routes with the nonpersistent TUN when
// its last descriptor closes, even after a process crash.
const linuxMetricBase = 0x4e000000
const linuxMetricCount = 1 << 24

type linuxRouteRow struct {
	Route
	index, metric int
	plain         bool // matches all attributes of a plain on-link route
}

type linuxRoutes struct {
	index    func(string) (int, error)
	list     func(netip.Prefix) ([]linuxRouteRow, error)
	add, del func(linuxRouteRow) error
	owned    map[Route]linuxRouteRow // protected by Routes.mu, only acknowledged adds
}

func (b *linuxRoutes) Lookup(ctx context.Context, prefix netip.Prefix) ([]Route, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rows, err := b.list(prefix)
	if err != nil {
		return nil, err
	}
	found := make([]Route, len(rows))
	for i, row := range rows {
		found[i] = row.Route
	}
	return found, nil
}

func (b *linuxRoutes) Install(ctx context.Context, r Route) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	index, err := b.index(r.Interface)
	if err != nil {
		return err
	}
	rows, err := b.list(r.Prefix)
	if err != nil {
		return err
	}
	if len(rows) > 0 {
		// A retry may follow a successful add whose readback failed.
		if own, ok := b.owned[r]; ok && own.index == index && len(rows) == 1 && rows[0] == own {
			return nil
		}
		return fmt.Errorf("%s 在预检后出现了其他路由，已停止安装", r.Prefix)
	}
	// A previous device may have disappeared before Routes.restore got as
	// far as Remove. Its acknowledgement cannot authorize this new attempt.
	delete(b.owned, r)
	row := linuxRouteRow{Route: r, index: index, metric: linuxMetricBase + rand.IntN(linuxMetricCount), plain: true}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := b.add(row); err != nil {
		return linuxRouteError(err)
	}
	b.owned[r] = row
	rows, err = b.list(r.Prefix)
	if err != nil {
		return err
	}
	if len(rows) != 1 || rows[0] != row {
		return fmt.Errorf("%s 路由写入后校验失败", r.Prefix)
	}
	return ctx.Err()
}

func (b *linuxRoutes) Remove(ctx context.Context, r Route) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	rows, err := b.list(r.Prefix)
	if err != nil {
		return err
	}
	own, confirmed := b.owned[r]
	if !confirmed {
		// Never use a saved name or a metric range as deletion authority.
		// Leave a possibly still-live older session pending until it exits.
		for _, row := range rows {
			if row.Route == r && row.plain && row.metric >= linuxMetricBase && row.metric < linuxMetricBase+linuxMetricCount {
				return fmt.Errorf("%s 的旧 TUN 路由仍在使用，无法确认归属，未删除", r.Prefix)
			}
		}
		return nil
	}
	if slices.Contains(rows, own) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := b.del(own); err != nil && !errors.Is(err, syscall.ESRCH) {
			return linuxRouteError(err)
		}
		after, err := b.list(r.Prefix)
		if err != nil {
			return err
		}
		if slices.Contains(after, own) {
			return fmt.Errorf("%s 路由删除后仍存在", r.Prefix)
		}
	}
	delete(b.owned, r)
	return nil
}

func linuxRouteError(err error) error {
	if errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) {
		return fmt.Errorf("Linux 路由管理需要 CAP_NET_ADMIN 权限：%w", err)
	}
	return err
}
