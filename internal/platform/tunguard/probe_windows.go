package tunguard

import (
	"context"
	"errors"
	"net/netip"
	"unsafe"

	"golang.org/x/sys/windows"
)

func platformState(ctx context.Context, s *Snapshot) error {
	s.CanConfigure = windows.GetCurrentProcessToken().IsElevated()
	for i := range s.Interfaces {
		if err := ctx.Err(); err != nil {
			return err
		}
		device := &s.Interfaces[i]
		row := windows.MibIfRow2{InterfaceIndex: uint32(device.Index)}
		if err := windows.GetIfEntry2Ex(windows.MibIfEntryNormalWithoutStatistics, &row); err != nil {
			return err
		}
		device.Identity = row.InterfaceLuid
		const propVirtual = 53 // IF_TYPE_PROP_VIRTUAL (Wintun)
		switch row.Type {
		case propVirtual, windows.IF_TYPE_TUNNEL, windows.IF_TYPE_PPP:
			device.Tunnel = true
		}
	}
	var table *windows.MibIpForwardTable2
	if err := windows.GetIpForwardTable2(windows.AF_UNSPEC, &table); err != nil {
		return err
	}
	defer windows.FreeMibTable(unsafe.Pointer(table))
	for _, row := range table.Rows() {
		r, err := windowsRoute(row)
		if err != nil {
			return err
		}
		s.Routes = append(s.Routes, r)
	}
	return nil
}

func windowsRoute(row windows.MibIpForwardRow2) (Route, error) {
	addr := windowsIP(&row.DestinationPrefix.Prefix)
	p := netip.PrefixFrom(addr, int(row.DestinationPrefix.PrefixLength))
	gw := windowsIP(&row.NextHop)
	if !p.IsValid() || !gw.IsValid() || gw.Is4() != addr.Is4() {
		return Route{}, errors.New("Windows 路由地址族或掩码无效")
	}
	if gw.IsUnspecified() {
		gw = netip.Addr{}
	}
	return Route{Prefix: p.Masked(), Index: int(row.InterfaceIndex), Identity: row.InterfaceLuid, Gateway: gw, Metric: row.Metric,
		Protocol: int(row.Protocol), Special: row.Loopback != 0}, nil
}

func windowsIP(raw *windows.RawSockaddrInet) netip.Addr {
	switch raw.Family {
	case windows.AF_INET:
		return netip.AddrFrom4((*windows.RawSockaddrInet4)(unsafe.Pointer(raw)).Addr)
	case windows.AF_INET6:
		return netip.AddrFrom16((*windows.RawSockaddrInet6)(unsafe.Pointer(raw)).Addr)
	}
	return netip.Addr{}
}
