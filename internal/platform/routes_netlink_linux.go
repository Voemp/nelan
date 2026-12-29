//go:build linux && !android

package platform

import (
	"fmt"
	"net"
	"net/netip"
	"reflect"

	"github.com/sagernet/netlink"
	"golang.org/x/sys/unix"
)

func RoutesSupported() bool { return true }

func newRoutesBackend() (routesBackend, error) {
	return &linuxRoutes{
		index: func(name string) (int, error) {
			iface, err := net.InterfaceByName(name)
			if err != nil {
				return 0, err
			}
			return iface.Index, nil
		},
		list: listLinuxRoutes,
		// RouteAdd uses NLM_F_CREATE | NLM_F_EXCL, never replace.
		add:   func(row linuxRouteRow) error { return netlink.RouteAdd(kernelRoute(row)) },
		del:   func(row linuxRouteRow) error { return netlink.RouteDel(kernelRoute(row)) },
		owned: make(map[Route]linuxRouteRow),
	}, nil
}

func linuxDestination(p netip.Prefix) *net.IPNet {
	return &net.IPNet{IP: p.Addr().AsSlice(), Mask: net.CIDRMask(p.Bits(), 32)}
}

func kernelRoute(row linuxRouteRow) *netlink.Route {
	return &netlink.Route{
		Family: unix.AF_INET, Table: unix.RT_TABLE_MAIN, Protocol: unix.RTPROT_STATIC,
		Type: unix.RTN_UNICAST, Scope: netlink.SCOPE_LINK,
		LinkIndex: row.index, Dst: linuxDestination(row.Prefix), Priority: row.metric,
	}
}

func listLinuxRoutes(prefix netip.Prefix) ([]linuxRouteRow, error) {
	// An UNSPEC table with RT_FILTER_TABLE includes policy tables and local
	// routes. Checking only the main table would miss conflicts.
	filter := &netlink.Route{Table: unix.RT_TABLE_UNSPEC, Dst: linuxDestination(prefix)}
	rows, err := netlink.RouteListFiltered(netlink.FAMILY_V4, filter, netlink.RT_FILTER_TABLE|netlink.RT_FILTER_DST)
	if err != nil {
		return nil, err
	}
	var found []linuxRouteRow
	for _, row := range rows {
		if row.LinkIndex <= 0 || len(row.MultiPath) > 0 || row.Via != nil || row.Encap != nil || row.NewDst != nil {
			return nil, fmt.Errorf("%s 存在特殊路由，无法确认下一跳，已保留原路由", prefix)
		}
		iface, err := net.InterfaceByIndex(row.LinkIndex)
		if err != nil {
			return nil, err
		}
		r := linuxRouteRow{Route: Route{Prefix: prefix, Interface: iface.Name}, index: row.LinkIndex, metric: row.Priority}
		if len(row.Gw) > 0 {
			gateway, ok := netip.AddrFromSlice(row.Gw)
			if !ok || !gateway.Unmap().Is4() {
				return nil, fmt.Errorf("无法识别 %s 的下一跳", prefix)
			}
			r.Gateway = gateway.Unmap()
		}
		r.Scoped = row.Table != unix.RT_TABLE_MAIN || row.Type != unix.RTN_UNICAST || row.Tos != 0 || row.ILinkIndex != 0
		r.plain = reflect.DeepEqual(&row, kernelRoute(r))
		found = append(found, r)
	}
	return found, nil
}
