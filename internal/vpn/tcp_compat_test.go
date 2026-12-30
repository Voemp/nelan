package vpn

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"nelan/internal/network/routing"
)

func TestATrustTCPCompat(t *testing.T) {
	node := startMockTCPTunnelServer(t, func(c net.Conn) {
		var req tcpTunnelAuthRequest
		if err := json.Unmarshal(readTunnelHandshake(t, bufio.NewReader(c)), &req); err != nil {
			t.Error(err)
			return
		}
		if req.AppID != "app-ip" || req.DestAddr != "10.0.0.10:22" {
			t.Error("wrong tunnel resource or destination")
		}
		writeTunnelAuthReply(t, c, `{"code":0}`)
		_, _ = c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 22})
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const dst = "10.0.0.10:22"
	s := newTestTunnelSession(node, false)
	s.resources[0].selector.EnableTCPPrefL3 = true
	if _, err := s.DialContext(ctx, "tcp", dst); err == nil || !strings.Contains(err.Error(), "prefers L3 tunnel") {
		t.Fatalf("default: %v", err)
	}
	s.tcpCompat = true
	disabled := WithDisabledApps(ctx, map[string]bool{"app-ip": true})
	if _, err := s.DialContext(disabled, "tcp", dst); !errors.Is(err, routing.ErrUnmatched) {
		t.Fatalf("disabled: %v", err)
	}
	if _, err := s.DialContext(ctx, "tcp", "192.0.2.1:22"); !errors.Is(err, routing.ErrUnmatched) {
		t.Fatalf("unmatched: %v", err)
	}
	conn, err := s.DialContext(ctx, "tcp", dst)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
}
