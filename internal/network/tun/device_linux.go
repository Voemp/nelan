//go:build linux && !android

package tun

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"

	"github.com/sagernet/sing-tun"
)

// The Linux sing-tun Start/Close paths can manage policy rules even with
// auto_route off. Use its external configuration mode and keep ownership
// tied to an exclusive, nonpersistent descriptor.
func openLinuxDevice(ctx context.Context, name string, routes []netip.Prefix,
	create func(tun.Options) (tun.Tun, error), configure func(tun.Tun, tun.Options) error) (tun.Tun, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for _, p := range routes {
		if !p.IsValid() {
			return nil, errors.New("无法确认 Linux TUN 网段是否可用")
		}
		if p.Bits() > 0 && p.Overlaps(interfacePrefix) {
			return nil, fmt.Errorf("现有路由 %s 与 TUN 网段重叠：%w", p, os.ErrExist)
		}
	}
	opts := deviceOptions(name)
	opts.EXP_ExternalConfiguration = true
	raw, err := create(opts)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err == nil {
		err = configure(raw, opts)
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return nil, errors.Join(err, raw.Close())
	}
	return raw, nil
}
