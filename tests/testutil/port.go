package testutil

import (
	"math/rand/v2"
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

// MixedLoopback finds a port for both protocols. On Windows either allocator
// may repeatedly choose a contiguous range reserved by the other protocol.
func MixedLoopback(t *testing.T) *net.TCPAddr {
	t.Helper()
	ip := net.IPv4(127, 0, 0, 1)
	var last error
	for attempt := range 64 {
		port := 0
		if attempt >= 4 {
			// Spread the remaining local binds across unprivileged ports.
			port = 16384 + rand.IntN(65536-16384)
		}
		u, err := net.ListenUDP("udp4", &net.UDPAddr{IP: ip, Port: port})
		if err != nil {
			last = err
			continue
		}
		addr := &net.TCPAddr{IP: ip, Port: u.LocalAddr().(*net.UDPAddr).Port}
		l, err := net.ListenTCP("tcp4", addr)
		_ = u.Close()
		if err == nil {
			_ = l.Close()
			return addr
		}
		last = err
	}
	t.Fatal("no loopback port available to both TCP and UDP:", last)
	return nil
}
