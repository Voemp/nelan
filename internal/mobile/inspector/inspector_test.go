package inspector

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/profile"
	"nelan/internal/traffic"
)

const sample = `mode: rule
proxies:
  - {name: 文档节点, type: socks5, server: 192.0.2.1, port: 1080, udp: true}
proxy-groups:
  - {name: 开发, type: select, proxies: [文档节点, DIRECT]}
rules:
  - DOMAIN-SUFFIX,example.org,DIRECT # 全站
  - DOMAIN,docs.example.org,开发 # 文档
  - NETWORK,UDP,REJECT
  - MATCH,DIRECT
`

func document(t *testing.T, raw string) *profile.Document {
	t.Helper()
	d, err := profile.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func records(version string) []traffic.Record {
	at := time.Date(2026, 10, 10, 12, 5, 0, 0, time.Local)
	return []traffic.Record{
		{ID: "first", State: traffic.Active, Device: "手机", App: "阅读", Network: "tcp", Entry: "TUN", Host: "docs.example.org", IP: "192.0.2.2", Port: "443", Version: version,
			Rule: "DomainSuffix", Payload: "example.org", Chain: []string{"DIRECT"}, Started: at, Seen: at.Add(time.Second), FirstReturn: at.Add(3 * time.Second), Up: 234, Down: 8192},
		{ID: "second", State: traffic.Failed, Device: "设备 A", Network: "UDP", Host: "stream.example.net", Port: "53", Entry: "SOCKS5", DialPolicy: "开发",
			Version: "旧版-v8", Rule: "Network", Payload: "udp", Reason: "dns timeout", Started: at.Add(-time.Second)},
		{ID: "third", State: traffic.Ended, Device: "手机", Network: "tcp", Entry: "TUN", Host: "docs.example.org", Port: "443", Rule: "Domain", Payload: "docs.example.org",
			Chain: []string{"文档节点", "开发"}, Version: version, Started: at.Add(-time.Hour), Ended: at},
	}
}

func assertCleanUI(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if got := tt.Untracked(); len(got) != 0 {
		t.Errorf("untracked %v", got)
	}
	if got := tt.StaticEffects(); len(got) != 0 {
		t.Errorf("static effects %v", got)
	}
	if got := tt.OwnedWrites(); len(got) != 0 {
		t.Errorf("owned writes %v", got)
	}
}

func window(t *testing.T, width, height float32, mount func()) *ui.Tester {
	t.Helper()
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(mount)
	}, width, height)
	t.Cleanup(func() { assertCleanUI(t, tt); tt.Close() })
	tt.Advance(250 * time.Millisecond)
	return tt
}

func waitFor(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for !tt.HasText(label) {
		if time.Now().After(deadline) {
			t.Fatalf("waiting for %q in %q", label, tt.Texts())
		}
		runtime.Gosched()
		tt.Advance(16 * time.Millisecond)
	}
	tt.Advance(250 * time.Millisecond)
}

func requireTexts(t *testing.T, tt *ui.Tester, labels ...string) {
	t.Helper()
	for _, label := range labels {
		if !tt.HasText(label) {
			t.Fatalf("missing %q in %q", label, tt.Texts())
		}
	}
}

func tap(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	rect, ok := tt.Find(name)
	if !ok {
		t.Fatalf("cannot tap %q in %q", name, tt.Texts())
	}
	tt.FingerDown(rect.Center())
	tt.FingerUp(rect.Center())
	tt.Advance(280 * time.Millisecond)
}

func click(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	if err := tt.Click(name); err != nil {
		t.Fatal(err)
	}
	tt.Advance(280 * time.Millisecond)
}

func input(t *testing.T, tt *ui.Tester, name, value string) {
	t.Helper()
	if err := tt.Focus(name); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	if value == "" {
		tt.Key(0, ui.KeyBackspace)
	} else {
		tt.Type(value)
	}
	tt.Advance(180 * time.Millisecond)
}

func visible(t *testing.T, tt *ui.Tester, width, height float32, names ...string) {
	t.Helper()
	for _, name := range names {
		r, ok := tt.Find(name)
		if !ok || r.W <= 0 || r.H <= 0 || r.X < 0 || r.Y < 0 || r.X+r.W > width+0.5 || r.Y+r.H > height+0.5 {
			t.Errorf("%q outside %.0f × %.0f at %+v", name, width, height, r)
		}
	}
}

func render(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	img := tt.Image()
	if img == nil || img.Bounds().Empty() {
		t.Fatal("empty render")
	}
	if dir := os.Getenv("NELAN_SCREENSHOT_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, fmt.Sprintf("inspector-%s.png", name)))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
	}
}
