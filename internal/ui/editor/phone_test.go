package editor

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/ui/kit"
)

func TestPhoneEditorWithKeyboard(t *testing.T) {
	var model *Model
	var got string
	tt := ui.NewTesterWith(func() {
		ui.Current().SetTheme(kit.LightTheme())
		model = New(Options{Phone: true, Current: func() string { return sample }, Preview: func(raw string) { got = raw }})
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(0, 8)).Children(model.Expanded)
	}, 320, 262, ui.TesterOptions{})
	defer tt.Close()
	defer assertCleanUI(t, tt)
	tt.SetInsets(0, 0, 0, 0)
	tt.Advance(time.Second)
	if model.Focused() {
		t.Fatal("opening a file should not summon the software keyboard")
	}
	tap := func(name string) {
		t.Helper()
		el, ok := tt.AccessByRole(ui.RoleButton, name)
		if !ok || el.Offscreen || el.Disabled || el.Bounds.H < 39 || el.Bounds.W < 38 {
			t.Fatalf("missing or undersized control %q %+v", name, el)
		}
		tt.FingerDown(el.Bounds.Center())
		tt.FingerUp(el.Bounds.Center())
		tt.Advance(200 * time.Millisecond)
	}
	model.SetText(sample + "# draft\n")
	tt.Advance(time.Second)
	tap("撤销")
	if model.Text() != sample {
		t.Fatal("undo lost source")
	}
	tap("重做")
	tap("查找配置")
	tap("下一个匹配")
	tap("上一个匹配")
	tap("关闭查找")
	tap("预览")
	if got != sample+"# draft\n" {
		t.Fatal("wrong preview")
	}
	if h := model.view.Bounds().H; h < 124 {
		t.Fatalf("editor height %v", h)
	}
}
