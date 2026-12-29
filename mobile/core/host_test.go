package core

import (
	"encoding/json"
	"io"
	"os"
	"testing"
)

// TestMobilePacketHost is the peer of the root module's mobilecheck test.
// Only the in-memory PacketFlow path is available. TestMain rejects external
// dials, and the app cannot supply a device fd or select a host directory.
func TestMobilePacketHost(t *testing.T) {
	if os.Getenv("NELAN_MOBILE_PACKET_TEST") != "1" {
		t.Skip("run via go test -tags mobilecheck ./internal/mobile")
	}
	home := t.TempDir()
	defer Call(Request{Op: "stop"})
	input, output := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	for {
		var q Request
		if err := input.Decode(&q); err != nil {
			if err == io.EOF {
				return
			}
			t.Fatal("invalid control message")
		}
		q.Home, q.Mode = "", ""
		q.FD = 0
		if q.Op == "start" || q.Op == "recover" {
			q.Home, q.Mode = home, "packet"
		}
		if err := output.Encode(Call(q)); err != nil {
			t.Fatal("cannot return native result")
		}
	}
}
