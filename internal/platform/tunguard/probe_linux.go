//go:build linux && !android

package tunguard

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"

	"github.com/sagernet/netlink"
	"golang.org/x/sys/unix"
)

func platformState(ctx context.Context, s *Snapshot) error {
	hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var caps [2]unix.CapUserData
	s.CanConfigure = unix.Capget(&hdr, &caps[0]) == nil &&
		caps[0].Effective&(1<<unix.CAP_NET_ADMIN) != 0 &&
		unix.Access("/dev/net/tun", unix.R_OK|unix.W_OK) == nil
	for i := range s.Interfaces {
		if err := ctx.Err(); err != nil {
			return err
		}
		device := &s.Interfaces[i]
		link, err := netlink.LinkByIndex(device.Index)
		if err != nil {
			return err
		}
		if link.Attrs().Name != device.Name {
			return errors.New("读取时 Linux 网络接口已变化")
		}
		switch link.Type() {
		case "tuntap", "tun", "wireguard", "ipip", "ip6tnl", "gre", "gretap", "sit", "vti", "vti6":
			device.Tunnel = true
		}
	}
	for _, family := range []int{netlink.FAMILY_V4, netlink.FAMILY_V6} {
		if err := ctx.Err(); err != nil {
			return err
		}
		rows, err := netlink.RouteListFiltered(family, &netlink.Route{Table: unix.RT_TABLE_UNSPEC}, netlink.RT_FILTER_TABLE)
		if err != nil {
			return err
		}
		for _, row := range rows {
			r, err := linuxRoute(row, family)
			if err != nil {
				return err
			}
			s.Routes = append(s.Routes, r)
		}
		rules, err := netlink.RuleList(family)
		if err != nil {
			return err
		}
		for _, rule := range rules {
			data, err := json.Marshal(rule)
			if err != nil {
				return err
			}
			digest := sha256.Sum256(data)
			mainBypass := rule.Invert && rule.SuppressPrefixlen == 0 && rule.Dport != nil &&
				rule.Dport.Start == 53 && rule.Dport.End == 53
			// The rule for the TUN's own /30 is installed before the
			// local-output lookup. Seeing only that rule is a partial apply.
			restricted := rule.Dst.IsValid() || rule.Src.IsValid() && !rule.Src.Addr().IsUnspecified() ||
				rule.Invert || rule.Mark != 0 || rule.UIDRange != nil || rule.Dport != nil || rule.Sport != nil
			s.Rules = append(s.Rules, Rule{
				IPv6: family == netlink.FAMILY_V6, Priority: rule.Priority, Table: rule.Table, Goto: rule.Goto,
				Input: rule.IifName, Output: rule.OifName, Signature: hex.EncodeToString(digest[:]),
				MainBypass: mainBypass, Restricted: restricted,
			})
		}
	}
	return nil
}

func linuxRoute(row netlink.Route, family int) (Route, error) {
	addr := netip.IPv4Unspecified()
	if family == netlink.FAMILY_V6 {
		addr = netip.IPv6Unspecified()
	}
	prefix := netip.PrefixFrom(addr, 0)
	if row.Dst != nil {
		p, err := netip.ParsePrefix(row.Dst.String())
		if err != nil || p.Addr().Is4() != addr.Is4() {
			return Route{}, errors.New("无法识别 Linux 路由前缀")
		}
		prefix = p.Masked()
	}
	r := Route{
		Prefix: prefix, Index: row.LinkIndex, Table: row.Table, Metric: uint32(row.Priority), Protocol: int(row.Protocol),
		Special: row.Type != unix.RTN_UNICAST || len(row.MultiPath) > 0 || row.Via != nil || row.Encap != nil || row.Tos != 0,
	}
	if len(row.Gw) > 0 {
		gateway, ok := netip.AddrFromSlice(row.Gw)
		if !ok {
			return Route{}, errors.New("无法识别 Linux 路由网关")
		}
		if !gateway.IsUnspecified() {
			r.Gateway = gateway.Unmap()
		}
	}
	return r, nil
}
