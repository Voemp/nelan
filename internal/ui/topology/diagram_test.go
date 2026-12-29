package topology

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func findNode(t *testing.T, d diagram, role string) node {
	t.Helper()
	for _, n := range d.nodes {
		if n.id.role == role {
			return n
		}
	}
	t.Fatalf("missing %q node in %+v", role, d.nodes)
	return node{}
}

func TestDiagramFitsAndKeepsDistinctKeys(t *testing.T) {
	paths := fixturePaths()
	for _, size := range []ui.Size{{Width: 600, Height: 140}, {Width: 928, Height: 245}, {Width: 1200, Height: 575}} {
		for _, p := range paths {
			for _, view := range []string{ViewSimple, ViewDetail, ViewProtocol, ViewReturn} {
				d := layout(paths, p, view, size)
				if len(d.nodes) < 4 {
					t.Fatalf("%s unexpectedly empty", view)
				}
				for i, n := range d.nodes {
					r := n.box
					if r.X < 0 || r.Y < 0 || r.X+r.W > size.Width || r.Y+r.H > size.Height || r.W < 75 || r.H < 32 {
						t.Errorf("out-of-bounds or too small at %+v: %+v", size, n)
					}
					for _, o := range d.nodes[:i] {
						if n.id == o.id || !r.Intersect(o.box).Empty() {
							t.Errorf("collision in %s at %+v: %+v vs %+v", view, size, n, o)
						}
					}
					if view != ViewSimple || p.Historical {
						if n.id.path != p.ID {
							t.Errorf("mixed records in %s: %+v vs %+v", view, n, p)
						}
					}
				}
				for _, w := range d.wires {
					if w.from == w.to || w.from < 0 || w.to < 0 || w.from >= len(d.nodes) || w.to >= len(d.nodes) {
						t.Errorf("invalid link %+v", w)
					}
				}
			}
		}
	}
}

func TestGroupsPreserveSelectedConnectionAndScope(t *testing.T) {
	var paths []Path
	for i := range 256 {
		n := fmt.Sprint(i)
		paths = append(paths, Path{ID: n, App: "app" + n, Node: "node" + n, Engine: "Mihomo", Version: "v1"})
	}
	for i := range 5 {
		extra := paths[0]
		extra.ID = fmt.Sprintf("isolated-%d", i)
		switch i {
		case 0:
			extra.Historical = true
		case 1:
			extra.Predicted = true
		case 2:
			extra.Engine = "other"
		case 3:
			extra.Version = "v2"
		case 4:
			extra.Executor = "remote"
		}
		paths = append(paths, extra)
	}
	selected := paths[230]
	copyOfSelected := selected
	copyOfSelected.ID = "different"
	paths = append(paths, copyOfSelected)
	for _, source := range []bool{true, false} {
		list := branches(paths, copyOfSelected, source, 3)
		if len(list) != 3 || *list[0].path != copyOfSelected || list[0].count != 2 || list[2].other != 254 || list[2].count != 254 {
			t.Fatalf("unstable or mixed groups: %+v", list)
		}
	}
	if got := selectedPath(paths, "removed"); got.ID != "" {
		t.Fatalf("lost historical ID picked another connection: %+v", got)
	}
	if got := selectedPath(append([]Path{{ID: "history", Historical: true}}, paths...), ""); got.ID != "0" {
		t.Fatalf("live path not preferred: %+v", got)
	}
}

func TestProtocolEvidenceAndReturnBoundaries(t *testing.T) {
	p := fixturePaths()[0]
	build := func(view string) diagram { return layout([]Path{p}, p, view, ui.Size{Width: 950, Height: 300}) }
	for _, tc := range []struct{ protocol, network, role, want string }{
		{"Trojan", "TCP", "type", "TLS 通道"},
		{"socks5", "TCP", "method", "CONNECT"},
		{"SOCKS5", "UDP", "method", "UDP 关联"},
		{"DIRECT", "TCP", "node", "直接出站"},
		{"REJECT-DROP", "TCP", "node", "拒绝请求"},
		{"custom", "UDP", "type", "传输协议"},
		{"", "TCP", "type", "协议未记录"},
	} {
		p.Protocol, p.Network = tc.protocol, tc.network
		d := build(ViewProtocol)
		n := findNode(t, d, tc.role)
		if n.tone != principle || !strings.Contains(join(n.title, n.sub), tc.want) {
			t.Errorf("wrong schematic for %s: %+v", tc.protocol, n)
		}
		for _, w := range d.wires {
			if w.tone == active || w.tone == confirmed {
				t.Fatalf("handshake shown as measured: %+v", w)
			}
			if tc.protocol == "REJECT-DROP" && d.nodes[w.to].id.role == "target" {
				t.Fatalf("rejected path shown as forwarded: %+v", w)
			}
		}
		if tc.protocol == "Trojan" {
			if findNode(t, d, "port").sub != p.ServerPort || findNode(t, d, "target").sub != "TCP · "+p.Port {
				t.Fatal("confused proxy and target ports")
			}
		}
	}
	p.Forwarded = "已转交"
	p.Delivered = "客户端已收"
	d := build(ViewReturn)
	if d.wires[0].tone != unknown || d.wires[1].tone != confirmed || d.wires[2].tone != confirmed {
		t.Fatalf("incorrect return segments: %+v", d.wires)
	}
	p.Forwarded = ""
	d = build(ViewReturn)
	if d.wires[1].tone != unknown || d.wires[2].tone != unknown || findNode(t, d, "delivered").tone != confirmed {
		t.Fatal("missing transfer should remain a gap between independent observations")
	}
	p.Predicted = true
	if !strings.Contains(p.context(ViewSimple), "推演") {
		t.Fatal("prediction needs an explicit label")
	}
	for _, view := range []string{ViewSimple, ViewDetail, ViewReturn} {
		d = build(view)
		for _, n := range d.nodes {
			if n.tone == confirmed || n.tone == active {
				t.Errorf("prediction claimed evidence in %s: %+v", view, n)
			}
		}
	}
	p.Predicted = false
	p.Failure = "超时"
	d = build(ViewDetail)
	if slices.ContainsFunc(d.nodes, func(n node) bool { return n.tone == fault }) {
		t.Fatal("unknown failure attributed to specific stage")
	}
	p.FailedAt = "dns"
	d = build(ViewDetail)
	if findNode(t, d, "dns").tone != fault || findNode(t, d, "target").tone == fault {
		t.Fatal("failure shown at wrong point")
	}
}
