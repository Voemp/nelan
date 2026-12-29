package tunguard

import (
	"net/netip"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestWindowsIPHelperRowConversion(t *testing.T) {
	for _, tc := range []struct{ prefix, gateway string }{
		{"0.0.0.0/0", "198.18.0.2"}, {"::/0", "fdfe:dcba:9876::2"},
		{"198.18.0.0/30", "0.0.0.0"}, {"fe80::/64", "::"},
	} {
		dst := netip.MustParsePrefix(tc.prefix)
		gw := netip.MustParseAddr(tc.gateway)
		row := windows.MibIpForwardRow2{InterfaceIndex: 17, InterfaceLuid: 42, Metric: 11, Protocol: windows.MIB_IPPROTO_NETMGMT}
		row.DestinationPrefix.PrefixLength = uint8(dst.Bits())
		put := func(a *windows.RawSockaddrInet, ip netip.Addr) {
			if ip.Is4() {
				*(*windows.RawSockaddrInet4)(unsafe.Pointer(a)) = windows.RawSockaddrInet4{Family: windows.AF_INET, Addr: ip.As4()}
			} else {
				*(*windows.RawSockaddrInet6)(unsafe.Pointer(a)) = windows.RawSockaddrInet6{Family: windows.AF_INET6, Addr: ip.As16()}
			}
		}
		put(&row.DestinationPrefix.Prefix, dst.Addr())
		put(&row.NextHop, gw)
		if gw.IsUnspecified() {
			gw = netip.Addr{}
		}
		got, err := windowsRoute(row)
		if err != nil || got.Prefix != dst || got.Gateway != gw || got.Index != 17 || got.Identity != 42 || got.Metric != 11 || got.Protocol != windows.MIB_IPPROTO_NETMGMT {
			t.Fatalf("%+v: %+v %v", tc, got, err)
		}
		row.DestinationPrefix.PrefixLength = 129
		if _, err := windowsRoute(row); err == nil {
			t.Fatal("accepted invalid mask")
		}
	}
	if _, err := windowsRoute(windows.MibIpForwardRow2{}); err == nil {
		t.Fatal("accepted missing address family")
	}
}
