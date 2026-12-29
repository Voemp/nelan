//go:build linux && !android

package tunguard

import (
	"net"
	"testing"

	"github.com/sagernet/netlink"
	"golang.org/x/sys/unix"
)

func TestNetlinkRouteConversion(t *testing.T) {
	entry := netlink.Route{LinkIndex: 20, Table: 2022, Type: unix.RTN_UNICAST, Gw: net.ParseIP("198.18.0.2")}
	r, err := linuxRoute(entry, netlink.FAMILY_V4)
	if err != nil || r.Special || r.Gateway.String() != "198.18.0.2" || r.Prefix.String() != "0.0.0.0/0" || r.Table != 2022 || r.Index != 20 {
		t.Fatalf("IPv4: %+v %v", r, err)
	}
	entry.Type = unix.RTN_BLACKHOLE
	entry.Gw = nil
	_, entry.Dst, err = net.ParseCIDR("2001:db8::/32")
	if err != nil {
		t.Fatal(err)
	}
	r, err = linuxRoute(entry, netlink.FAMILY_V6)
	if err != nil || !r.Special || r.Prefix.String() != "2001:db8::/32" || r.Gateway.IsValid() {
		t.Fatalf("IPv6: %+v %v", r, err)
	}
	if _, err := linuxRoute(entry, netlink.FAMILY_V4); err == nil {
		t.Fatal("accepted mixed address families")
	}
}
