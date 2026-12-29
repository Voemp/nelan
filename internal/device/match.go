package device

import (
	"net"
	"regexp"

	"nelan/internal/mihomo"
)

var trackerID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

// matchSOCKS identifies one live tracker for the actual TCP socket owned by
// this relay. Neither wall clocks, host names alone nor failure logs bind a
// request to a connection. The caller must still own the socket on return.
func matchSOCKS(s mihomo.Snapshot, conn net.Conn, address string) (mihomo.Connection, bool) {
	target, err := canonicalTarget(address)
	if err != nil {
		return mihomo.Connection{}, false
	}
	return mihomo.MatchSOCKS(s, conn, target)
}
