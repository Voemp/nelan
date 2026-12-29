package tunguard

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"runtime"
	"strconv"
)

// The default adapter assumes the child inherits the current execution
// context. A separately managed helper must supply a Probe of its own.
func nativeProbe(ctx context.Context) (Snapshot, error) {
	s := Snapshot{Platform: runtime.GOOS}
	s.ForceIPv6, _ = strconv.ParseBool(os.Getenv("SKIP_SYSTEM_IPV6_CHECK"))
	interfaces, err := net.Interfaces()
	if err != nil {
		return s, err
	}
	for _, iface := range interfaces {
		if err := ctx.Err(); err != nil {
			return s, err
		}
		addrs, err := iface.Addrs()
		if err != nil {
			return s, err
		}
		dev := Interface{
			Name: iface.Name, Index: iface.Index, Up: iface.Flags&net.FlagUp != 0,
			Tunnel: iface.Flags&net.FlagPointToPoint != 0,
		}
		for _, a := range addrs {
			prefix, err := netip.ParsePrefix(a.String())
			if err != nil {
				return s, fmt.Errorf("无法识别接口 %q 的地址", iface.Name)
			}
			dev.Addresses = append(dev.Addresses, prefix)
		}
		s.Interfaces = append(s.Interfaces, dev)
	}
	if err := platformState(ctx, &s); err != nil {
		return s, err
	}
	return s, ctx.Err()
}
