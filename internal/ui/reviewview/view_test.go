package reviewview

import (
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/ui/kit"
)

func assertCleanReactiveGraph(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if got := tt.Untracked(); len(got) != 0 {
		t.Errorf("untracked reads %v", got)
	}
	if got := tt.StaticEffects(); len(got) != 0 {
		t.Errorf("static effects %v", got)
	}
	if got := tt.OwnedWrites(); len(got) != 0 {
		t.Errorf("owned writes %v", got)
	}
}

func tester(t *testing.T, w, h float32, dark bool, render func()) *ui.Tester {
	t.Helper()
	tt := ui.NewTesterWith(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12), s.Background(kit.Tokens.CardBg)).Children(render)
	}, w, h, ui.TesterOptions{Dark: dark})
	t.Cleanup(func() {
		assertCleanReactiveGraph(t, tt)
		tt.Close()
	})
	tt.Advance(300 * time.Millisecond)
	return tt
}

func shown(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !tt.HasText(label) {
		if time.Now().After(deadline) {
			t.Fatalf("missing %q, got %q", label, tt.Texts())
		}
		runtime.Gosched()
		tt.Advance(16 * time.Millisecond)
	}
	tt.Advance(300 * time.Millisecond)
}

func click(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	tt.Advance(300 * time.Millisecond)
}

func focus(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Focus(label); err != nil {
		t.Fatal(err)
	}
}

func inside(t *testing.T, tt *ui.Tester, w, h float32, names ...string) {
	t.Helper()
	for _, name := range names {
		r, ok := tt.Find(name)
		if !ok || r.W <= 0 || r.H <= 0 || r.X < 0 || r.Y < 0 || r.X+r.W > w+1 || r.Y+r.H > h+1 {
			t.Errorf("%q out of bounds %+v", name, r)
		}
	}
}

func screenshot(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	img := tt.Image()
	if img == nil || img.Bounds().Empty() {
		t.Fatal("empty render")
	}
	dir := os.Getenv("NELAN_SCREENSHOT_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, "review-"+name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}
