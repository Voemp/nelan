package devices

import (
	"fmt"
	"net/netip"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"nelan/internal/device"
)

func TestRevealPeerByIDOnMountAndDuringSearch(t *testing.T) {
	f := fixture()
	f.state.Peers[1].Name = f.state.Peers[0].Name
	for i := 0; i < 60; i++ {
		f.state.Peers = append(f.state.Peers, device.Peer{Node: device.Node{
			ID: fmt.Sprintf("peer-%d", i), Name: fmt.Sprintf("设备 %d", i),
			IP: netip.AddrFrom4([4]byte{127, 0, 0, byte(i + 1)}),
		}})
	}
	request := ui.NewSignal("node-C")
	tt := mount(t, Options{Service: f, Reveal: request}, 1080, 832)
	defer assertCleanReactiveGraph(t, tt)
	check := func(ip string) {
		t.Helper()
		if _, ok := tt.Find("复制组网地址 " + ip); !ok || request.Peek() != "" {
			t.Fatalf("peer %s not revealed: %q", ip, tt.Texts())
		}
	}
	check("100.90.0.52")
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Advance(48 * time.Millisecond)
	if !tt.Focused("搜索设备或 IP") {
		t.Fatal("device search did not receive focus")
	}
	tt.Type("Linux")
	tt.Advance(240 * time.Millisecond)
	check("100.90.0.72")
	// Repeating a consumed request must clear the filter even if the
	// selected ID under that filter did not change.
	request.Set("node-C")
	tt.Advance(240 * time.Millisecond)
	check("100.90.0.52")
	request.Set("peer-59")
	tt.Advance(240 * time.Millisecond)
	check("127.0.0.60")
	if row, ok := tt.Find("选择设备 设备 59"); !ok || row.Y < 0 || row.Y+row.H > 832 {
		t.Fatalf("off-screen peer was not scrolled into view: %+v", row)
	}
	request.Set("missing")
	tt.Advance(240 * time.Millisecond)
	check("127.0.0.60")
	tt.Resize(540, 760)
	tt.Advance(240 * time.Millisecond)
	request.Set("node-B")
	tt.Advance(240 * time.Millisecond)
	check("100.90.0.24")
	if f.checks.Load() != 0 || f.Snapshot().Mode != device.Independent {
		t.Fatal("revealing a peer performed a network operation")
	}
}
