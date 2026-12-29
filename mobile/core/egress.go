package core

import (
	"net"
	"net/netip"
	"strconv"
	"sync/atomic"
	"syscall"

	"github.com/metacubex/mihomo/component/dialer"
	"github.com/metacubex/mihomo/component/loopback"
)

type socketGuard struct {
	port    int
	blocked *atomic.Uint64
	protect func(int) bool
}

var egress atomic.Pointer[socketGuard]

func init() {
	// The upstream variable itself is not atomic. Keep the hook installed
	// throughout the process lifetime, including after service revocation.
	dialer.DefaultSocketHook = protectSocket
}

func protectSocket(_ string, address string, c syscall.RawConn) error {
	g := egress.Load()
	if g == nil {
		return loopback.ErrReject
	}
	deny := func() error { g.blocked.Add(1); return loopback.ErrReject }
	if host, port, err := net.SplitHostPort(address); err == nil {
		ip, _ := netip.ParseAddr(host)
		if tunnelNetwork.Contains(ip.Unmap()) ||
			(g.port != 0 && ip.IsLoopback() && port == strconv.Itoa(g.port)) {
			return deny()
		}
	}
	if g.protect != nil {
		protected := false
		if err := c.Control(func(fd uintptr) { protected = g.protect(int(fd)) }); err != nil || !protected {
			return deny()
		}
	}
	if egress.Load() != g {
		return deny()
	}
	return nil
}
