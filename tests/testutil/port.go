package testutil

import (
	"net"
	"testing"
)

func ReserveFreeLoopbackPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

// MixedLoopback finds a port for both protocols. Windows can reserve a range
// independently for UDP, so asking only the TCP allocator is insufficient.
func MixedLoopback(t *testing.T) *net.TCPAddr {
	t.Helper()
	for range 128 {
		u, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		addr := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: u.LocalAddr().(*net.UDPAddr).Port}
		l, err := net.ListenTCP("tcp4", addr)
		_ = u.Close()
		if err == nil {
			_ = l.Close()
			return addr
		}
	}
	t.Fatal("no loopback port available to both TCP and UDP")
	return nil
}
