//go:build darwin && !ios

package tunguard

import (
	"net/netip"
	"testing"

	"golang.org/x/net/route"
	"golang.org/x/sys/unix"
)

func TestDarwinRIBConversion(t *testing.T) {
	row := &route.RouteMessage{Index: 7, Flags: unix.RTF_STATIC | unix.RTF_GATEWAY, Addrs: make([]route.Addr, unix.RTAX_MAX)}
	row.Addrs[unix.RTAX_DST] = &route.Inet4Addr{IP: [4]byte{128}}
	row.Addrs[unix.RTAX_GATEWAY] = &route.Inet4Addr{IP: [4]byte{198, 18, 0, 1}}
	row.Addrs[unix.RTAX_NETMASK] = &route.Inet4Addr{IP: [4]byte{128}}
	r, err := darwinRoute(row)
	if err != nil || r.Special || r.Prefix.String() != "128.0.0.0/1" || r.Index != 7 || r.Gateway.String() != "198.18.0.1" {
		t.Fatalf("%+v %v", r, err)
	}
	row.Addrs[unix.RTAX_DST] = &route.Inet6Addr{IP: [16]byte{128}}
	row.Addrs[unix.RTAX_GATEWAY] = &route.Inet6Addr{IP: netip.MustParseAddr("fdfe:dcba:9876::1").As16()}
	row.Addrs[unix.RTAX_NETMASK] = &route.Inet6Addr{IP: [16]byte{128}}
	r, err = darwinRoute(row)
	if err != nil || r.Special || r.Prefix.String() != "8000::/1" || r.Gateway.String() != "fdfe:dcba:9876::1" {
		t.Fatalf("%+v %v", r, err)
	}
	row.Addrs[unix.RTAX_NETMASK] = &route.Inet6Addr{IP: [16]byte{65}}
	if _, err := darwinRoute(row); err == nil {
		t.Fatal("accepted non-contiguous mask")
	}
}
