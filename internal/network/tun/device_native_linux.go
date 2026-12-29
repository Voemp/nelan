//go:build linux && !android

package tun

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"

	"github.com/sagernet/netlink"
	"github.com/sagernet/sing-tun"
	"golang.org/x/sys/unix"
)

func openDevice(ctx context.Context, name string) (tun.Tun, error) {
	rows, err := netlink.RouteListFiltered(netlink.FAMILY_V4, &netlink.Route{Table: unix.RT_TABLE_UNSPEC}, netlink.RT_FILTER_TABLE)
	if err != nil {
		return nil, fmt.Errorf("读取 Linux 路由表失败：%w", err)
	}
	var prefixes []netip.Prefix
	for _, row := range rows {
		if row.Dst == nil {
			continue
		} // default route
		p, err := netip.ParsePrefix(row.Dst.String())
		if err != nil {
			return nil, fmt.Errorf("读取 Linux 路由前缀失败：%w", err)
		}
		prefixes = append(prefixes, p)
	}
	return openLinuxDevice(ctx, name, prefixes, createLinuxTUN, configureLinuxTUN)
}

func createLinuxTUN(opts tun.Options) (tun.Tun, error) {
	req, err := unix.NewIfreq(opts.Name)
	if err != nil {
		return nil, err
	}
	req.SetUint16(unix.IFF_TUN | unix.IFF_NO_PI | unix.IFF_TUN_EXCL)
	fd, err := unix.Open("/dev/net/tun", unix.O_RDWR|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("无法打开 /dev/net/tun：%w", err)
	}
	if fd == 0 {
		// sing-tun reserves zero for creating a device itself.
		fd, err = unix.FcntlInt(0, unix.F_DUPFD_CLOEXEC, 3)
		unix.Close(0)
		if err != nil {
			return nil, err
		}
	}
	if err = unix.IoctlIfreq(fd, unix.TUNSETIFF, req); err != nil {
		unix.Close(fd)
		if errors.Is(err, unix.EBUSY) {
			return nil, fmt.Errorf("TUN 接口 %s 已被占用，未接管：%w", opts.Name, err)
		}
		return nil, fmt.Errorf("创建 Linux TUN 接口失败：%w", err)
	}
	opts.FileDescriptor = fd
	raw, err := tun.New(opts)
	if err != nil {
		unix.Close(fd)
	}
	return raw, err
}

func configureLinuxTUN(device tun.Tun, opts tun.Options) error {
	link, err := netlink.LinkByName(opts.Name)
	if err != nil {
		return err
	}
	name, err := device.Name()
	if err != nil {
		return err
	}
	if name != opts.Name || link.Attrs().Index <= 0 || link.Attrs().Name != name {
		return errors.New("Linux TUN 设备身份已变化，未配置接口")
	}
	if err := netlink.LinkSetMTU(link, int(opts.MTU)); err != nil {
		return fmt.Errorf("设置 TUN MTU 失败：%w", err)
	}
	p := opts.Inet4Address[0]
	// The address belongs to this descriptor. No implicit main-table
	// prefix route, global DNS, sysctl or policy rule changes.
	addr := netlink.Addr{IPNet: &net.IPNet{IP: p.Addr().AsSlice(), Mask: net.CIDRMask(p.Bits(), 32)}, Flags: unix.IFA_F_NOPREFIXROUTE}
	if err := netlink.AddrAdd(link, &addr); err != nil {
		return fmt.Errorf("配置 TUN 地址失败：%w", err)
	}
	if err := netlink.LinkSetUp(link); err != nil {
		return fmt.Errorf("启用 TUN 接口失败：%w", err)
	}
	observed, err := net.InterfaceByIndex(link.Attrs().Index)
	if err != nil {
		return err
	}
	if observed.Name != name || observed.Flags&net.FlagUp == 0 || observed.MTU != int(opts.MTU) {
		return errors.New("Linux TUN 接口启用后校验失败")
	}
	addresses, err := netlink.AddrList(link, netlink.FAMILY_V4)
	if err != nil {
		return err
	}
	if len(addresses) != 1 || addresses[0].IPNet.String() != p.String() || addresses[0].Flags&unix.IFA_F_NOPREFIXROUTE == 0 {
		return errors.New("Linux TUN 地址或自动路由状态校验失败")
	}
	return nil
}
