package workspace

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/app"
	"nelan/internal/desktop/updater"
	"nelan/internal/network"
	"nelan/internal/network/routing"
	"nelan/internal/network/tun"
	"nelan/internal/store"
	"nelan/internal/ui/kit"
	"nelan/internal/vpn"
)

// assertCleanUI asserts the reactive graph is clean per the MyGo testing
// rules in AGENTS.md: no untracked reads, no static effects, no owned writes.
func assertCleanUI(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if got := tt.Untracked(); len(got) > 0 {
		t.Errorf("unexpected untracked reads: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Errorf("unexpected static effects: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Errorf("unexpected owned writes: %v", got)
	}
}

func newTestWorkspace(st app.State) *workspace {
	w := &workspace{
		activePage:     ui.NewSignal(PageHome),
		state:          ui.NewSignalFunc(st, nil),
		stats:          ui.NewSignal(st.Stats),
		busy:           ui.NewSignal(false),
		proxyBusy:      ui.NewSignal(false),
		tunBusy:        ui.NewSignal(false),
		tunNeedElevate: ui.NewSignal(false),
		tunElevating:   ui.NewSignal(false),
		appsTabID:      ui.NewSignal(""),
		appsSearch:     ui.NewSignal(""),
		appsFilter:     ui.NewSignal("all"),
	}
	if len(st.Profiles) > 0 {
		w.appsTabID.Set(st.Profiles[0].ID)
	}
	return w
}

// cloneState copies the Profiles slice so tests can vary one field without
// mutating the original state value.
func cloneState(st app.State) app.State {
	out := st
	out.Profiles = slices.Clone(st.Profiles)
	return out
}

func rectsOverlapY(a, b ui.Rect) bool {
	return a.Y < b.Y+b.H && b.Y < a.Y+a.H
}

func almostEqual(a, b float32, tol float32) bool {
	d := a - b
	if d < 0 {
		d = -d
	}
	return d <= tol
}

// TestProfileCardAppCountPillOrderedOnFirstRow verifies the "N 个应用" pill
// sits on the card's first row between the connection status badge and the
// autostart badge, keeps the same show/hide condition, and still navigates.
func TestProfileCardAppCountPillOrderedOnFirstRow(t *testing.T) {
	resources := []routing.Resource{
		{AppID: "netdisk", AppName: "网盘", Domain: "pan.example.edu", FirstPort: 443, LastPort: 443, Protocol: "tcp"},
		{AppID: "docs", AppName: "文档", Domain: "docs.example.edu", FirstPort: 443, LastPort: 443, Protocol: "tcp"},
	}
	st := app.State{Profiles: []app.ProfileState{{
		Profile: store.Profile{
			ID:        "p1",
			Name:      "公司内网",
			Gateway:   "https://gw.example.edu:4430",
			Method:    "auth/psw",
			Username:  "wuxj",
			AutoLogin: true,
		},
		Status:    app.Online,
		Resources: resources,
	}}}
	w := newTestWorkspace(st)

	tt := ui.NewTester(func() {
		ui.Current().SetTheme(kit.LightTheme())
		ui.Column().Style(style.Width(style.Fill), style.Padding(16)).Children(func() {
			w.renderProfileCard("p1")
		})
	}, 720, 160)

	titleRect, ok := tt.Find("公司内网")
	if !ok {
		t.Fatalf("missing profile title, texts=%v", tt.Texts())
	}
	statusRect, ok := tt.Find("已连接")
	if !ok {
		t.Fatalf("missing status badge, texts=%v", tt.Texts())
	}
	pillRect, ok := tt.Find("2 个应用")
	if !ok {
		t.Fatalf("missing app-count pill, texts=%v", tt.Texts())
	}
	autoRect, ok := tt.Find("启动自启")
	if !ok {
		t.Fatalf("missing autostart badge, texts=%v", tt.Texts())
	}
	gatewayRect, ok := tt.Find("https://gw.example.edu:4430")
	if !ok {
		t.Fatalf("missing gateway text, texts=%v", tt.Texts())
	}

	// Row 1: title, status badge, pill and autostart badge share one band,
	// ordered left to right: status < pill < autostart.
	for name, r := range map[string]ui.Rect{
		"title": titleRect, "status": statusRect, "pill": pillRect, "autostart": autoRect,
	} {
		if !rectsOverlapY(r, statusRect) {
			t.Fatalf("%s rect %+v not on the status badge row %+v", name, r, statusRect)
		}
	}
	if !(titleRect.X < statusRect.X && statusRect.X < pillRect.X && pillRect.X < autoRect.X) {
		t.Fatalf("row 1 order wrong: title=%+v status=%+v pill=%+v autostart=%+v",
			titleRect, statusRect, pillRect, autoRect)
	}
	// The pill button box (not its inner text) is a 22px pill.
	pillInfo, ok := tt.AccessByRole(ui.RoleButton, "查看 2 个应用")
	if !ok {
		t.Fatalf("missing app-count pill button in accessibility tree")
	}
	if pillInfo.Bounds.H != 22 {
		t.Fatalf("pill height = %v, want 22", pillInfo.Bounds.H)
	}

	// The pill left the gateway row: it must sit above the second row.
	if pillRect.Y >= gatewayRect.Y {
		t.Fatalf("pill %+v still on/below the gateway row %+v", pillRect, gatewayRect)
	}

	// Tree order in Texts(): status label before the pill before autostart.
	texts := tt.Texts()
	iStatus := slices.Index(texts, "已连接")
	iPillLabel := slices.Index(texts, "查看 2 个应用")
	iPill := slices.Index(texts, "2 个应用")
	iAuto := slices.Index(texts, "启动自启")
	if iStatus < 0 || iPillLabel < 0 || iPill < 0 || iAuto < 0 {
		t.Fatalf("missing texts in order check: %v", texts)
	}
	if !(iStatus < iPillLabel && iPillLabel <= iPill && iPill < iAuto) {
		t.Fatalf("texts order wrong: status=%d pillLabel=%d pill=%d autostart=%d in %v",
			iStatus, iPillLabel, iPill, iAuto, texts)
	}

	// Same condition as before: hidden when the profile is offline.
	offline := cloneState(st)
	offline.Profiles[0].Status = app.Offline
	w.state.Set(offline)
	tt.Frame()
	if tt.HasText("2 个应用") || tt.HasText("查看 2 个应用") {
		t.Fatalf("pill still shown while offline, texts=%v", tt.Texts())
	}
	if !tt.HasText("未连接") {
		t.Fatalf("expected offline status, texts=%v", tt.Texts())
	}

	// Autostart toggles independently of the pill's online condition.
	noAuto := cloneState(st)
	noAuto.Profiles[0].AutoLogin = false
	w.state.Set(noAuto)
	tt.Frame()
	if tt.HasText("启动自启") {
		t.Fatalf("autostart badge still shown with AutoLogin=false, texts=%v", tt.Texts())
	}
	if _, ok := tt.Find("2 个应用"); !ok {
		t.Fatalf("pill disappeared with autostart badge, texts=%v", tt.Texts())
	}

	// Back online: pill returns and clicking it navigates to the Apps page.
	w.state.Set(st)
	tt.Frame()
	if _, ok := tt.Find("2 个应用"); !ok {
		t.Fatalf("pill did not return when back online, texts=%v", tt.Texts())
	}
	if err := tt.Click("2 个应用"); err != nil {
		t.Fatalf("click app-count pill: %v", err)
	}
	if w.activePage.Peek() != PageApps || w.appsTabID.Peek() != "p1" {
		t.Fatalf("pill click navigation: page=%v tab=%q, want apps/p1",
			w.activePage.Peek(), w.appsTabID.Peek())
	}

	assertCleanUI(t, tt)
}

// TestAppsPageSwitchPinnedWhenExpanded verifies the right-side switch keeps
// its collapsed position when the card's address list expands, and that the
// collapsed alignment itself is unchanged.
func TestAppsPageSwitchPinnedWhenExpanded(t *testing.T) {
	resources := []routing.Resource{
		{AppID: "netdisk", AppName: "网盘", Domain: "pan.example.edu", FirstPort: 443, LastPort: 443, Protocol: "tcp"},
		{AppID: "netdisk", AppName: "网盘", Domain: "pan.example.edu", FirstPort: 8443, LastPort: 8443, Protocol: "tcp"},
		{AppID: "netdisk", AppName: "网盘", Domain: "pan.example.edu", FirstPort: 9443, LastPort: 9443, Protocol: "tcp"},
	}
	st := app.State{Profiles: []app.ProfileState{{
		Profile: store.Profile{
			ID:      "p1",
			Name:    "公司内网",
			Gateway: "https://gw.example.edu:4430",
			Method:  "auth/psw",
		},
		Status:    app.Online,
		Resources: resources,
	}}}
	w := newTestWorkspace(st)

	tt := ui.NewTester(func() {
		ui.Current().SetTheme(kit.LightTheme())
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			w.renderAppsPage()
		})
	}, 720, 480)

	info, ok := tt.AccessByRole(ui.RoleSwitch, "网盘")
	if !ok {
		t.Fatalf("missing app switch in accessibility tree, texts=%v", tt.Texts())
	}
	if !info.Checked {
		t.Fatal("app switch should start checked")
	}
	collapsed := info.Bounds
	if collapsed.H != 22 {
		t.Fatalf("switch height = %v, want 22 (track height)", collapsed.H)
	}

	// Collapsed alignment: the switch stays centered inside the 48px header
	// block pinned to the card content top (1px card border + 12px padding),
	// so switch top = card top + 13 + (48-22)/2.
	cardRect, ok := tt.Find("app-card-netdisk")
	if !ok {
		t.Fatalf("missing app card, texts=%v", tt.Texts())
	}
	wantY := cardRect.Y + 13 + (appCardHeaderBlockHeight-collapsed.H)/2
	if !almostEqual(collapsed.Y, wantY, 0.5) {
		t.Fatalf("collapsed switch Y = %v, want %v (card top %v + 13 + %v)",
			collapsed.Y, wantY, cardRect.Y, (appCardHeaderBlockHeight-collapsed.H)/2)
	}

	// Expand the address list.
	if err := tt.Click("展开 网盘"); err != nil {
		t.Fatalf("click expand: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	if !tt.HasText("9443") {
		t.Fatalf("expected expanded endpoint rows, texts=%v", tt.Texts())
	}

	expanded, ok := tt.AccessByRole(ui.RoleSwitch, "网盘")
	if !ok {
		t.Fatalf("missing app switch after expand, texts=%v", tt.Texts())
	}
	if expanded.Bounds != collapsed {
		t.Fatalf("switch moved on expand: collapsed=%+v expanded=%+v", collapsed, expanded.Bounds)
	}
	if !expanded.Checked {
		t.Fatal("app switch lost checked state on expand")
	}

	// Collapse again: the switch returns to the exact same pinned position.
	if err := tt.Click("收起"); err != nil {
		t.Fatalf("click collapse: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	again, ok := tt.AccessByRole(ui.RoleSwitch, "网盘")
	if !ok {
		t.Fatalf("missing app switch after collapse, texts=%v", tt.Texts())
	}
	if again.Bounds != collapsed {
		t.Fatalf("switch position changed after collapse: collapsed=%+v now=%+v", collapsed, again.Bounds)
	}

	assertCleanUI(t, tt)
}

func TestChallengeModalSkipSecondaryAuthCheckbox(t *testing.T) {
	w := newTestWorkspace(app.State{})
	var answered []vpn.Answer

	got1 := make(chan vpn.Answer, 1)
	got2 := make(chan vpn.Answer, 1)
	got3 := make(chan vpn.Answer, 1)
	var step int

	// Drive real Service prompt flow so w.service.Answer captures submitted answers.
	svc2, err := app.Open(filepath.Join(t.TempDir(), "config2.json"), nil, func(ctx context.Context, _ vpn.Settings, ask func(context.Context, vpn.Challenge) (vpn.Answer, error)) (app.Session, error) {
		step++
		switch step {
		case 1:
			ans, err := ask(ctx, vpn.Challenge{
				Kind:                 "code",
				CodeKind:             "sms",
				Message:              "请输入短信验证码",
				CanSkipSecondaryAuth: true,
			})
			if err != nil {
				return nil, err
			}
			got1 <- ans
			ans2, err := ask(ctx, vpn.Challenge{
				Kind:                 "code",
				CodeKind:             "totp",
				Message:              "请输入动态口令",
				CanSkipSecondaryAuth: true,
			})
			if err != nil {
				return nil, err
			}
			got2 <- ans2
			ans3, err := ask(ctx, vpn.Challenge{
				Kind:                 "code",
				CodeKind:             "sms",
				Message:              "请输入主短信验证码",
				CanSkipSecondaryAuth: false,
			})
			if err != nil {
				return nil, err
			}
			got3 <- ans3
		}
		return nil, context.Canceled
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc2.Close()

	if err := svc2.SaveProfile(store.Profile{
		ID: "p1", Name: "校园网", Gateway: "https://vpn.example.edu", Method: "auth/psw", Username: "alice",
	}); err != nil {
		t.Fatal(err)
	}

	w.service = svc2
	w.ctx = context.Background()
	w.challengeProfileID = ui.NewSignal("p1")
	w.challengeOpen = ui.NewSignal(true)

	tt := ui.NewTester(func() {
		ui.Current().SetTheme(kit.LightTheme())
		ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			w.renderChallengeModal()
		})
	}, 640, 540)

	ch, unsub := svc2.Subscribe()
	defer unsub()
	if err := svc2.Connect("p1", "pw"); err != nil {
		t.Fatal(err)
	}

	syncState := func(wantPrompt int) {
		t.Helper()
		deadline := time.After(2 * time.Second)
		for {
			st := svc2.State()
			if len(st.Profiles) == 1 && st.Profiles[0].Pending != nil && int(st.Profiles[0].Pending.ID) >= wantPrompt {
				w.state.Set(st)
				tt.Frame()
				return
			}
			select {
			case <-ch:
			case <-deadline:
				t.Fatalf("timed out waiting for prompt %d", wantPrompt)
			}
		}
	}

	// Step 1: CanSkipSecondaryAuth=true defaults checkbox to checked and submits SkipSecondaryAuth=true.
	syncState(1)
	cb, ok := tt.AccessByRole(ui.RoleCheckBox, "信任此设备，短时间内免二次验证")
	if !ok || !cb.Checked {
		t.Fatalf("expected skip-secondary-auth checkbox checked by default, ok=%v cb=%+v texts=%v", ok, cb, tt.Texts())
	}
	if err := tt.Click("短信验证码"); err != nil {
		t.Fatalf("focus code input: %v", err)
	}
	tt.Type("123456")
	if err := tt.Click("提交验证"); err != nil {
		t.Fatalf("submit step 1: %v", err)
	}
	ans1 := <-got1
	answered = append(answered, ans1)
	if ans1.Text != "123456" || !ans1.SkipSecondaryAuth {
		t.Fatalf("step 1 answer = %+v, want Text=123456 SkipSecondaryAuth=true", ans1)
	}

	// Step 2: Uncheck the checkbox -> submits SkipSecondaryAuth=false.
	syncState(2)
	if err := tt.Click("信任此设备，短时间内免二次验证"); err != nil {
		t.Fatalf("uncheck checkbox: %v", err)
	}
	tt.Frame()
	cb2, ok := tt.AccessByRole(ui.RoleCheckBox, "信任此设备，短时间内免二次验证")
	if !ok || cb2.Checked {
		t.Fatalf("expected checkbox unchecked after click, ok=%v cb=%+v", ok, cb2)
	}
	if err := tt.Click("动态口令 (TOTP)"); err != nil {
		t.Fatalf("focus step 2 input: %v", err)
	}
	tt.Type("654321")
	if err := tt.Click("提交验证"); err != nil {
		t.Fatalf("submit step 2: %v", err)
	}
	ans2 := <-got2
	answered = append(answered, ans2)
	if ans2.Text != "654321" || ans2.SkipSecondaryAuth {
		t.Fatalf("step 2 answer = %+v, want Text=654321 SkipSecondaryAuth=false", ans2)
	}

	// Step 3: CanSkipSecondaryAuth=false hides checkbox and submits SkipSecondaryAuth=false.
	syncState(3)
	if _, ok := tt.AccessByRole(ui.RoleCheckBox, "信任此设备，短时间内免二次验证"); ok {
		t.Fatalf("checkbox should not appear when CanSkipSecondaryAuth=false")
	}
	if err := tt.Click("短信验证码"); err != nil {
		t.Fatalf("focus step 3 input: %v", err)
	}
	tt.Type("111222")
	if err := tt.Click("提交验证"); err != nil {
		t.Fatalf("submit step 3: %v", err)
	}
	ans3 := <-got3
	answered = append(answered, ans3)
	if ans3.Text != "111222" || ans3.SkipSecondaryAuth {
		t.Fatalf("step 3 answer = %+v, want Text=111222 SkipSecondaryAuth=false", ans3)
	}
	if len(answered) != 3 {
		t.Fatalf("unexpected answered count: %d", len(answered))
	}

	assertCleanUI(t, tt)
}

func cropRGBA(tt *ui.Tester, r ui.Rect) []byte {
	img := tt.Image()
	b := img.Bounds()
	x0 := max(b.Min.X, int(math.Floor(float64(r.X)))-2)
	y0 := max(b.Min.Y, int(math.Floor(float64(r.Y)))-2)
	x1 := min(b.Max.X, int(math.Ceil(float64(r.X+r.W)))+2)
	y1 := min(b.Max.Y, int(math.Ceil(float64(r.Y+r.H)))+2)
	var out []byte
	for y := y0; y < y1; y++ {
		off := (y-b.Min.Y)*img.Stride + (x0-b.Min.X)*4
		out = append(out, img.Pix[off:off+(x1-x0)*4]...)
	}
	return out
}

func TestAppsPageToggleDoesNotFlickerSiblings(t *testing.T) {
	svc, err := app.Open(filepath.Join(t.TempDir(), "config.json"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	if err := svc.SaveProfile(store.Profile{
		ID: "p1", Name: "校园网", Gateway: "https://vpn.example.edu", Method: "auth/psw", Username: "alice",
	}); err != nil {
		t.Fatal(err)
	}

	resources := []routing.Resource{
		{AppID: "app-a", AppName: "应用 A", Domain: "a.example.edu", FirstPort: 443, LastPort: 443, Protocol: "tcp"},
		{AppID: "app-b", AppName: "应用 B", Domain: "b.example.edu", FirstPort: 443, LastPort: 443, Protocol: "tcp"},
		{AppID: "app-c", AppName: "应用 C", Domain: "c.example.edu", FirstPort: 443, LastPort: 443, Protocol: "tcp"},
	}
	st := svc.State()
	st.Profiles[0].Status = app.Online
	st.Profiles[0].Resources = resources

	w := newTestWorkspace(st)
	w.service = svc
	w.ctx = context.Background()

	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	var calls atomic.Int32
	w.setAppEnabled = func(profileID, appID string, enable bool) error {
		calls.Add(1)
		entered <- struct{}{}
		<-release
		if err := svc.SetEnabled(profileID, appID, enable); err != nil {
			return err
		}
		next := svc.State()
		next.Profiles[0].Status = app.Online
		next.Profiles[0].Resources = resources
		return nil
	}

	var c *ui.Context
	tt := ui.NewTester(func() {
		c = ui.Current()
		c.SetTheme(kit.LightTheme())
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			w.renderAppsPage()
		})
	}, 720, 480)
	defer tt.Close()

	swBBefore, ok := tt.AccessByRole(ui.RoleSwitch, "应用 B")
	if !ok || swBBefore.Disabled {
		t.Fatalf("expected 应用 B switch enabled initially, ok=%v info=%+v", ok, swBBefore)
	}
	swCBefore, ok := tt.AccessByRole(ui.RoleSwitch, "应用 C")
	if !ok || swCBefore.Disabled {
		t.Fatalf("expected 应用 C switch enabled initially, ok=%v info=%+v", ok, swCBefore)
	}
	bBeforePixels := cropRGBA(tt, swBBefore.Bounds)
	cBeforePixels := cropRGBA(tt, swCBefore.Bounds)

	// Trigger toggle on 应用 A and wait until the SetEnabled call is paused in flight.
	if err := tt.Click("应用 A"); err != nil {
		t.Fatalf("click 应用 A: %v", err)
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SetEnabled to start")
	}

	tt.Frame()
	if w.busy.Peek() {
		t.Fatal("toggling an app switch must not set global w.busy")
	}
	// Duplicate click on 应用 A while in flight is ignored without disabling any switch.
	if err := tt.Click("应用 A"); err != nil {
		t.Fatalf("second click 应用 A: %v", err)
	}
	tt.Frame()
	if got := calls.Load(); got != 1 {
		t.Fatalf("in-flight duplicate click reached backend: calls=%d, want 1", got)
	}

	// Sibling switches (and even 应用 A itself) remain enabled and visually unchanged while in flight.
	for _, name := range []string{"应用 A", "应用 B", "应用 C"} {
		sw, ok := tt.AccessByRole(ui.RoleSwitch, name)
		if !ok || sw.Disabled {
			t.Fatalf("switch %q became disabled while 应用 A toggle was in flight: ok=%v info=%+v", name, ok, sw)
		}
	}
	bDuringPixels := cropRGBA(tt, swBBefore.Bounds)
	cDuringPixels := cropRGBA(tt, swCBefore.Bounds)
	if !bytes.Equal(bBeforePixels, bDuringPixels) {
		t.Fatal("应用 B switch pixels changed (flickered) while 应用 A toggle was in flight")
	}
	if !bytes.Equal(cBeforePixels, cDuringPixels) {
		t.Fatal("应用 C switch pixels changed (flickered) while 应用 A toggle was in flight")
	}

	// Complete the in-flight toggle and push updated state.
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for !svc.State().Profiles[0].Disabled["app-a"] {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for svc.SetEnabled to commit")
		}
		time.Sleep(5 * time.Millisecond)
	}
	next := svc.State()
	next.Profiles[0].Status = app.Online
	next.Profiles[0].Resources = resources
	c.Post(func() {
		w.state.Set(next)
	})
	tt.Advance(240 * time.Millisecond)

	swA, ok := tt.AccessByRole(ui.RoleSwitch, "应用 A")
	if !ok || swA.Checked {
		t.Fatalf("expected 应用 A switch unchecked after completion, ok=%v info=%+v", ok, swA)
	}

	assertCleanUI(t, tt)
}

func TestAppsPageExpandCollapseAnimation(t *testing.T) {
	resources := []routing.Resource{
		{AppID: "netdisk", AppName: "网盘", Domain: "pan.example.edu", FirstPort: 443, LastPort: 443, Protocol: "tcp"},
		{AppID: "netdisk", AppName: "网盘", Domain: "pan.example.edu", FirstPort: 8443, LastPort: 8443, Protocol: "tcp"},
		{AppID: "netdisk", AppName: "网盘", Domain: "pan.example.edu", FirstPort: 9443, LastPort: 9443, Protocol: "tcp"},
		{AppID: "netdisk", AppName: "网盘", Domain: "pan.example.edu", FirstPort: 10443, LastPort: 10443, Protocol: "tcp"},
	}
	st := app.State{Profiles: []app.ProfileState{{
		Profile: store.Profile{
			ID: "p1", Name: "公司内网", Gateway: "https://gw.example.edu:4430", Method: "auth/psw",
		},
		Status:    app.Online,
		Resources: resources,
	}}}
	w := newTestWorkspace(st)

	tt := ui.NewTester(func() {
		ui.Current().SetTheme(kit.LightTheme())
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			w.renderAppsPage()
		})
	}, 720, 480)
	defer tt.Close()

	collapsedCard, ok := tt.Find("app-card-netdisk")
	if !ok {
		t.Fatal("missing app-card-netdisk")
	}
	swCollapsed, ok := tt.AccessByRole(ui.RoleSwitch, "网盘")
	if !ok {
		t.Fatal("missing switch 网盘")
	}

	// Expand and check mid-animation height (~60ms) is strictly between collapsed and settled expanded heights.
	if err := tt.Click("展开 网盘"); err != nil {
		t.Fatalf("click expand: %v", err)
	}
	tt.Advance(60 * time.Millisecond)
	if !tt.Animating() {
		t.Fatal("expected expand transition to be animating at 60ms")
	}
	midExpandCard, ok := tt.Find("app-card-netdisk")
	if !ok {
		t.Fatal("missing app-card-netdisk mid-expand")
	}
	swMidExpand, ok := tt.AccessByRole(ui.RoleSwitch, "网盘")
	if !ok || swMidExpand.Bounds != swCollapsed.Bounds {
		t.Fatalf("switch moved mid-expand: collapsed=%+v mid=%+v", swCollapsed.Bounds, swMidExpand.Bounds)
	}

	tt.Advance(240 * time.Millisecond)
	if tt.Animating() {
		t.Fatal("expected expand transition to settle by 300ms")
	}
	expandedCard, ok := tt.Find("app-card-netdisk")
	if !ok {
		t.Fatal("missing app-card-netdisk after expand")
	}
	if !(collapsedCard.H < midExpandCard.H && midExpandCard.H < expandedCard.H) {
		t.Fatalf("expected strict intermediate expand height: collapsed=%v mid=%v expanded=%v",
			collapsedCard.H, midExpandCard.H, expandedCard.H)
	}
	swExpanded, ok := tt.AccessByRole(ui.RoleSwitch, "网盘")
	if !ok || swExpanded.Bounds != swCollapsed.Bounds {
		t.Fatalf("switch moved after expand: collapsed=%+v expanded=%+v", swCollapsed.Bounds, swExpanded.Bounds)
	}

	// Collapse and check mid-animation height is strictly between expanded and collapsed heights.
	if err := tt.Click("收起"); err != nil {
		t.Fatalf("click collapse: %v", err)
	}
	tt.Advance(60 * time.Millisecond)
	if !tt.Animating() {
		t.Fatal("expected collapse transition to be animating at 60ms")
	}
	midCollapseCard, ok := tt.Find("app-card-netdisk")
	if !ok {
		t.Fatal("missing app-card-netdisk mid-collapse")
	}
	if !(collapsedCard.H < midCollapseCard.H && midCollapseCard.H < expandedCard.H) {
		t.Fatalf("expected strict intermediate collapse height: collapsed=%v mid=%v expanded=%v",
			collapsedCard.H, midCollapseCard.H, expandedCard.H)
	}

	tt.Advance(240 * time.Millisecond)
	restoredCard, ok := tt.Find("app-card-netdisk")
	if !ok || !almostEqual(restoredCard.H, collapsedCard.H, 0.5) {
		t.Fatalf("expected collapsed height restored to %v, got %+v", collapsedCard.H, restoredCard)
	}

	assertCleanUI(t, tt)
}

func TestProfileCardConnectingSpinnerAndSettlesWhenOnline(t *testing.T) {
	st := app.State{Profiles: []app.ProfileState{{
		Profile: store.Profile{
			ID: "p1", Name: "公司内网", Gateway: "https://gw.example.edu:4430", Method: "auth/psw",
		},
		Status: app.Connecting,
	}}}
	w := newTestWorkspace(st)

	tt := ui.NewTester(func() {
		ui.Current().SetTheme(kit.LightTheme())
		ui.Column().Style(style.Width(style.Fill), style.Padding(16)).Children(func() {
			w.renderProfileCard("p1")
		})
	}, 720, 160)
	defer tt.Close()

	if _, ok := tt.AccessByRole(ui.RoleProgress, ""); !ok {
		t.Fatalf("expected RoleProgress spinner in status badge while Connecting, access=%+v", tt.AccessAll())
	}
	if !tt.FrameRequested() {
		t.Fatal("expected Connecting status spinner to request animation frames")
	}

	online := cloneState(st)
	online.Profiles[0].Status = app.Online
	w.state.Set(online)
	tt.Frame()

	if _, ok := tt.AccessByRole(ui.RoleProgress, ""); ok {
		t.Fatal("did not expect RoleProgress spinner when profile is Online")
	}
	if tt.FrameRequested() {
		t.Fatal("expected Online status badge to stop requesting animation frames")
	}

	assertCleanUI(t, tt)
}

type mockRouteSession struct {
	resources []routing.Resource
}

func (m *mockRouteSession) Resources() []routing.Resource { return m.resources }
func (m *mockRouteSession) DialContext(context.Context, string, string) (net.Conn, error) {
	return nil, context.Canceled
}
func (m *mockRouteSession) Close() error { return nil }

func TestOverrideScopeFollowsProfileIDAcrossDuplicateNamesAndRename(t *testing.T) {
	svc, err := app.Open(filepath.Join(t.TempDir(), "config.json"), nil,
		func(_ context.Context, settings vpn.Settings, _ func(context.Context, vpn.Challenge) (vpn.Answer, error)) (app.Session, error) {
			return &mockRouteSession{resources: []routing.Resource{{
				AppID: "office", Domain: settings.Username + ".internal.test", Protocol: "tcp", FirstPort: 443, LastPort: 443,
			}}}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	for _, id := range []string{"first", "second"} {
		p := store.Profile{ID: id, Name: "办公网", Gateway: id + ".example.test", Username: id, SOCKSEnabled: true}
		if err := svc.SaveProfile(p); err != nil {
			t.Fatal(err)
		}
		if err := svc.Connect(id, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.SetChoice(routing.Target{Network: "tcp", Host: "pinned.test", Port: 443}, "second"); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(View(svc, "127.0.0.1:1080", NetworkOptions{}), 1080, 700)
	defer tt.Close()
	defer assertCleanUI(t, tt)
	clickAuthControl(t, tt, "覆写")
	clickAuthControl(t, tt, "仅在线")
	waitForAuthText(t, tt, "2 域名")
	clickAuthControl(t, tt, "接入点范围")
	clickAuthControl(t, tt, "办公网 · #2 second.example.test")
	checkSecond := func() {
		t.Helper()
		if tt.HasText("first.internal.test") || !tt.HasText("second.internal.test") || !tt.HasText("port: 1082") {
			t.Fatalf("wrong profile exported: %v", tt.Texts())
		}
	}
	checkSecond()
	clickAuthControl(t, tt, "整个域名后缀")
	if !tt.HasText("DOMAIN-SUFFIX,internal.test") || !tt.HasText("同域公网网站也会转入") || !tt.HasText("port: 1082") {
		t.Fatalf("opt-in suffix export lost scope, warning or proxy port: %v", tt.Texts())
	}
	clickAuthControl(t, tt, "整个域名后缀")
	checkSecond()
	if err := svc.Disconnect("second", false); err != nil {
		t.Fatal(err)
	}
	p := svc.State().Profiles[1].Profile
	p.Name = "研发网"
	if err := svc.SaveProfile(p); err != nil {
		t.Fatal(err)
	}
	waitForAuthText(t, tt, "nelan-研发网")
	if !tt.HasText("pinned.test:443 → 研发网 ×") {
		t.Fatal("pinned route still shows the old profile name")
	}
	checkSecond()
	if err := svc.DeleteProfile("second"); err != nil {
		t.Fatal(err)
	}
	waitForAuthText(t, tt, "全部接入点")
	if !tt.HasText("first.internal.test") || tt.HasText("second.internal.test") {
		t.Fatal("deleting the selected profile should reset the scope to all profiles")
	}
}

func TestOverrideRouteTestCardNoVerticalJump(t *testing.T) {
	svc, err := app.Open(filepath.Join(t.TempDir(), "config.json"), nil, func(_ context.Context, _ vpn.Settings, _ func(context.Context, vpn.Challenge) (vpn.Answer, error)) (app.Session, error) {
		return &mockRouteSession{
			resources: []routing.Resource{
				{
					AppID:     "app-gitlab",
					AppName:   "内部 GitLab",
					Domain:    "gitlab.corp.example.com",
					FirstPort: 443,
					LastPort:  443,
					Protocol:  "tcp",
				},
				{
					AppID:     "app-ssh",
					AppName:   "跳板机 SSH",
					First:     netip.MustParseAddr("10.20.0.10"),
					Last:      netip.MustParseAddr("10.20.0.10"),
					FirstPort: 22,
					LastPort:  22,
					Protocol:  "tcp",
				},
			},
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	if err := svc.SaveProfile(store.Profile{
		ID:       "p-office",
		Name:     "办公网",
		Gateway:  "office.example.com",
		Method:   "auth/psw",
		Username: "alice",
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Connect("p-office", "pw1"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st := svc.State(); len(st.Profiles) == 1 && st.Profiles[0].Status == app.Online {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := svc.SetEnabled("p-office", "app-ssh", false); err != nil {
		t.Fatal(err)
	}

	tt := ui.NewTester(View(svc, network.DefaultSOCKSAddress, NetworkOptions{}), 1080, 700)
	defer tt.Close()

	tt.Key(ui.Cmd, ui.Key3)
	tt.Frame()

	if !tt.HasText("输入域名、URL 或 IP:端口，点击「测试路由」查看分流命中结果") {
		t.Fatalf("expected calm route-test placeholder before running test, texts=%v", tt.Texts())
	}

	cardBefore, ok := tt.Find("override-route-test-card")
	if !ok {
		t.Fatal("missing override-route-test-card before test")
	}
	previewBefore, ok := tt.Find("override-preview-card")
	if !ok {
		t.Fatal("missing override-preview-card before test")
	}

	// Run matching domain route test and verify zero vertical jump.
	if err := tt.Click("路由测试目标"); err != nil {
		t.Fatal(err)
	}
	tt.Type("gitlab.corp.example.com")
	if err := tt.Click("测试路由"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if !tt.HasText("已命中") {
		t.Fatalf("expected matched verdict after route test, texts=%v", tt.Texts())
	}
	cardMatched, ok := tt.Find("override-route-test-card")
	if !ok {
		t.Fatal("missing override-route-test-card after matched test")
	}
	previewMatched, ok := tt.Find("override-preview-card")
	if !ok {
		t.Fatal("missing override-preview-card after matched test")
	}
	if !almostEqual(cardBefore.H, cardMatched.H, 0.5) {
		t.Fatalf("route-test card jumped vertically on matched test: before=%v after=%v", cardBefore.H, cardMatched.H)
	}
	if !almostEqual(previewBefore.H, previewMatched.H, 0.5) {
		t.Fatalf("override-preview-card height changed on matched test: before=%v after=%v", previewBefore.H, previewMatched.H)
	}

	// Run disabled app route test (with SizeSM "立即启用" button) and verify still no vertical jump.
	if err := tt.Click("路由测试目标"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("10.20.0.10:22")
	if err := tt.Click("测试路由"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if !tt.HasText("应用已停用") || !tt.HasText("立即启用") {
		t.Fatalf("expected disabled verdict with 立即启用 button, texts=%v", tt.Texts())
	}
	cardDisabled, ok := tt.Find("override-route-test-card")
	if !ok {
		t.Fatal("missing override-route-test-card after disabled test")
	}
	if !almostEqual(cardBefore.H, cardDisabled.H, 0.5) {
		t.Fatalf("route-test card jumped vertically on disabled test: before=%v after=%v", cardBefore.H, cardDisabled.H)
	}

	assertCleanUI(t, tt)
}

func TestSettingsConflictAndFailedSaveKeepSwitchesConsistent(t *testing.T) {
	for _, tc := range []string{"port conflict", "write failure"} {
		t.Run(tc, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			svc, err := app.Open(path, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Close()
			if tc == "port conflict" {
				if err := svc.SaveProfile(store.Profile{ID: "office", Name: "办公网", Gateway: "vpn.example.test", SOCKSPort: 2081}); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Mkdir(path, 0700); err != nil {
				t.Fatal(err)
			}
			tt := ui.NewTester(View(svc, network.DefaultSOCKSAddress, NetworkOptions{}), 1080, 800)
			defer tt.Close()
			defer assertCleanUI(t, tt)
			tt.Key(ui.Cmd, ui.Key5)
			tt.Advance(300 * time.Millisecond)
			if tc == "port conflict" {
				if err := tt.Click("统一入口端口"); err != nil {
					t.Fatal(err)
				}
				tt.Key(ui.Cmd, ui.KeyA)
				tt.Type("2081")
				tt.Advance(400 * time.Millisecond)
				port, _ := tt.AccessByRole(ui.RoleTextField, "统一入口端口")
				addr, _ := tt.AccessByRole(ui.RoleTextField, "监听地址")
				if !port.Invalid || addr.Invalid || !tt.HasText("统一入口端口 2081 已被接入点「办公网」的独立 SOCKS5 端口占用") {
					t.Errorf("wrong field marked invalid: port=%v addr=%v", port.Invalid, addr.Invalid)
				}
			}
			sw, ok := tt.AccessByRole(ui.RoleSwitch, "连接断开时自动重连")
			if !ok || !sw.Checked {
				t.Fatal("missing enabled auto-reconnect switch")
			}
			tt.ClickAt(sw.Bounds.Center())
			tt.Advance(300 * time.Millisecond)
			sw, _ = tt.AccessByRole(ui.RoleSwitch, "连接断开时自动重连")
			saved := svc.Settings()
			if want := tc == "write failure"; sw.Checked != want || saved.IsAutoReconnect() != want || saved.SOCKSPort != store.DefaultSOCKSPort {
				t.Fatalf("inconsistent switch: UI=%t saved=%t port=%d", sw.Checked, saved.IsAutoReconnect(), saved.SOCKSPort)
			}
			if tc == "port conflict" {
				if err := tt.Click("统一入口端口"); err != nil {
					t.Fatal(err)
				}
				tt.Key(ui.Cmd, ui.KeyA)
				tt.Type("2082")
				tt.Advance(400 * time.Millisecond)
				port, _ := tt.AccessByRole(ui.RoleTextField, "统一入口端口")
				if port.Invalid || svc.Settings().SOCKSPort != 2082 || svc.Settings().IsAutoReconnect() {
					t.Fatal("correcting the port must clear the conflict and preserve other settings")
				}
			}
		})
	}
}

func TestSettingsPageRowLayoutAndUpdateSpinner(t *testing.T) {
	svc, err := app.Open(filepath.Join(t.TempDir(), "config.json"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	w := newTestWorkspace(svc.State())
	w.service = svc
	w.ctx = context.Background()
	w.updateState = ui.NewSignal(updater.State{CurrentVersion: "0.2.2"})
	w.socksAddr = ui.NewSignal(network.DefaultSOCKSAddress)
	w.socksEnabled = ui.NewSignal(true)
	w.socksErr = ui.NewSignal("")

	tt := ui.NewTester(func() {
		ui.Current().SetTheme(kit.LightTheme())
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			w.renderSettingsPage()
		})
	}, 960, 760)
	defer tt.Close()

	// Verify compact fixed-width inputs and right-aligned switches on the same row as their labels.
	listenInfo, ok := tt.AccessByRole(ui.RoleTextField, "监听地址")
	if !ok {
		t.Fatal("missing listen address textfield")
	}
	if listenInfo.Bounds.H != 36 || listenInfo.Bounds.W > 185 {
		t.Fatalf("unexpected listen address bounds: %+v", listenInfo.Bounds)
	}

	portInfo, ok := tt.AccessByRole(ui.RoleTextField, "统一入口端口")
	if !ok {
		t.Fatal("missing socks port textfield")
	}
	if portInfo.Bounds.H != 36 || portInfo.Bounds.W > 125 {
		t.Fatalf("unexpected socks port bounds: %+v", portInfo.Bounds)
	}

	healthInfo, ok := tt.AccessByRole(ui.RoleTextField, "健康检查间隔（秒）")
	if !ok {
		t.Fatal("missing health interval textfield")
	}
	if healthInfo.Bounds.H != 36 || healthInfo.Bounds.W > 120 {
		t.Fatalf("unexpected health interval bounds (want H=36, W<=120): %+v", healthInfo.Bounds)
	}

	socksLabel, ok := tt.Find("开启统一入口 SOCKS5 代理")
	if !ok {
		t.Fatal("missing switch-socks-enabled label")
	}
	socksSwitch, ok := tt.AccessByRole(ui.RoleSwitch, "开启统一入口 SOCKS5 代理")
	if !ok {
		t.Fatal("missing switch-socks-enabled")
	}
	if socksSwitch.Bounds.X <= socksLabel.X+socksLabel.W || !rectsOverlapY(socksLabel, socksSwitch.Bounds) {
		t.Fatalf("switch-socks-enabled not right-aligned on same row: label=%+v switch=%+v", socksLabel, socksSwitch.Bounds)
	}

	reconnectLabel, ok := tt.Find("连接断开时自动重连")
	if !ok {
		t.Fatal("missing switch-auto-reconnect label")
	}
	reconnectSwitch, ok := tt.AccessByRole(ui.RoleSwitch, "连接断开时自动重连")
	if !ok {
		t.Fatal("missing switch-auto-reconnect")
	}
	if reconnectSwitch.Bounds.X <= reconnectLabel.X+reconnectLabel.W || !rectsOverlapY(reconnectLabel, reconnectSwitch.Bounds) {
		t.Fatalf("switch-auto-reconnect not right-aligned on same row: label=%+v switch=%+v", reconnectLabel, reconnectSwitch.Bounds)
	}

	// Verify health interval validation error renders cleanly without expanding the 88px input.
	if err := tt.Click("健康检查间隔（秒）"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("1")
	tt.Advance(400 * time.Millisecond)
	if !tt.HasText("健康检查间隔必须是 15 到 3600 秒之间的整数") {
		t.Fatalf("missing health interval validation error, texts=%v", tt.Texts())
	}
	healthInfoAfterErr, ok := tt.AccessByRole(ui.RoleTextField, "健康检查间隔（秒）")
	if !ok || healthInfoAfterErr.Bounds.W > 120 || healthInfoAfterErr.Bounds.H != 36 {
		t.Fatalf("health interval input changed size on validation error: %+v", healthInfoAfterErr)
	}
	if err := tt.Click("60秒"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(240 * time.Millisecond)

	// Scroll down to About card and verify loading spinner during active update phases.
	tt.Scroll(ui.Point{X: 480, Y: 400}, 0, 500)
	tt.Advance(400 * time.Millisecond)

	if tt.FrameRequested() {
		t.Fatal("did not expect animation frames when updater is idle")
	}

	for _, phase := range []struct {
		state updater.State
		text  string
	}{
		{updater.State{CurrentVersion: "0.2.2", Status: updater.StatusChecking}, "检查中…"},
		{updater.State{CurrentVersion: "0.2.2", Status: updater.StatusDownloading, Progress: 0.42}, "下载中 42%"},
		{updater.State{CurrentVersion: "0.2.2", Status: updater.StatusInstalling}, "正在重启…"},
	} {
		w.updateState.Set(phase.state)
		tt.Frame()
		if !tt.HasText(phase.text) {
			t.Fatalf("expected %q in phase %+v, texts=%v", phase.text, phase.state, tt.Texts())
		}
		if !tt.FrameRequested() {
			t.Fatalf("expected leading Spinner to request animation frames during %q phase", phase.text)
		}
		btn, ok := tt.AccessByRole(ui.RoleButton, phase.text)
		if !ok || !btn.Disabled {
			t.Fatalf("expected disabled button %q during loading phase: ok=%v btn=%+v", phase.text, ok, btn)
		}
		px0 := cropRGBA(tt, ui.Rect{X: btn.Bounds.X + 4, Y: btn.Bounds.Y + 4, W: 22, H: btn.Bounds.H - 8})
		tt.Advance(48 * time.Millisecond)
		px1 := cropRGBA(tt, ui.Rect{X: btn.Bounds.X + 4, Y: btn.Bounds.Y + 4, W: 22, H: btn.Bounds.H - 8})
		if bytes.Equal(px0, px1) {
			t.Fatalf("expected leading Spinner inside %q to animate across frames", phase.text)
		}
	}

	w.updateState.Set(updater.State{CurrentVersion: "0.2.2", Status: updater.StatusIdle})
	tt.Frame()
	if tt.FrameRequested() {
		t.Fatal("did not expect animation frames after returning to idle")
	}

	// Verify collapsible open-source thanks animates smoothly on expand & collapse.
	if err := tt.Click("致谢开源项目"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(60 * time.Millisecond)
	if !tt.Animating() {
		t.Fatal("expected collapsible thanks expand to animate mid-transition")
	}
	tt.Advance(240 * time.Millisecond)
	if !tt.HasText("MyGo") {
		t.Fatalf("expected MyGo in expanded thanks, texts=%v", tt.Texts())
	}

	if err := tt.Click("致谢开源项目"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(60 * time.Millisecond)
	if !tt.Animating() {
		t.Fatal("expected collapsible thanks collapse to animate mid-transition")
	}
	tt.Advance(240 * time.Millisecond)
	if tt.HasText("MyGo") {
		t.Fatalf("expected MyGo hidden after collapse, texts=%v", tt.Texts())
	}

	assertCleanUI(t, tt)
}

func TestHomeTUNPermissionShowsElevateBannerAndRelaunches(t *testing.T) {
	svc, err := app.Open(filepath.Join(t.TempDir(), "config.json"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	tunMode := app.NewTunMode(
		func() []netip.Prefix { return []netip.Prefix{netip.MustParsePrefix("10.20.0.0/24")} },
		func(context.Context, string, string) (net.Conn, error) { return nil, os.ErrInvalid },
		func(context.Context, []netip.Prefix, tun.Dial) (app.TunDevice, error) {
			return nil, fmt.Errorf("%w才能创建 TUN 网卡 nelan0：%w", tun.ErrPermission, os.ErrPermission)
		},
	)

	var relaunched atomic.Int32
	tt := ui.NewTester(View(svc, "127.0.0.1:1080", NetworkOptions{
		TUN: tunMode,
		RelaunchAsAdmin: func() error {
			relaunched.Add(1)
			return nil
		},
	}), 1080, 700)

	if tt.HasText("以管理员身份重启") {
		t.Fatalf("did not expect elevation banner before toggling TUN, texts=%v", tt.Texts())
	}

	if err := tt.Click("TUN 模式"); err != nil {
		t.Fatalf("click TUN switch: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for !tt.HasText("以管理员身份重启") {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for elevation banner, texts=%v", tt.Texts())
		}
		tt.Advance(20 * time.Millisecond)
		time.Sleep(5 * time.Millisecond)
	}
	tt.Advance(240 * time.Millisecond)

	if err := tt.Click("以管理员身份重启"); err != nil {
		t.Fatalf("click relaunch as admin: %v", err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for relaunched.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for RelaunchAsAdmin callback")
		}
		tt.Advance(20 * time.Millisecond)
		time.Sleep(5 * time.Millisecond)
	}

	if err := tt.Click("关闭权限提示"); err != nil {
		t.Fatalf("click dismiss banner: %v", err)
	}
	tt.Advance(240 * time.Millisecond)
	if tt.HasText("以管理员身份重启") {
		t.Fatalf("expected elevation banner hidden after dismiss, texts=%v", tt.Texts())
	}

	assertCleanUI(t, tt)
}

type blockingSystemProxy struct {
	started chan struct{}
	release chan struct{}
}

func (p *blockingSystemProxy) Enable(ctx context.Context, _ string) error {
	select {
	case p.started <- struct{}{}:
	default:
	}
	select {
	case <-p.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *blockingSystemProxy) Disable(context.Context) error { return nil }

type noopTestTunDevice struct{}

func (noopTestTunDevice) InterfaceName() string { return "nelan0" }
func (noopTestTunDevice) Close() error          { return nil }

type exitingTunDevice struct {
	noopTestTunDevice
	done chan struct{}
}

func (d exitingTunDevice) Done() <-chan struct{} { return d.done }

func TestHomeReflectsUnexpectedTunStop(t *testing.T) {
	svc, err := app.Open(filepath.Join(t.TempDir(), "config.json"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	device := exitingTunDevice{done: make(chan struct{})}
	mode := app.NewTunMode(func() []netip.Prefix { return []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")} }, nil,
		func(context.Context, []netip.Prefix, tun.Dial) (app.TunDevice, error) { return device, nil })
	defer mode.Close(t.Context())
	if err := mode.Set(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(View(svc, "", NetworkOptions{TUN: mode}), 1080, 700)
	defer tt.Close()
	defer assertCleanUI(t, tt)
	if sw, ok := tt.AccessByRole(ui.RoleSwitch, "TUN 模式"); !ok || !sw.Checked {
		t.Fatal("expected an active tunnel")
	}
	close(device.done)
	waitForAuthText(t, tt, "TUN 设备意外停止")
	if sw, ok := tt.AccessByRole(ui.RoleSwitch, "TUN 模式"); !ok || sw.Checked {
		t.Fatal("switch remained on after device failure")
	}
}

func TestHomeModeSwitchSpinnerAligned(t *testing.T) {
	svc, err := app.Open(filepath.Join(t.TempDir(), "config.json"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	tunStarted := make(chan struct{}, 1)
	tunRelease := make(chan struct{})
	tunMode := app.NewTunMode(
		func() []netip.Prefix { return []netip.Prefix{netip.MustParsePrefix("10.20.0.0/24")} },
		func(context.Context, string, string) (net.Conn, error) { return nil, os.ErrInvalid },
		func(ctx context.Context, _ []netip.Prefix, _ tun.Dial) (app.TunDevice, error) {
			select {
			case tunStarted <- struct{}{}:
			default:
			}
			select {
			case <-tunRelease:
				return noopTestTunDevice{}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	)
	defer tunMode.Close(context.Background())

	proxySys := &blockingSystemProxy{started: make(chan struct{}, 1), release: make(chan struct{})}
	proxyMode := app.NewProxyMode(proxySys, svc.DialHTTPContext)
	defer proxyMode.Close(context.Background())

	tt := ui.NewTester(View(svc, "127.0.0.1:1080", NetworkOptions{
		Proxy: proxyMode,
		TUN:   tunMode,
	}), 1080, 700)
	defer tt.Close()

	checkCard := func(switchLabel, iconLabel string, started <-chan struct{}, release chan struct{}) {
		t.Helper()
		if err := tt.Click(switchLabel); err != nil {
			t.Fatalf("click %s: %v", switchLabel, err)
		}
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for %s Set to start", switchLabel)
		}
		tt.Frame()

		sp, ok := tt.AccessByRole(ui.RoleProgress, "")
		if !ok {
			t.Fatalf("expected RoleProgress spinner while %s is busy", switchLabel)
		}
		sw, ok := tt.AccessByRole(ui.RoleSwitch, switchLabel)
		if !ok {
			t.Fatalf("missing RoleSwitch %q", switchLabel)
		}
		iconRect, ok := tt.Find(iconLabel)
		if !ok {
			t.Fatalf("missing icon tile %q", iconLabel)
		}
		spCenterY := sp.Bounds.Y + sp.Bounds.H/2
		swCenterY := sw.Bounds.Y + sw.Bounds.H/2
		iconCenterY := iconRect.Y + iconRect.H/2
		if math.Abs(float64(spCenterY-swCenterY)) > 0.5 {
			t.Fatalf("%s spinner centerY=%.2f not aligned with switch centerY=%.2f (spinner=%+v switch=%+v)",
				switchLabel, spCenterY, swCenterY, sp.Bounds, sw.Bounds)
		}
		if math.Abs(float64(spCenterY-iconCenterY)) > 0.5 {
			t.Fatalf("%s spinner centerY=%.2f not aligned with icon tile centerY=%.2f (spinner=%+v icon=%+v)",
				switchLabel, spCenterY, iconCenterY, sp.Bounds, iconRect)
		}
		gap := sw.Bounds.X - (sp.Bounds.X + sp.Bounds.W)
		if gap < 6 || gap > 12 {
			t.Fatalf("%s spinner-to-switch gap=%.2f, want ~8 (spinner=%+v switch=%+v)",
				switchLabel, gap, sp.Bounds, sw.Bounds)
		}

		close(release)
		deadline := time.Now().Add(2 * time.Second)
		for {
			tt.Advance(20 * time.Millisecond)
			if _, stillBusy := tt.AccessByRole(ui.RoleProgress, ""); !stillBusy {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s spinner to clear", switchLabel)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}

	checkCard("TUN 模式", "home-tun-icon", tunStarted, tunRelease)
	checkCard("系统代理", "home-proxy-icon", proxySys.started, proxySys.release)
	assertCleanUI(t, tt)
}

func TestProfileModalEasyConnectSwitchAndSummary(t *testing.T) {
	if got := formatMethodSummary(store.Profile{Protocol: store.ProtocolEasyConnect, Username: "alice"}); got != "EasyConnect · alice" {
		t.Fatalf("formatMethodSummary EasyConnect = %q, want EasyConnect · alice", got)
	}
	if got := formatMethodSummary(store.Profile{Protocol: store.ProtocolEasyConnect}); got != "EasyConnect" {
		t.Fatalf("formatMethodSummary EasyConnect blank = %q, want EasyConnect", got)
	}

	svc, err := app.Open(filepath.Join(t.TempDir(), "config.json"), nil, func(_ context.Context, _ vpn.Settings, _ func(context.Context, vpn.Challenge) (vpn.Answer, error)) (app.Session, error) {
		return nil, fmt.Errorf("unused")
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	tt := ui.NewTester(View(svc, "127.0.0.1:1080", NetworkOptions{}), 1080, 700)
	defer tt.Close()

	if err := tt.Click("添加接入点"); err != nil {
		t.Fatalf("open profile modal: %v", err)
	}
	tt.Frame()
	if !tt.HasText("协议类型") || !tt.HasText("检测") {
		t.Fatalf("expected protocol selector and detect button in aTrust mode, texts=%v", tt.Texts())
	}

	// Switch protocol to EasyConnect.
	if err := tt.Click("aTrust"); err != nil {
		t.Fatalf("open protocol dropdown: %v", err)
	}
	tt.Frame()
	if err := tt.Click("EasyConnect"); err != nil {
		t.Fatalf("select EasyConnect: %v", err)
	}
	tt.Advance(300 * time.Millisecond)

	if tt.HasText("检测") || tt.HasText("认证方式") || tt.HasText("TCP 隧道兼容模式") {
		t.Fatalf("aTrust-only controls should be hidden in EasyConnect mode, texts=%v", tt.Texts())
	}
	if tt.HasText("设备 MAC") || tt.HasText("未绑定时自动提交绑定申请（需管理员审批）") {
		t.Fatalf("EasyConnect HID controls should be collapsed by default, texts=%v", tt.Texts())
	}
	if !tt.HasText("硬件认证（auth/hid）") || !tt.HasText("自动获取本机") {
		t.Fatalf("expected collapsed EasyConnect HID summary, texts=%v", tt.Texts())
	}
	if err := tt.Click("硬件认证（auth/hid）"); err != nil {
		t.Fatalf("expand HID section: %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	if !tt.HasText("设备 MAC") || !tt.HasText("设备主机名") || !tt.HasText("未绑定时自动提交绑定申请（需管理员审批）") {
		t.Fatalf("expected EasyConnect HID controls after expanding, texts=%v", tt.Texts())
	}
	// Toggling auto-register should not mark auto-detected identity as "已自定义".
	if err := tt.Click("未绑定时自动提交绑定申请（需管理员审批）"); err != nil {
		t.Fatalf("toggle HID auto-register: %v", err)
	}
	tt.Frame()
	if !tt.HasText("自动获取本机 · 自动申请") || tt.HasText("已自定义") {
		t.Fatalf("unexpected HID summary after toggling auto-register, texts=%v", tt.Texts())
	}
	assertCleanUI(t, tt)
}

func TestHIDRegistrationConfirmChallengeModal(t *testing.T) {
	got := make(chan vpn.Answer, 1)
	svc, err := app.Open(filepath.Join(t.TempDir(), "config.json"), nil, func(ctx context.Context, _ vpn.Settings, ask func(context.Context, vpn.Challenge) (vpn.Answer, error)) (app.Session, error) {
		ans, err := ask(ctx, vpn.Challenge{
			Kind:     "confirm",
			CodeKind: "hid-register",
			Message:  "此设备尚未在 EasyConnect 网关绑定。\n\n设备 MAC：02-ab-00-00-00-01\n设备主机名：TEST-PC",
		})
		if err != nil {
			return nil, err
		}
		got <- ans
		return nil, vpn.ErrHIDApprovalPending
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	if err := svc.SaveProfileWithPassword(store.Profile{
		ID: "ec1", Name: "EC 办公网", Protocol: store.ProtocolEasyConnect, Gateway: "ec.example.edu", Username: "alice",
	}, "secret"); err != nil {
		t.Fatal(err)
	}

	tt := ui.NewTester(View(svc, "127.0.0.1:1080", NetworkOptions{}), 1080, 700)
	defer tt.Close()

	if err := svc.Connect("ec1", ""); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for !tt.HasText("设备绑定确认") {
		tt.Advance(20 * time.Millisecond)
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for confirm modal, texts=%v", tt.Texts())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !tt.HasText("提交申请") {
		t.Fatalf("expected 提交申请 button, texts=%v", tt.Texts())
	}
	if err := tt.Click("提交申请"); err != nil {
		t.Fatalf("click 提交申请: %v", err)
	}
	tt.Advance(50 * time.Millisecond)

	select {
	case ans := <-got:
		if !ans.Confirm {
			t.Fatalf("expected Confirm=true, got %+v", ans)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for confirm answer")
	}
	assertCleanUI(t, tt)
}

func TestForcedPasswordChangeChallengeModal(t *testing.T) {
	got := make(chan vpn.Answer, 1)
	svc, err := app.Open(filepath.Join(t.TempDir(), "config.json"), nil, func(ctx context.Context, _ vpn.Settings, ask func(context.Context, vpn.Challenge) (vpn.Answer, error)) (app.Session, error) {
		ans, err := ask(ctx, vpn.Challenge{
			Kind:                  "password-change",
			CodeKind:              "expired",
			Message:               "EasyConnect 网关要求先修改密码：密码已过期",
			URL:                   "https://ec.example.edu",
			PolicyHint:            "网关要求密码长度至少 8 位",
			CanSkipPasswordChange: true,
			ShowNewUsername:       true,
		})
		if err != nil {
			return nil, err
		}
		got <- ans
		return nil, context.Canceled
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	if err := svc.SaveProfileWithPassword(store.Profile{
		ID: "ec-pwd", Name: "EC 改密", Protocol: store.ProtocolEasyConnect, Gateway: "ec.example.edu", Username: "alice",
	}, "oldpass"); err != nil {
		t.Fatal(err)
	}

	tt := ui.NewTester(View(svc, "127.0.0.1:1080", NetworkOptions{}), 1080, 700)
	defer tt.Close()

	if err := svc.Connect("ec-pwd", ""); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for !tt.HasText("密码已过期") {
		tt.Advance(20 * time.Millisecond)
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for password-change modal, texts=%v", tt.Texts())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !tt.HasText("暂不修改") || !tt.HasText("修改并继续") || !tt.HasText("新账号名") || !tt.HasText("打开网关门户") {
		t.Fatalf("missing expected password-change controls, texts=%v", tt.Texts())
	}

	if err := tt.Click("新账号名"); err != nil {
		t.Fatal(err)
	}
	tt.Type("alice2")
	if err := tt.Click("新密码"); err != nil {
		t.Fatal(err)
	}
	tt.Type("NewPass#1")
	if err := tt.Click("确认新密码"); err != nil {
		t.Fatal(err)
	}
	tt.Type("Mismatch")
	if err := tt.Click("修改并继续"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("两次输入的新密码不一致") {
		t.Fatalf("expected mismatch error, texts=%v", tt.Texts())
	}

	if err := tt.Click("确认新密码"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("NewPass#1")
	if err := tt.Click("修改并继续"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(50 * time.Millisecond)

	select {
	case ans := <-got:
		if ans.NewPassword != "NewPass#1" || ans.NewUsername != "alice2" {
			t.Fatalf("unexpected answer: %+v", ans)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for password-change answer")
	}
	assertCleanUI(t, tt)
}

type testSecrets map[string][]byte

func (m testSecrets) Get(key string) ([]byte, error) { return m[key], nil }
func (m testSecrets) Set(key string, val []byte) error {
	m[key] = append([]byte(nil), val...)
	return nil
}
func (m testSecrets) Delete(key string) error { delete(m, key); return nil }

func TestEditProfileManualChangePasswordModal(t *testing.T) {
	secrets := testSecrets{}
	svc, err := app.Open(filepath.Join(t.TempDir(), "config.json"), secrets, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	var calledWith vpn.PasswordChangeRequest
	svc.SetPasswordChanger(func(_ context.Context, _ vpn.Settings, req vpn.PasswordChangeRequest, _ func(context.Context, vpn.Challenge) (vpn.Answer, error)) error {
		calledWith = req
		return nil
	})
	if err := svc.SaveProfileWithPassword(store.Profile{
		ID: "p-ch", Name: "AT 办公网", Protocol: store.ProtocolATrust, Gateway: "at.example.edu", Method: "auth/psw", Username: "alice", Remember: true,
	}, "saved-old"); err != nil {
		t.Fatal(err)
	}

	tt := ui.NewTester(View(svc, "127.0.0.1:1080", NetworkOptions{}), 1080, 700)
	defer tt.Close()
	tt.Frame()

	if err := tt.Click("编辑"); err != nil {
		t.Fatalf("open edit modal: %v", err)
	}
	tt.Frame()
	if err := tt.Click("修改密码"); err != nil {
		t.Fatalf("open change password modal: %v", err)
	}
	tt.Frame()
	if !tt.HasText("AT 办公网 · aTrust") {
		t.Fatalf("expected change password subtitle, texts=%v", tt.Texts())
	}
	if err := tt.Click("新密码"); err != nil {
		t.Fatal(err)
	}
	tt.Type("NewSecret!1")
	if err := tt.Click("确认新密码"); err != nil {
		t.Fatal(err)
	}
	tt.Type("NewSecret!1")
	if err := tt.Click("确认修改"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for !tt.HasText("密码修改成功") {
		tt.Advance(20 * time.Millisecond)
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for success toast, texts=%v", tt.Texts())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if calledWith.OldPassword != "saved-old" || calledWith.NewPassword != "NewSecret!1" {
		t.Fatalf("unexpected change request: %+v", calledWith)
	}
	gotPW, _ := secrets.Get("p-ch.password")
	if string(gotPW) != "NewSecret!1" {
		t.Fatalf("saved password = %q, want NewSecret!1", string(gotPW))
	}
	assertCleanUI(t, tt)
}
