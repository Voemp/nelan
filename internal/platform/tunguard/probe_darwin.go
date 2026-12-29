//go:build darwin && !ios

package tunguard

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"

	"golang.org/x/net/route"
	"golang.org/x/sys/unix"
)

func platformState(ctx context.Context, s *Snapshot) error {
	s.CanConfigure = os.Geteuid() == 0
	for _, family := range []int{unix.AF_INET, unix.AF_INET6} {
		if err := ctx.Err(); err != nil {
			return err
		}
		rib, err := route.FetchRIB(family, route.RIBTypeRoute, 0)
		if err != nil {
			return err
		}
		messages, err := route.ParseRIB(route.RIBTypeRoute, rib)
		if err != nil {
			return err
		}
		for _, message := range messages {
			row, ok := message.(*route.RouteMessage)
			if !ok || row.Flags&unix.RTF_LLINFO != 0 {
				continue
			}
			// Exclude transient host cache entries, retaining explicit routes.
			const cached = unix.RTF_HOST | unix.RTF_WASCLONED
			const protected = unix.RTF_STATIC | unix.RTF_PINNED | unix.RTF_LOCAL | unix.RTF_BROADCAST | unix.RTF_MULTICAST | unix.RTF_REJECT | unix.RTF_BLACKHOLE
			if row.Flags&cached == cached && row.Flags&protected == 0 {
				continue
			}
			r, err := darwinRoute(row)
			if err != nil {
				return err
			}
			s.Routes = append(s.Routes, r)
		}
	}
	return nil
}

func darwinRoute(row *route.RouteMessage) (Route, error) {
	if len(row.Addrs) <= unix.RTAX_NETMASK {
		return Route{}, errors.New("macOS 路由信息不完整")
	}
	dst := darwinIP(row.Addrs[unix.RTAX_DST])
	if !dst.IsValid() {
		return Route{}, errors.New("无法识别 macOS 路由目标")
	}
	bits := dst.BitLen()
	if row.Flags&unix.RTF_HOST == 0 {
		mask := darwinIP(row.Addrs[unix.RTAX_NETMASK])
		length, size := net.IPMask(mask.AsSlice()).Size()
		if size != bits {
			return Route{}, errors.New("无法识别 macOS 路由掩码")
		}
		bits = length
	}
	gw := darwinIP(row.Addrs[unix.RTAX_GATEWAY])
	special := row.Flags&(unix.RTF_REJECT|unix.RTF_BLACKHOLE) != 0 || row.Flags&unix.RTF_GATEWAY != 0 && !gw.IsValid()
	return Route{Prefix: netip.PrefixFrom(dst, bits).Masked(), Index: row.Index, Gateway: gw, Special: special,
		Protocol: row.Flags & (unix.RTF_STATIC | unix.RTF_GATEWAY | unix.RTF_IFSCOPE)}, nil
}

func darwinIP(a route.Addr) netip.Addr {
	switch v := a.(type) {
	case *route.Inet4Addr:
		return netip.AddrFrom4(v.IP)
	case *route.Inet6Addr:
		return netip.AddrFrom16(v.IP)
	}
	return netip.Addr{}
}
