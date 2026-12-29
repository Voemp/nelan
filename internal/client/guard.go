package client

import (
	"context"
	"errors"
	"reflect"
	"time"

	"nelan/internal/platform/tunguard"
	"nelan/internal/profile"
)

type RouteGuard struct{ *tunguard.Guard }

func plan(d *profile.Document) (tunguard.Plan, error) {
	p, err := tunguard.ParsePlan(d.Raw)
	if err != nil {
		return p, err
	}
	if p.Enable != d.Tun {
		return p, errors.New("TUN 字段存在歧义，请检查 YAML")
	}
	return p, nil
}

func (g RouteGuard) Prepare(ctx context.Context, d, previous *profile.Document) error {
	p, err := plan(d)
	if err != nil {
		return err
	}
	if previous != nil && previous.Tun {
		old, err := plan(previous)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(p, old) {
			return errors.New("请先关闭 TUN，待原路由恢复后再更换 TUN 参数")
		}
		return g.Guard.Verify(ctx)
	}
	return g.Guard.Prepare(ctx, p)
}
func (g RouteGuard) Verify(ctx context.Context) error {
	// The API can return before the OS has published the new interface.
	return observeUntil(ctx, g.Guard.Verify, tunguard.ErrUnverified)
}
func (g RouteGuard) Recover(ctx context.Context) error {
	return observeUntil(ctx, g.Guard.Recover, tunguard.ErrPending)
}
func observeUntil(ctx context.Context, fn func(context.Context) error, transient error) error {
	until := time.Now().Add(2 * time.Second)
	for {
		err := fn(ctx)
		if !errors.Is(err, transient) || time.Now().After(until) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}
