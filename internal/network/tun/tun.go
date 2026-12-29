// Package tun connects an IPv4 TUN interface to nelan's TCP routing.
package tun

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"runtime"
	"slices"
	"sync"
	"syscall"

	"github.com/sagernet/sing-tun"
	"github.com/sagernet/sing/common/logger"

	"nelan/internal/network"
)

// Dial opens the target connection for a TUN-originated connection. It has the
// same shape as net.Dialer.DialContext, so a session tunnel dialer can be
// passed directly. network is always "tcp" and address is "ip:port".
type Dial func(ctx context.Context, network, address string) (net.Conn, error)

const (
	interfaceName = "nelan"
	mtu           = 1400
)

// ErrPermission reports that the current process lacks OS privileges required
// to configure TUN (Administrator on Windows, root on macOS, CAP_NET_ADMIN on Linux).
var ErrPermission = errors.New("需要管理员权限")

// interfacePrefix reserves addresses for the virtual interface itself.
var interfacePrefix = netip.MustParsePrefix("198.18.0.1/30")

// InterfaceAddress identifies the virtual interface to the gateway dialer.
func InterfaceAddress() netip.Addr { return interfacePrefix.Addr() }

// Tunnel is a running TUN data plane.
type Tunnel struct {
	name   string
	tun    io.ReadWriteCloser
	stack  *packetStack
	cancel context.CancelFunc
	done   chan struct{}

	closeOnce sync.Once
	closeErr  error
}

// Start validates routes, creates the system TUN interface and starts the
// packet stack. Connections to destinations inside routes are passed to dial
// until Close. Cancelling ctx closes the tunnel as well.
//
// Start requires permission to create a virtual interface. The caller installs
// resource routes on InterfaceName and keeps gateway traffic on the physical
// interface.
func Start(ctx context.Context, routes []netip.Prefix, dial Dial) (*Tunnel, error) {
	if !Supported() {
		return nil, errors.New("当前系统或构建不支持 TUN 数据面")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if dial == nil {
		return nil, errors.New("tun: dial is required")
	}
	if err := checkRoutes(routes); err != nil {
		return nil, err
	}
	name := tun.CalculateInterfaceName(interfaceName)
	rawTun, err := openDevice(ctx, name)
	if err != nil {
		return nil, wrapCreateError(name, err)
	}
	if err := clearInterfaceDNS(ctx, name); err != nil {
		return nil, errors.Join(err, rawTun.Close())
	}
	return newTunnel(ctx, newPacketDevice(rawTun), name, interfacePrefix, routes, dial)
}

// The platform package journals and installs all resource routes. Do not let
// sing-tun manage routing rules or DNS on our behalf.
func deviceOptions(name string) tun.Options {
	return tun.Options{
		Name:         name,
		MTU:          mtu,
		Inet4Address: []netip.Prefix{interfacePrefix},
		AutoRoute:    false,
		DNSMode:      tun.DNSModeDisabled,
		Logger:       logger.NOP(),
	}
}

func newTunnel(ctx context.Context, device io.ReadWriteCloser, name string, prefix netip.Prefix, routes []netip.Prefix, dial Dial) (*Tunnel, error) {
	ctx, cancel := context.WithCancel(ctx)
	handler := &connHandler{routes: slices.Clone(routes), interfacePrefix: prefix, dial: dial}
	packets, err := newPacketStack(ctx, cancel, device, handler)
	if err != nil {
		cancel()
		return nil, errors.Join(err, device.Close())
	}
	tunnel := &Tunnel{name: name, tun: device, stack: packets, cancel: cancel, done: make(chan struct{})}
	go func() {
		<-ctx.Done()
		_ = tunnel.Close()
	}()
	return tunnel, nil
}

// InterfaceName is the system interface Start created. The platform layer
// installs the route CIDRs on it.
func (t *Tunnel) InterfaceName() string { return t.name }

// Done closes when the data plane stops, including after a device I/O error.
func (t *Tunnel) Done() <-chan struct{} { return t.done }

// Close stops the data plane and releases the interface. In-flight connections
// are dropped with the tunnel. Close is safe to call more than once; every
// call after the first returns that call's error.
func (t *Tunnel) Close() error {
	t.closeOnce.Do(func() {
		t.cancel()
		t.closeErr = t.tun.Close()
		t.stack.Close()
		close(t.done)
	})
	return t.closeErr
}

// Supported reports whether this platform can run the TUN data plane. It is a
// capability check only: Start still needs the privileges TUN creation
// requires, and the caller must install the routes afterwards. UDP, ICMP
// forwarding and IPv6 are not part of the data plane yet.
func Supported() bool {
	return runtime.GOOS == "darwin" || runtime.GOOS == "windows" || runtime.GOOS == "linux"
}

func wrapCreateError(name string, err error) error {
	if isPermissionError(err) {
		if runtime.GOOS == "windows" {
			return fmt.Errorf("%w才能创建 TUN 网卡 %s，请以管理员身份运行 nelan：%w", ErrPermission, name, err)
		}
		if runtime.GOOS == "linux" {
			return fmt.Errorf("%w才能创建 TUN 网卡 %s，请检查 /dev/net/tun 的访问权限和 CAP_NET_ADMIN：%w", ErrPermission, name, err)
		}
		return fmt.Errorf("%w（root/sudo）才能创建 TUN 网卡 %s：%w", ErrPermission, name, err)
	}
	if isAddressConflictError(err) {
		return fmt.Errorf("TUN 虚拟网卡地址 %s 已被占用（可能与其他代理/VPN 的 TUN 模式冲突），请先关闭冲突的 TUN 后重试：%w", interfacePrefix, err)
	}
	return fmt.Errorf("tun: create interface %s: %w", name, err)
}

func isPermissionError(err error) bool {
	return errors.Is(err, os.ErrPermission) ||
		errors.Is(err, syscall.EPERM) ||
		errors.Is(err, syscall.EACCES)
}

func isAddressConflictError(err error) bool {
	if errors.Is(err, os.ErrExist) || errors.Is(err, syscall.EEXIST) {
		return true
	}
	if runtime.GOOS == "windows" {
		const (
			winErrAlreadyExists       = syscall.Errno(183)
			winErrObjectAlreadyExists = syscall.Errno(5010)
		)
		return errors.Is(err, winErrObjectAlreadyExists) || errors.Is(err, winErrAlreadyExists)
	}
	return false
}

func checkRoutes(routes []netip.Prefix) error {
	if len(routes) == 0 {
		return errors.New("tun: at least one route is required")
	}
	for _, route := range routes {
		if !route.IsValid() || !route.Addr().Is4() {
			return fmt.Errorf("tun: ipv6 route %s: only ipv4 routes are supported", route)
		}
		if route.Overlaps(interfacePrefix) {
			return fmt.Errorf("tun: route %s overlaps the reserved tun subnet %s", route, interfacePrefix)
		}
	}
	return nil
}

// connHandler forwards gVisor TCP connections to their original destinations.
type connHandler struct {
	routes          []netip.Prefix
	interfacePrefix netip.Prefix
	dial            Dial
}

func (h *connHandler) NewConnection(ctx context.Context, conn net.Conn, destination netip.AddrPort) error {
	defer conn.Close()
	if h.interfacePrefix.Contains(destination.Addr()) {
		return fmt.Errorf("tun: destination %s is the tun interface address", destination)
	}
	if !h.routed(destination.Addr()) {
		return fmt.Errorf("tun: destination %s is outside the tun routes", destination)
	}
	target, err := h.dial(ctx, "tcp", destination.String())
	if err != nil {
		return fmt.Errorf("tun: dial %s: %w", destination, err)
	}
	defer target.Close()

	stop := context.AfterFunc(ctx, func() {
		_ = conn.Close()
		_ = target.Close()
	})
	defer stop()
	network.Relay(conn, target)
	return nil
}

func (h *connHandler) routed(addr netip.Addr) bool {
	for _, route := range h.routes {
		if route.Contains(addr) {
			return true
		}
	}
	return false
}
