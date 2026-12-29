package mihomo

import (
	"net"
	"strconv"
	"strings"
)

// MatchSOCKS is only for a fresh snapshot taken while conn is open. A target,
// time window or PID alone is not a correlation key. A SOCKS5 TCP connection
// carries exactly one request and owns both endpoints until it closes.
func MatchSOCKS(s Snapshot, conn net.Conn, address string) (Connection, bool) {
	var zero Connection
	if conn == nil {
		return zero, false
	}
	from, a := conn.LocalAddr().(*net.TCPAddr)
	to, b := conn.RemoteAddr().(*net.TCPAddr)
	host, port, err := net.SplitHostPort(address)
	if !a || !b || from == nil || to == nil || !from.IP.IsLoopback() || !to.IP.IsLoopback() ||
		from.Zone != "" || to.Zone != "" || from.Port <= 0 || from.Port > 65535 || to.Port <= 0 || to.Port > 65535 || err != nil || port == "" || host == "" {
		return zero, false
	}
	var result Connection
	for _, x := range s.Connections {
		m := x.Metadata
		if !strings.EqualFold(m.Network, "tcp") ||
			m.SourcePort != strconv.Itoa(from.Port) || !from.IP.Equal(net.ParseIP(m.SourceIP)) ||
			m.InboundPort != strconv.Itoa(to.Port) || !to.IP.Equal(net.ParseIP(m.InboundIP)) {
			continue
		}
		if !connectionID.MatchString(x.ID) || result.ID != "" || m.DestinationPort != port || !strings.EqualFold(m.Type, "socks5") {
			return zero, false
		}
		if ip := net.ParseIP(host); ip != nil {
			if !ip.Equal(net.ParseIP(m.DestinationIP)) || (m.Host != "" && !ip.Equal(net.ParseIP(m.Host))) {
				return zero, false
			}
		} else if !strings.EqualFold(strings.TrimSuffix(host, "."), strings.TrimSuffix(m.Host, ".")) {
			return zero, false
		}
		result = x
	}
	if result.ID == "" {
		return zero, false
	}
	count := 0
	for _, x := range s.Connections {
		if x.ID == result.ID {
			count++
		}
	}
	if count != 1 {
		return zero, false
	}
	return result, true
}
