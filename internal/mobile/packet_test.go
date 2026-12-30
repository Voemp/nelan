//go:build mobilecheck

package mobile

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"golang.org/x/net/proxy"
	"nelan/tests/testutil"
)

// Run the second module in its own process, matching the mobile architecture.
// No JNI, credentials, TUN file descriptor or OS network changes are required.
func TestPhoneWithNativeMihomo(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	name := "packet-test"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	exe := filepath.Join(t.TempDir(), name)
	b := exec.CommandContext(ctx, "go", "test", "-mod=readonly", "-tags", "with_gvisor", "-c", "-o", exe, ".")
	b.Dir = filepath.Join("..", "..", "mobile", "core")
	b.Env = append(os.Environ(), "GOWORK=off", "CGO_ENABLED=0")
	if out, err := b.CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestMobilePacketHost$")
	cmd.Env = append(os.Environ(), "NELAN_MOBILE_PACKET_TEST=1")
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		input.Close()
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	}()
	dec := json.NewDecoder(output)
	send := func(ctx context.Context, raw string) (string, error) {
		if _, err := fmt.Fprintln(input, raw); err != nil {
			return "", err
		}
		var msg json.RawMessage
		if err := dec.Decode(&msg); err != nil {
			return "", err
		}
		return string(msg), ctx.Err()
	}
	m := newSession("ios", new(testKeyring), send)
	if err := m.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	addr := testutil.MixedLoopback(t)
	raw := fmt.Sprintf("mixed-port: %d\r\nipv6: false\r\n", addr.Port) + sampleYAML
	p := review(t, m, raw)
	if err := m.commit(ctx, p, connect, scope{Mode: "packet"}); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(20 * time.Second))
		_, _ = io.Copy(c, c)
	}()
	dialer, err := proxy.SOCKS5("tcp4", addr.String(), nil, &net.Dialer{Timeout: 4 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := dialer.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(4 * time.Second))
	if _, err = conn.Write([]byte("mobile")); err != nil {
		t.Fatal(err)
	}
	answer := make([]byte, 6)
	if _, err = io.ReadFull(conn, answer); err != nil || string(answer) != "mobile" {
		t.Fatal(err)
	}
	if err = m.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	s := m.snapshot()
	if len(s.Records) != 1 || s.Records[0].Target() != l.Addr().String() || s.Records[0].Version != p.Next.Version || s.Records[0].Group() != "线路" || s.Hits[p.Next.Rules[0].Line] == 0 {
		t.Fatalf("missing tracker %d, hits=%v", len(s.Records), s.Hits)
	}
	action := change{base: p.Next.Version, selectionID: s.Live.SelectionID, group: "线路", from: "DIRECT", to: "REJECT"}
	undo, err := m.selectNode(ctx, action)
	if err != nil || !undo.current(m.snapshot()) || undo.selectionID == action.selectionID {
		t.Fatalf("unconfirmed change: %v", err)
	}
	if _, err = m.selectNode(ctx, undo); err != nil {
		t.Fatal(err)
	}
	if _, err = m.selectNode(ctx, action); err == nil || m.snapshot().Choices["线路"] != "DIRECT" {
		t.Fatal("replayed an old action after undo")
	}
	if err = m.commit(ctx, review(t, m, raw+"# updated\n"), reload, scope{}); err != nil {
		t.Fatal(err)
	}
	if err = m.stop(ctx, false); err != nil || m.localBusy() {
		t.Fatal("stop", err)
	}
}
