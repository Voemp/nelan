package mobile

import (
	"context"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"nelan/internal/mobile/peers"
)

type phoneHarness struct {
	*ui.Tester
	t             *testing.T
	v             *phoneView
	app           *phoneApp
	f             *nativeFixture
	width, height float32
	exported      atomic.Bool
}

func assertCleanUI(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if len(tt.Untracked())+len(tt.StaticEffects())+len(tt.OwnedWrites()) > 0 {
		t.Errorf("untracked %v, static %v, owned %v", tt.Untracked(), tt.StaticEffects(), tt.OwnedWrites())
	}
}

func screen(t *testing.T, platform string, w, h float32, dark bool, raw string) *phoneHarness {
	t.Helper()
	m, f, keys := phone(t, platform)
	p := &phoneHarness{t: t, f: f, width: w, height: h}
	tmp, dir := t.TempDir(), t.TempDir()
	p.app = newApp(m, dir, documents{temp: tmp, open: func(mygo.OpenDialogOptions) ([]string, error) {
		path := filepath.Join(tmp, "config.yaml")
		return []string{path}, os.WriteFile(path, []byte(raw), 0600)
	}, save: func(file, name string) (string, error) {
		b, err := os.ReadFile(file)
		if name == "config.yaml" && string(b) == raw {
			p.exported.Store(true)
		}
		return "done", err
	}})
	mesh, err := peers.New(dir, keys, m.localBusy, p.app.notify, p.app.alerts.retireThrough)
	if err != nil {
		t.Fatal(err)
	}
	p.app.mesh = mesh
	m.remote = mesh.Remote
	t.Cleanup(func() { _ = mesh.Close() })
	p.Tester = ui.NewTesterWith(func() { p.v = p.app.mount() }, w, h, ui.TesterOptions{Dark: dark})
	t.Cleanup(p.Close)
	t.Cleanup(func() { assertCleanUI(t, p.Tester) })
	p.SetInsets(0, 0, 0, 0)
	p.Advance(time.Second)
	return p
}

func (p *phoneHarness) wait(ok func() bool) {
	p.t.Helper()
	until := time.Now().Add(6 * time.Second)
	for time.Now().Before(until) {
		p.Advance(16 * time.Millisecond)
		runtime.Gosched()
		if ok() {
			p.Advance(250 * time.Millisecond)
			return
		}
	}
	p.t.Fatalf("timeout on %s: %.500s", p.v.router.Path(), fmt.Sprint(p.Texts()))
}
func (p *phoneHarness) idle() {
	p.t.Helper()
	p.wait(func() bool { return p.v.busy.Peek() == "" })
}
func (p *phoneHarness) at(page string) {
	p.t.Helper()
	p.wait(func() bool { return p.v.busy.Peek() == "" && p.v.router.Path() == "/"+page })
}

func (p *phoneHarness) tap(name string) {
	p.t.Helper()
	p.touch(ui.RoleButton, name)
}
func (p *phoneHarness) touch(role ui.AccessRole, name string) {
	p.t.Helper()
	p.idle()
	for range 7 {
		el, found := p.AccessByRole(role, name)
		if found && !el.Offscreen && el.Bounds.H >= 22 && !el.Disabled {
			at := el.Bounds.Center()
			p.FingerDown(at)
			p.FingerUp(at)
			p.Advance(250 * time.Millisecond)
			p.idle()
			return
		}
		if found && el.Offscreen || found && el.Bounds.H < 22 {
			p.Scroll(ui.Point{X: p.width / 2, Y: p.height / 2}, 0, -140)
			p.Advance(250 * time.Millisecond)
			continue
		}
		p.t.Fatalf("%s on %s: %+v, %.500s", name, p.v.router.Path(), el, fmt.Sprint(p.Texts()))
	}
	p.t.Fatalf("control %q still offscreen", name)
}

func (p *phoneHarness) capture(name string) {
	p.t.Helper()
	p.Advance(300 * time.Millisecond)
	for _, el := range p.AccessAll() {
		r := el.UnclippedBounds
		if el.Role == ui.RoleButton && !el.Offscreen && (r.X < -1 || r.X+r.W > p.width+1) {
			p.t.Errorf("%s: control %q overflows %+v", name, el.Name, r)
		}
	}
	dir := os.Getenv("NELAN_SCREENSHOT_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		p.t.Fatal(err)
	}
	file, err := os.Create(filepath.Join(dir, fmt.Sprintf("phone-%d-%s.png", int(p.width), name)))
	if err != nil {
		p.t.Fatal(err)
	}
	defer file.Close()
	if err = png.Encode(file, p.Image()); err != nil {
		p.t.Fatal(err)
	}
}

func TestPhoneTouchWorkflow(t *testing.T) {
	for _, size := range [][2]float32{{320, 568}, {360, 640}, {390, 820}, {430, 880}} {
		t.Run(fmt.Sprint(size[0]), func(t *testing.T) {
			p := screen(t, "android", size[0], size[1], size[0] == 360 || size[0] == 430, sampleYAML)
			p.at("home")
			p.capture("start")
			p.tap("导入 YAML")
			p.at("review")
			p.capture("review")
			if p.f.count("start") != 0 || p.v.doc.Peek() != nil {
				t.Fatal("implicit approval")
			}
			p.tap("查看原文")
			p.at("original")
			p.capture("original")
			p.tap("返回")
			p.at("review")
			p.tap("仅保存")
			p.at("home")
			if p.f.count("start") != 0 || p.v.edit.Text() != sampleYAML {
				t.Fatal("save changed or started VPN")
			}
			p.tap("连接")
			p.at("authorize")
			p.capture("scope")
			p.tap("确认并连接")
			p.at("home")
			if p.f.count("start") != 1 || !p.v.st.Peek().Live.Running {
				t.Fatal("not started")
			}
			p.Advance(5 * time.Second)
			p.capture("running")
			p.tap("代理")
			p.at("proxies")
			p.capture("proxies")
			p.tap("切换到 REJECT")
			if p.v.st.Peek().Choices["线路"] != "REJECT" {
				t.Fatal("missing choice")
			}
			p.tap("撤销")
			if p.v.st.Peek().Choices["线路"] != "DIRECT" {
				t.Fatal("undo missing")
			}
			for _, d := range nav[2:] {
				p.tap(d.name)
				p.at(d.id)
				p.capture(d.id)
			}
			p.tap("编辑配置")
			p.at("editor")
			p.capture("editor")
			p.tap("导出 YAML")
			p.at("export")
			if p.exported.Load() {
				t.Fatal("export before confirmation")
			}
			p.tap("选择保存位置")
			p.at("editor")
			if !p.exported.Load() {
				t.Fatal("wrong file")
			}
			p.v.edit.SetText(sampleYAML + "# 局部编辑\n")
			p.Advance(250 * time.Millisecond)
			p.tap("预览")
			p.at("review")
			p.tap("确认并重载")
			p.at("home")
			if p.f.count("reload") != 1 || p.v.edit.Dirty() {
				t.Fatal("draft did not follow approved document")
			}
			p.tap("断开连接")
			p.at("home")
			if p.f.count("stop") != 1 || p.v.st.Peek().Live.Running {
				t.Fatal("failed to stop")
			}
			p.tap("版本历史")
			p.at("history")
			p.capture("history")
			p.tap(short(version([]byte(sampleYAML))))
			p.at("review")
			p.tap("仅保存")
			p.at("home")
			if p.v.edit.Text() != sampleYAML {
				t.Fatal("history lost bytes")
			}
		})
	}
}

func TestPhoneThemeFollowsSavedSurfaceOnRemount(t *testing.T) {
	p := screen(t, "android", 360, 640, false, sampleYAML)
	var icons mygo.BarStyle
	p.app.setBars = func(s mygo.BarStyle) { icons = s }
	p.tap("设置")
	p.at("settings")
	for _, step := range []struct {
		label, theme string
		want         mygo.BarStyle
	}{
		{"深色", "dark", mygo.BarStyleLight},
		{"浅色", "light", mygo.BarStyleDark},
		{"跟随系统", "system", mygo.BarStyleAuto},
		{"深色", "dark", mygo.BarStyleLight},
	} {
		p.tap(step.label)
		if icons != step.want || p.v.theme.Peek() != step.theme || p.app.appearance != step.theme {
			t.Fatalf("theme %s: icons %q, view %q, app %q", step.label, icons, p.v.theme.Peek(), p.app.appearance)
		}
	}
	reopened := newApp(p.app.m, p.app.dir, p.app.files)
	if reopened.appearance != "dark" {
		t.Fatalf("saved theme is %q", reopened.appearance)
	}
	icons = ""
	reopened.setBars = p.app.setBars
	tt := ui.NewTester(func() { reopened.mount() }, 360, 640)
	defer tt.Close()
	tt.Advance(200 * time.Millisecond)
	if icons != mygo.BarStyleLight {
		t.Fatalf("dark content restored with %q icons", icons)
	}
	assertCleanUI(t, tt)
}

func TestPhoneReviewRechecksDraftAndRejectsStaleSource(t *testing.T) {
	p := screen(t, "ios", 390, 800, false, sampleYAML)
	p.f.mu.Lock()
	p.f.unavailable = true
	p.f.mu.Unlock()
	p.tap("编辑配置")
	p.v.edit.SetText(sampleYAML)
	p.Advance(250 * time.Millisecond)
	p.tap("预览")
	p.at("review")
	if !p.v.plan.Peek().item.LocalOnly {
		t.Fatal("offline review was misrepresented")
	}
	p.v.edit.SetText(sampleYAML + "# newer")
	p.tap("仅保存")
	if p.v.doc.Peek() != nil || !strings.Contains(p.v.feedback.Peek().Text, "草稿已变化") {
		t.Fatal("accepted stale draft")
	}
	p.tap("返回")
	p.at("editor")
	p.tap("预览")
	p.tap("选择接管范围")
	p.capture("ios")
	p.tap("确认并连接")
	p.at("home")
	if p.v.st.Peek().Live.Mode != "packet" {
		t.Fatal("wrong mode")
	}
	p.tap("设置")
	p.at("settings")
	p.tap("撤销系统授权")
	p.at("revoke")
	if p.f.count("revoke") != 0 {
		t.Fatal("no approval")
	}
	p.tap("断开并撤销授权")
	p.at("home")
	if p.f.count("revoke") != 1 || p.v.st.Peek().Live.Running {
		t.Fatal("revoke failed")
	}
}

func TestPhonePickerNoDNSAndBrokenYAML(t *testing.T) {
	p := screen(t, "android", 360, 680, false, "mode: rule\n")
	p.tap("导入 YAML")
	p.at("review")
	p.tap("添加 DNS 后复核")
	p.at("dns")
	p.v.addDNS("192.0.2.53")
	p.at("review")
	if p.v.doc.Peek() != nil || !mobileDNS(p.v.plan.Peek().item.Next) {
		t.Fatal("wrong DNS stage")
	}
	p.tap("仅保存")
	p.at("home")
	if !strings.Contains(p.v.edit.Text(), "192.0.2.53") {
		t.Fatal("DNS missing")
	}
	broken := screen(t, "android", 320, 568, false, "mode: [bad\n")
	broken.tap("导入 YAML")
	broken.at("repair")
	broken.tap("放入草稿继续编辑")
	broken.at("editor")
	if broken.v.edit.Text() != "mode: [bad\n" || broken.v.doc.Peek() != nil {
		t.Fatal("bad repair draft")
	}
}

func TestPhoneCommandCancellation(t *testing.T) {
	p := screen(t, "android", 360, 640, false, sampleYAML)
	ready := make(chan struct{})
	p.v.run("等待确认", func(ctx context.Context) error { close(ready); <-ctx.Done(); return ctx.Err() }, func() { t.Error("accepted cancelled work") })
	<-ready
	p.Advance(time.Second)
	p.v.router.Push("/settings")
	if p.v.router.Path() != "/home" {
		t.Fatal("navigation escaped blocking command")
	}
	el, ok := p.AccessByRole(ui.RoleButton, "取消")
	if !ok {
		t.Fatal("no cancel")
	}
	p.FingerDown(el.Bounds.Center())
	p.FingerUp(el.Bounds.Center())
	p.idle()
}

func TestPhoneFeedbackKeepsTouchTargetsStationary(t *testing.T) {
	p := screen(t, "android", 320, 568, false, sampleYAML)
	p.tap("导入 YAML")
	p.tap("仅保存")
	p.at("home")
	p.v.say("已保存到本机，尚未连接", false)
	p.capture("saved")
	button, found := p.AccessByRole(ui.RoleButton, "连接")
	if !found || button.Offscreen || button.Disabled {
		t.Fatal("missing connect action")
	}
	center := button.Bounds.Center()
	p.FingerDown(center)
	p.Advance(300 * time.Millisecond) // Let the button's pressed scale settle.
	held, found := p.AccessByRole(ui.RoleButton, "连接")
	if !found || p.v.feedback.Peek().Text == "" {
		t.Fatal("missing feedback before timeout")
	}
	p.Advance(5 * time.Second)
	after, found := p.AccessByRole(ui.RoleButton, "连接")
	if !found || held.Bounds != after.Bounds || p.v.feedback.Peek().Text != "" {
		t.Fatal("touch target moved as the feedback expired", held.Bounds, after.Bounds)
	}
	p.FingerUp(center)
	p.at("authorize")
}
