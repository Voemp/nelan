package device

import (
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"

	"nelan/internal/mihomo"
)

var trackerID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

// matchSOCKS identifies one live tracker for the actual TCP socket owned by
// this relay. Neither wall clocks, host names alone nor failure logs bind a
// request to a connection. The caller must still own the socket on return.
func matchSOCKS(s mihomo.Snapshot, conn net.Conn, address string) (mihomo.Connection, bool) {
	var zero mihomo.Connection
	if conn == nil {
		return zero, false
	}
	src, srcOK := conn.LocalAddr().(*net.TCPAddr)
	in, inOK := conn.RemoteAddr().(*net.TCPAddr)
	if !srcOK || !inOK || src == nil || in == nil || !src.IP.IsLoopback() || !in.IP.IsLoopback() ||
		src.Zone != "" || in.Zone != "" || src.Port <= 0 || src.Port > 65535 || in.Port <= 0 || in.Port > 65535 {
		return zero, false
	}
	target, err := canonicalTarget(address)
	if err != nil {
		return zero, false
	}
	host, port, _ := net.SplitHostPort(target)
	ip, _ := netip.ParseAddr(host)
	sameEndpoint := func(a *net.TCPAddr, ip, port string) bool {
		addr, err := netip.ParseAddr(ip)
		return err == nil && addr.Zone() == "" && a.AddrPort().Addr().Unmap() == addr.Unmap() && strconv.Itoa(a.Port) == port
	}
	var hit mihomo.Connection
	for _, c := range s.Connections {
		m := c.Metadata
		if !strings.EqualFold(m.Network, "tcp") || !sameEndpoint(src, m.SourceIP, m.SourcePort) ||
			!sameEndpoint(in, m.InboundIP, m.InboundPort) {
			continue
		}
		if hit.ID != "" || !strings.EqualFold(m.Type, "socks5") || m.DestinationPort != port || !trackerID.MatchString(c.ID) {
			return zero, false
		}
		if ip.IsValid() {
			dst, err := netip.ParseAddr(m.DestinationIP)
			if err != nil || dst.Unmap() != ip || m.Host != "" && m.Host != host {
				return zero, false
			}
		} else if !strings.EqualFold(strings.TrimSuffix(m.Host, "."), host) {
			return zero, false
		}
		hit = c
	}
	if hit.ID == "" {
		return zero, false
	}
	count := 0
	for _, c := range s.Connections {
		if c.ID == hit.ID {
			count++
		}
	}
	if count != 1 {
		return zero, false
	}
	return hit, true
}
