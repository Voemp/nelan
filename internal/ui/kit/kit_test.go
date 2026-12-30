package kit

import (
	"bytes"
	"strconv"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func assertCleanReactiveGraph(t *testing.T, tt *ui.Tester) {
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

func TestIconsAndThemeLightDark(t *testing.T) {
	icons := []*ui.SVG{
		IconHome, IconApps, IconLogs, IconSettings,
		IconSidebarCollapse, IconSidebarExpand, IconPlus, IconCopy,
		IconCheck, IconRefresh, IconSearch, IconEye, IconEyeOff, IconEdit,
		IconTrash, IconPower, IconLogOut, IconShield,
		IconGlobe, IconServer, IconExternalLink, IconClose,
		IconChevronDown, IconAlert, IconCheckCircle, IconInfo,
		IconBell, IconKey, IconTerminal, IconDownload,
	}
	for i, ic := range icons {
		if ic == nil {
			t.Fatalf("icon %d is nil", i)
		}
	}

	light := LightTheme()
	dark := DarkTheme()
	if light.Dark || !dark.Dark {
		t.Fatalf("unexpected theme Dark flags: light=%v dark=%v", light.Dark, dark.Dark)
	}
	wantLightAccent := style.Hex("#4F80E3")
	wantDarkAccent := style.Hex("#6392F2")
	if light.Accent != wantLightAccent || dark.Accent != wantDarkAccent {
		t.Fatalf("unexpected theme accents: light=%v dark=%v want=(%v,%v)", light.Accent, dark.Accent, wantLightAccent, wantDarkAccent)
	}
	if light.Resolve(Tokens.Accent) != wantLightAccent || dark.Resolve(Tokens.Accent) != wantDarkAccent {
		t.Fatalf("unexpected Tokens.Accent: light=%v dark=%v want=(%v,%v)", light.Resolve(Tokens.Accent), dark.Resolve(Tokens.Accent), wantLightAccent, wantDarkAccent)
	}
	if light.Resolve(Tokens.AccentFg) == wantLightAccent || !Tokens.AccentFg.IsSet() {
		t.Fatalf("expected high-contrast Tokens.AccentFg for soft surfaces, got %v", light.Resolve(Tokens.AccentFg))
	}
	if !Tokens.AccentBorder.IsSet() || light.Resolve(Tokens.AccentBorder) != style.Hex("#BDD3FC") {
		t.Fatalf("unexpected Tokens.AccentBorder: %v", light.Resolve(Tokens.AccentBorder))
	}
	if !Tokens.DangerBorder.IsSet() || light.Resolve(Tokens.DangerBorder) != style.Hex("#FCA5A5") {
		t.Fatalf("unexpected Tokens.DangerBorder: %v", light.Resolve(Tokens.DangerBorder))
	}

	var c *ui.Context
	tt := ui.NewTester(func() {
		c = ui.Current()
		c.SetTheme(LightTheme())
		ui.Column().Style(style.Background(Tokens.WindowBg), style.Padding(16), style.Gap(12)).Children(func() {
			FloatingMainCard(func() {
				Card(func() {
					ui.Row().Style(style.Gap(8)).Children(func() {
						for _, ic := range icons {
							Icon(ic, 16, Tokens.TextPrimary)
						}
					})
					StatusBadge("Connected", ToneSuccess)
					StatusBadge("Connecting", ToneWarning)
					StatusBadge("Error", ToneDanger)
					StatusBadge("Idle", ToneNeutral)
					StatusBadge("Active", ToneAccent)
					StatusBadgeDynamic("Dynamic", func() StatusTone { return ToneAccent })
				})
				EmptyState(IconApps, "No Apps", "Add a profile to get started.", func() {
					Button("Add Profile", WithVariant(ButtonPrimary), WithIcon(IconPlus))
				})
			})
		})
	}, 720, 480)

	// Toggle Light and Dark mode and verify rendering succeeds cleanly.
	tt.SetDark(true)
	c.Post(func() { c.SetTheme(DarkTheme()) })
	tt.Frame()
	if img := tt.Image(); img == nil || img.Bounds().Dx() == 0 {
		t.Fatal("dark mode render produced empty image")
	}

	tt.SetDark(false)
	c.Post(func() { c.SetTheme(LightTheme()) })
	tt.Frame()
	if !tt.HasText("Connected") || !tt.HasText("No Apps") {
		t.Fatalf("missing expected texts in card: %v", tt.Texts())
	}
	assertCleanReactiveGraph(t, tt)
}

func TestButtonAndIconButton(t *testing.T) {
	clicks := 0
	disabled := ui.NewSignal(false)
	label := ui.NewSignal("Save")
	iconClicks := 0

	tt := ui.NewTester(func() {
		ui.Column().Style(style.Padding(16), style.Gap(8)).Children(func() {
			Button(label,
				WithVariant(ButtonPrimary),
				WithSize(SizeMD),
				WithIcon(IconCheck),
				WithDisabled(disabled),
				WithOnClick(func() { clicks++ }),
			)
			Button("Danger", WithVariant(ButtonDanger), WithSize(SizeSM))
			Button("Soft", WithVariant(ButtonSoftAccent), WithSize(SizeLG), WithFullWidth())
			IconButton(IconCopy, "Copy Address", WithOnClick(func() { iconClicks++ }))
		})
	}, 400, 300)

	if err := tt.Click("Save"); err != nil {
		t.Fatalf("click Save: %v", err)
	}
	if clicks != 1 {
		t.Fatalf("clicks = %d, want 1", clicks)
	}

	label.Set("Saved")
	tt.Frame()
	if !tt.HasText("Saved") {
		t.Fatalf("expected reactive label Saved, got %v", tt.Texts())
	}

	disabled.Set(true)
	tt.Frame()
	_ = tt.Click("Saved")
	if clicks != 1 {
		t.Fatalf("disabled button clicked: clicks = %d", clicks)
	}

	if err := tt.Click("Copy Address"); err != nil {
		t.Fatalf("click Copy Address: %v", err)
	}
	if iconClicks != 1 {
		t.Fatalf("iconClicks = %d, want 1", iconClicks)
	}

	assertCleanReactiveGraph(t, tt)
}

func TestSwitchAndControlledSwitch(t *testing.T) {
	direct := ui.NewSignal(false)
	ctrlOn := ui.NewSignal(false)
	ctrlDisabled := ui.NewSignal(false)
	ctrlClicks := 0

	tt := ui.NewTester(func() {
		ui.Column().Style(style.Padding(16), style.Gap(12)).Children(func() {
			Switch(direct, "Auto Connect")
			ControlledSwitch(
				ctrlOn.Get,
				ctrlDisabled.Get,
				func() {
					ctrlClicks++
					// Simulate async success only when explicitly resolved later.
				},
				"System Proxy",
				"proxy-switch",
			)
		})
	}, 400, 240)

	if err := tt.Click("Auto Connect"); err != nil {
		t.Fatalf("click Auto Connect: %v", err)
	}
	tt.Frame()
	if !direct.Peek() {
		t.Fatal("Switch did not toggle direct signal to true")
	}
	tt.Advance(220 * time.Millisecond)

	if err := tt.Click("System Proxy"); err != nil {
		t.Fatalf("click System Proxy: %v", err)
	}
	tt.Frame()
	if ctrlClicks != 1 {
		t.Fatalf("ctrlClicks = %d, want 1", ctrlClicks)
	}
	if ctrlOn.Peek() {
		t.Fatal("ControlledSwitch mutated ctrlOn prematurely")
	}

	ctrlOn.Set(true)
	tt.Frame()
	if !tt.Checked("System Proxy") {
		t.Fatal("ControlledSwitch did not reflect ctrlOn = true")
	}
	tt.Advance(220 * time.Millisecond)

	ctrlDisabled.Set(true)
	tt.Frame()
	_ = tt.Click("System Proxy")
	if ctrlClicks != 1 {
		t.Fatalf("disabled ControlledSwitch fired click: %d", ctrlClicks)
	}

	assertCleanReactiveGraph(t, tt)
}

func TestFormattedSelectScrollsAndKeepsStableValues(t *testing.T) {
	options := make([]string, 20)
	for i := range options {
		options[i] = "id-" + strconv.Itoa(i)
	}
	selected := ui.NewSignal(options[0])
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Padding(12)).Children(func() {
			Select(selected, options, WithSelectWidth(320), WithAriaLabel("Domain"),
				WithSelectFormat(func(id string) (string, string) { return "Office", id }))
		})
	}, 480, 360)
	defer tt.Close()
	if err := tt.Click("Domain"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(220 * time.Millisecond)
	first, ok := tt.Find("Office · id-0")
	if !ok || first.H < 24 {
		t.Fatalf("first option missing or collapsed: %+v", first)
	}
	tt.Scroll(first.Center(), 0, 1000)
	tt.Advance(320 * time.Millisecond)
	if err := tt.Click("Office · id-19"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(220 * time.Millisecond)
	if selected.Peek() != "id-19" || !tt.HasText("Office") || !tt.HasText("id-19") {
		t.Fatalf("wrong value or label: %q, %v", selected.Peek(), tt.Texts())
	}
	assertCleanReactiveGraph(t, tt)
}

func TestSelectAndSelectDynamic(t *testing.T) {
	selected := ui.NewSignal("auth/psw")
	methods := ui.NewSignalFunc([]string{"auth/psw", "auth/sms"}, nil)
	dynSelected := ui.NewSignal("")

	tt := ui.NewTester(func() {
		ui.Column().Style(style.Padding(16), style.Gap(12)).Children(func() {
			Select(selected, []string{"auth/psw", "auth/cas", "auth/oauth2"}, WithAriaLabel("Auth Method"))
			SelectDynamic(dynSelected, methods.Get, WithPlaceholder("Choose method"), WithAriaLabel("Dynamic Method"))
		})
	}, 480, 360)

	if err := tt.Click("Auth Method"); err != nil {
		t.Fatalf("open Select: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	if !tt.HasText("auth/cas") {
		t.Fatalf("expected option auth/cas when popup open, texts=%v", tt.Texts())
	}
	if err := tt.Click("auth/cas"); err != nil {
		t.Fatalf("pick auth/cas: %v", err)
	}
	tt.Advance(220 * time.Millisecond)
	if selected.Peek() != "auth/cas" {
		t.Fatalf("selected = %q, want auth/cas", selected.Peek())
	}

	// Dynamic options change before opening.
	methods.Set([]string{"auth/psw", "auth/totp"})
	if err := tt.Click("Dynamic Method"); err != nil {
		t.Fatalf("open SelectDynamic: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	if !tt.HasText("auth/totp") {
		t.Fatalf("expected dynamic option auth/totp, texts=%v", tt.Texts())
	}
	if err := tt.Click("auth/totp"); err != nil {
		t.Fatalf("pick auth/totp: %v", err)
	}
	tt.Advance(220 * time.Millisecond)
	if dynSelected.Peek() != "auth/totp" {
		t.Fatalf("dynSelected = %q, want auth/totp", dynSelected.Peek())
	}

	assertCleanReactiveGraph(t, tt)
}

func TestSelectMenuHighlightFollowsHoverAndCheckmarkStaysPinned(t *testing.T) {
	selected := ui.NewSignal("Option A")
	options := []string{"Option A", "Option B", "Option C"}
	theme := LightTheme()
	cardBg := theme.Resolve(Tokens.CardBg)
	highlightBg := theme.Resolve(Tokens.AccentSoft)

	tt := ui.NewTester(func() {
		ui.Current().SetTheme(theme)
		ui.Column().Style(style.Background(Tokens.WindowBg), style.Padding(16), style.Gap(12)).Children(func() {
			Select(selected, options, WithAriaLabel("Choice"))
		})
	}, 420, 320)

	absDiff := func(a, b uint8) int {
		if a > b {
			return int(a - b)
		}
		return int(b - a)
	}
	closeColor := func(gotR, gotG, gotB uint8, want style.Color) bool {
		return absDiff(gotR, want.R) <= 4 && absDiff(gotG, want.G) <= 4 && absDiff(gotB, want.B) <= 4
	}
	inspectOption := func(opt string) (highlighted bool, hasCheck bool, bgR, bgG, bgB uint8, inkCount int) {
		t.Helper()
		r, ok := tt.Find(opt)
		if !ok || r.W <= 0 || r.H <= 0 {
			t.Fatalf("tt.Find(%q) = (%+v, %v), want valid bounds", opt, r, ok)
		}
		img := tt.Image()
		// Sample background near the right padding edge inside the option pill.
		bgX := int(r.X + r.W - 6)
		bgY := int(r.Y + r.H/2)
		px := img.RGBAAt(bgX, bgY)
		bgR, bgG, bgB = px.R, px.G, px.B
		isHi := closeColor(px.R, px.G, px.B, highlightBg)
		isDef := closeColor(px.R, px.G, px.B, cardBg)
		if !isHi && !isDef {
			t.Fatalf("option %q bg pixel at (%d,%d) = rgb(%d,%d,%d), want highlight=%v or default=%v",
				opt, bgX, bgY, px.R, px.G, px.B, highlightBg, cardBg)
		}
		highlighted = isHi

		// Scan the leading 14x14 checkmark slot (left padding is 10 DIPs).
		x0 := int(r.X) + 10
		y0 := int(r.Y+r.H/2) - 7
		for y := y0; y < y0+14; y++ {
			for x := x0; x < x0+14; x++ {
				sp := img.RGBAAt(x, y)
				if absDiff(sp.R, bgR)+absDiff(sp.G, bgG)+absDiff(sp.B, bgB) > 40 {
					inkCount++
				}
			}
		}
		hasCheck = inkCount >= 8
		return highlighted, hasCheck, bgR, bgG, bgB, inkCount
	}
	assertMenuState := func(step, wantHi, wantCheck string) {
		t.Helper()
		for _, opt := range options {
			hi, chk, r, g, b, ink := inspectOption(opt)
			if hi != (opt == wantHi) {
				t.Fatalf("%s: option %q highlighted=%v (rgb=%d,%d,%d), want %v (active=%q)",
					step, opt, hi, r, g, b, opt == wantHi, wantHi)
			}
			if chk != (opt == wantCheck) {
				t.Fatalf("%s: option %q hasCheckmark=%v (ink=%d), want %v (selected=%q)",
					step, opt, chk, ink, opt == wantCheck, wantCheck)
			}
		}
	}

	if err := tt.Click("Choice"); err != nil {
		t.Fatalf("open Select: %v", err)
	}
	tt.Advance(220 * time.Millisecond)
	assertMenuState("initial open", "Option A", "Option A")

	if err := tt.Hover("Option B"); err != nil {
		t.Fatalf("hover Option B: %v", err)
	}
	tt.Advance(220 * time.Millisecond)
	assertMenuState("hover Option B", "Option B", "Option A")

	if err := tt.Hover("Option C"); err != nil {
		t.Fatalf("hover Option C: %v", err)
	}
	tt.Advance(220 * time.Millisecond)
	assertMenuState("hover Option C", "Option C", "Option A")

	// Keyboard navigation moves highlight cleanly without moving the checkmark.
	tt.Key(0, ui.KeyUp)
	tt.Advance(220 * time.Millisecond)
	assertMenuState("KeyUp to Option B", "Option B", "Option A")

	tt.Key(0, ui.KeyDown)
	tt.Advance(220 * time.Millisecond)
	assertMenuState("KeyDown to Option C", "Option C", "Option A")

	// Clicking Option C selects it and closes the popup.
	if err := tt.Click("Option C"); err != nil {
		t.Fatalf("click Option C: %v", err)
	}
	tt.Advance(220 * time.Millisecond)
	if selected.Peek() != "Option C" {
		t.Fatalf("selected = %q, want Option C", selected.Peek())
	}
	if tt.HasText("Option B") {
		t.Fatalf("expected popup to close after clicking Option C, texts=%v", tt.Texts())
	}

	// Re-opening starts with Option C both highlighted and checked, Escape closes cleanly.
	if err := tt.Click("Choice"); err != nil {
		t.Fatalf("re-open Select: %v", err)
	}
	tt.Advance(220 * time.Millisecond)
	assertMenuState("re-open on Option C", "Option C", "Option C")

	tt.Key(0, ui.KeyEscape)
	tt.Advance(220 * time.Millisecond)
	if tt.HasText("Option B") {
		t.Fatalf("expected popup to close on Escape, texts=%v", tt.Texts())
	}
	if selected.Peek() != "Option C" {
		t.Fatalf("selected after Escape = %q, want Option C", selected.Peek())
	}

	assertCleanReactiveGraph(t, tt)
}

func TestTabsSelectionAnimationAndDynamicChanges(t *testing.T) {
	selected := ui.NewSignal("a")
	items := ui.NewSignalFunc([]TabItem{
		{ID: "a", Label: "Campus"},
		{ID: "b", Label: "Library", Badge: "3"},
		{ID: "c", Label: "Lab"},
	}, nil)

	tt := ui.NewTester(func() {
		ui.Column().Style(style.Padding(16), style.Gap(12), style.Width(style.Fill)).Children(func() {
			Tabs(selected, items.Get, WithAriaLabel("Profiles"))
		})
	}, 500, 200)

	if !tt.Checked("Campus") {
		t.Fatal("initial tab Campus should be checked")
	}

	if err := tt.Click("Library"); err != nil {
		t.Fatalf("click Library tab: %v", err)
	}
	tt.Frame()
	if selected.Peek() != "b" || !tt.Checked("Library") {
		t.Fatalf("selected = %q, checked(Library)=%v", selected.Peek(), tt.Checked("Library"))
	}
	// Mid-flight animation should request frames.
	tt.Advance(80 * time.Millisecond)
	if !tt.FrameRequested() {
		t.Fatal("expected sliding tab pill to request animation frames mid-transition")
	}
	// Finish 200ms transition.
	tt.Advance(160 * time.Millisecond)
	if tt.FrameRequested() {
		t.Fatal("expected sliding tab pill to settle with no more frames requested")
	}

	// Dynamic add/remove/rename of tabs should not panic or break.
	items.Set([]TabItem{
		{ID: "b", Label: "Library Pro", Badge: "5"},
		{ID: "d", Label: "Remote"},
	})
	tt.Frame()
	tt.Advance(240 * time.Millisecond)
	if !tt.HasText("Library Pro") || !tt.HasText("Remote") {
		t.Fatalf("expected updated tab labels, got %v", tt.Texts())
	}

	// ReduceMotion selects immediately without position/pill motion.
	tt.SetReduceMotion(true)
	if err := tt.Click("Remote"); err != nil {
		t.Fatalf("click Remote tab: %v", err)
	}
	tt.Frame()
	if selected.Peek() != "d" || !tt.Checked("Remote") {
		t.Fatalf("selected = %q, checked=%v; want d/true", selected.Peek(), tt.Checked("Remote"))
	}
	tt.Advance(200 * time.Millisecond)
	if tt.FrameRequested() {
		t.Fatal("expected tabs to be settled after color transition")
	}

	assertCleanReactiveGraph(t, tt)
}

func TestTabsSelectionPreservesWidthAndRendersBold(t *testing.T) {
	cases := []struct {
		name      string
		fullWidth bool
		size      ButtonSize
		items     []TabItem
	}{
		{
			name:      "auto-width mixed CJK ASCII and badges",
			fullWidth: false,
			size:      SizeMD,
			items: []TabItem{
				{ID: "yaml", Label: "YAML 覆写"},
				{ID: "js", Label: "JS 脚本", Badge: "2"},
				{ID: "rules", Label: "规则集"},
				{ID: "overview", Label: "Overview"},
				{ID: "settings", Label: "Settings", Badge: "9+"},
			},
		},
		{
			name:      "full-width mixed CJK ASCII and badges",
			fullWidth: true,
			size:      SizeMD,
			items: []TabItem{
				{ID: "overview", Label: "Overview"},
				{ID: "yaml", Label: "YAML 覆写", Badge: "3"},
				{ID: "js", Label: "JS 脚本"},
				{ID: "settings", Label: "Settings"},
			},
		},
		{
			name:      "auto-width small size",
			fullWidth: false,
			size:      SizeSM,
			items: []TabItem{
				{ID: "rules", Label: "规则集"},
				{ID: "yaml", Label: "YAML 覆写"},
				{ID: "settings", Label: "Settings"},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			selected := ui.NewSignal(tc.items[0].ID)
			items := ui.NewSignalFunc(tc.items, nil)

			var opts []TabsOption
			opts = append(opts, WithTabSize(tc.size), WithAriaLabel("Test Tabs"))
			if tc.fullWidth {
				opts = append(opts, WithFullWidth())
			}

			var c *ui.Context
			tt := ui.NewTester(func() {
				c = ui.Current()
				c.SetTheme(LightTheme())
				ui.Column().Style(style.Padding(16), style.Width(style.Fill)).Children(func() {
					Tabs(selected, items.Get, opts...)
				})
			}, 720, 160)

			// Verify accessibility tree contains only the expected RoleTab items without leaked sizer text.
			var accessTabs []ui.AccessInfo
			for _, a := range tt.AccessAll() {
				if a.Role == ui.RoleTab {
					accessTabs = append(accessTabs, a)
				}
			}
			if len(accessTabs) != len(tc.items) {
				t.Fatalf("RoleTab count = %d, want %d (all=%+v)", len(accessTabs), len(tc.items), tt.AccessAll())
			}

			trackInfo, ok := tt.AccessByRole(ui.RoleTabList, "")
			if !ok {
				t.Fatal("missing RoleTabList in accessibility tree")
			}
			baseTrack := trackInfo.Bounds
			baseTabs := make(map[string]ui.Rect, len(tc.items))
			baseFind := make(map[string]ui.Rect, len(tc.items))
			for _, it := range tc.items {
				info, ok := tt.AccessByRole(ui.RoleTab, it.Label)
				if !ok {
					t.Fatalf("missing RoleTab %q in accessibility tree", it.Label)
				}
				baseTabs[it.Label] = info.Bounds
				fb, ok := tt.Find(it.Label)
				if !ok {
					t.Fatalf("tt.Find(%q) failed", it.Label)
				}
				baseFind[it.Label] = fb
			}

			// Measure normalized glyph ink coverage in the text-only region of tab[0] when selected vs unselected.
			tabInkCoverage := func(bounds ui.Rect, selected bool) float64 {
				img := tt.Image()
				theme := LightTheme()
				var bgCol, fgCol style.Color
				if selected {
					bgCol = theme.Resolve(Tokens.TabPillBg)
					fgCol = theme.Resolve(Tokens.TextPrimary)
				} else {
					bgCol = theme.Resolve(Tokens.TabTrackBg)
					fgCol = theme.Resolve(Tokens.TextMuted)
				}
				lum := func(r, g, b uint8) float64 {
					return 0.2126*float64(r) + 0.7152*float64(g) + 0.0722*float64(b)
				}
				bgLum := lum(bgCol.R, bgCol.G, bgCol.B)
				fgLum := lum(fgCol.R, fgCol.G, fgCol.B)
				denom := bgLum - fgLum
				if denom <= 0 {
					t.Fatalf("unexpected luminance contrast: bg=%v fg=%v", bgLum, fgLum)
				}
				// Inset by 3px vertically/horizontally to skip pill border/shadow.
				x0 := int(bounds.X) + 3
				x1 := int(bounds.X+bounds.W) - 3
				y0 := int(bounds.Y) + 3
				y1 := int(bounds.Y+bounds.H) - 3
				var sum float64
				for y := y0; y < y1; y++ {
					for x := x0; x < x1; x++ {
						px := img.RGBAAt(x, y)
						cov := (bgLum - lum(px.R, px.G, px.B)) / denom
						if cov > 0.05 {
							if cov > 1 {
								cov = 1
							}
							sum += cov
						}
					}
				}
				return sum
			}

			// Move pointer away so hover state doesn't interfere with ink comparison.
			tt.MoveTo(ui.Point{X: 2, Y: 2})
			tt.Advance(240 * time.Millisecond)
			firstLabel := tc.items[0].Label
			selectedInk := tabInkCoverage(baseTabs[firstLabel], true)

			// Click through every tab in reverse then back to first, asserting 0px bounds shift everywhere.
			order := make([]TabItem, 0, len(tc.items))
			for i := len(tc.items) - 1; i >= 0; i-- {
				order = append(order, tc.items[i])
			}
			var unselectedInk float64
			for _, active := range order {
				if err := tt.Click(active.Label); err != nil {
					t.Fatalf("click tab %q: %v", active.Label, err)
				}
				tt.MoveTo(ui.Point{X: 2, Y: 2})
				tt.Advance(240 * time.Millisecond)

				if selected.Peek() != active.ID {
					t.Fatalf("after clicking %q: selected = %q, want %q", active.Label, selected.Peek(), active.ID)
				}
				if !tt.Checked(active.Label) {
					t.Fatalf("after clicking %q: tt.Checked(%q) = false", active.Label, active.Label)
				}

				curTrack, ok := tt.AccessByRole(ui.RoleTabList, "")
				if !ok {
					t.Fatal("missing RoleTabList after tab switch")
				}
				if curTrack.Bounds != baseTrack {
					t.Fatalf("after clicking %q: track bounds changed from %+v to %+v", active.Label, baseTrack, curTrack.Bounds)
				}

				for _, it := range tc.items {
					info, ok := tt.AccessByRole(ui.RoleTab, it.Label)
					if !ok {
						t.Fatalf("missing RoleTab %q after clicking %q", it.Label, active.Label)
					}
					wantSel := it.ID == active.ID
					if info.Selected != wantSel {
						t.Fatalf("after clicking %q: RoleTab %q Selected=%v, want %v", active.Label, it.Label, info.Selected, wantSel)
					}
					if info.Bounds != baseTabs[it.Label] {
						t.Fatalf("after clicking %q: tab %q bounds shifted from %+v to %+v", active.Label, it.Label, baseTabs[it.Label], info.Bounds)
					}
					fb, ok := tt.Find(it.Label)
					if !ok {
						t.Fatalf("tt.Find(%q) failed after clicking %q", it.Label, active.Label)
					}
					if fb != baseFind[it.Label] {
						t.Fatalf("after clicking %q: tt.Find(%q) shifted from %+v to %+v", active.Label, it.Label, baseFind[it.Label], fb)
					}
				}

				if active.ID != tc.items[0].ID && unselectedInk == 0 {
					unselectedInk = tabInkCoverage(baseTabs[firstLabel], false)
				}
			}

			if unselectedInk <= 0 || selectedInk <= unselectedInk {
				t.Fatalf("expected selected tab %q to render bolder (more ink): selectedInk=%.2f unselectedInk=%.2f", firstLabel, selectedInk, unselectedInk)
			}

			assertCleanReactiveGraph(t, tt)
		})
	}
}

func TestPasswordToggleKeepsFocusSelectionAndSubmit(t *testing.T) {
	value := ui.NewSignal("ab中文cd")
	confirm := ui.NewSignal("confirm")
	submits := 0
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(320), style.Padding(16), style.Gap(12)).Children(func() {
			TextField(value, WithLabel("新密码"), WithPassword(true), WithFullWidth(),
				WithOnSubmit(func() { submits++ }))
			TextField(confirm, WithLabel("确认新密码"), WithPassword(true), WithFullWidth())
		})
	}, 380, 240)
	defer tt.Close()
	if err := tt.Click("新密码"); err != nil {
		t.Fatal(err)
	}
	check := func(masked bool) {
		t.Helper()
		field, ok := tt.AccessByRole(ui.RoleTextField, "新密码")
		if !ok || field.Password != masked || tt.TextInputState().Traits.Secure != masked || !tt.Focused("新密码") {
			t.Fatalf("expected focused input with masked=%v, got %+v", masked, field)
		}
		if masked && field.Value != "" || !masked && field.Value != value.Peek() {
			t.Fatal("text exposed in the wrong visibility mode")
		}
		other, ok := tt.AccessByRole(ui.RoleTextField, "确认新密码")
		if !ok || !other.Password || other.Value != "" || confirm.Peek() != "confirm" {
			t.Fatal("toggling one password affected its confirmation")
		}
	}
	check(true)
	tt.Key(0, ui.KeyEnd)
	tt.Key(ui.Shift, ui.KeyLeft)
	tt.Key(ui.Shift, ui.KeyLeft)
	if err := tt.Click("显示新密码"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(150 * time.Millisecond)
	check(false)
	tt.Type("12")
	if value.Peek() != "ab中文12" {
		t.Fatalf("the reveal button moved the selection: %q", value.Peek())
	}
	if err := tt.Click("隐藏新密码"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(150 * time.Millisecond)
	check(true)
	tt.Key(0, ui.KeyEnter)
	if submits != 1 || value.Peek() != "ab中文12" {
		t.Fatalf("unexpected submits=%d or changed value", submits)
	}
	tt.Key(0, ui.KeyTab)
	if !tt.Focused("显示新密码") {
		t.Fatal("visibility button is not keyboard reachable")
	}
	tt.Key(0, ui.KeyBackspace)
	if value.Peek() != "ab中文12" {
		t.Fatal("editing keys on the eye changed the password")
	}
	tt.Key(0, ui.KeySpace)
	if !tt.Focused("隐藏新密码") || submits != 1 {
		t.Fatal("Space did not reveal the field independently of form submission")
	}
	tt.Key(0, ui.KeyEnter)
	if !tt.Focused("显示新密码") || submits != 1 {
		t.Fatalf("Enter on the eye should only hide the field: submits=%d, controls=%v", submits, tt.Texts())
	}
	assertCleanReactiveGraph(t, tt)
}

func TestPasswordToggleLayout(t *testing.T) {
	for _, size := range []ControlSize{SizeSM, SizeMD, SizeLG} {
		value := ui.NewSignal("long-password-0123456789-long-password")
		tt := ui.NewTester(func() {
			ui.Column().Style(style.Width(148)).Children(func() {
				TextField(value, WithPassword(true), WithInputSize(size), WithLeadingIcon(IconKey),
					WithLabel("密码"), WithFullWidth())
			})
		}, 240, 120)
		if err := tt.Click("密码"); err != nil {
			t.Fatal(err)
		}
		tt.Key(0, ui.KeyEnd)
		for _, label := range []string{"显示密码", "隐藏密码"} {
			tt.Advance(200 * time.Millisecond)
			field, ok := tt.AccessByRole(ui.RoleTextField, "密码")
			button, found := tt.AccessByRole(ui.RoleButton, label)
			r, b := field.Bounds, button.Bounds
			if !ok || !found || r.H != ControlHeight(size) || b.H != r.H || b.W != b.H ||
				b.Y != r.Y || b.X+b.W != r.X+r.W {
				t.Fatalf("size=%v field=%+v eye=%+v", size, r, b)
			}
			caret := tt.TextInputState().Caret
			if float32(caret.X+caret.W) > b.X || float32(caret.X) < r.X {
				t.Fatalf("size=%v caret=%+v overlaps eye=%+v or leaves input=%+v", size, caret, b, r)
			}
			if err := tt.Click(label); err != nil {
				t.Fatal(err)
			}
			tt.SetDark(true)
		}
		assertCleanReactiveGraph(t, tt)
		tt.Close()
	}
}

func TestPasswordToggleTracksModeAndDisabledState(t *testing.T) {
	secret := ui.NewSignal("value")
	password := ui.NewSignal(true)
	disabled := ui.NewSignal(false)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Padding(16), style.Gap(10)).Children(func() {
			TextField(secret, WithLabel("安全码"), WithPassword(password), WithDisabled(disabled))
			TextField(ui.NewSignal("123"), WithLabel("验证码"), WithPassword(false))
			TextField(ui.NewSignal("alice"), WithLabel("账号"))
		})
	}, 360, 300)
	defer tt.Close()
	if tt.HasText("显示验证码") || tt.HasText("显示账号") {
		t.Fatal("plain fields got a password button")
	}
	disabled.Set(true)
	tt.Frame()
	button, ok := tt.AccessByRole(ui.RoleButton, "显示安全码")
	if !ok || !button.Disabled {
		t.Fatalf("disabled field did not disable its eye: %+v", button)
	}
	tt.ClickAt(button.Bounds.Center())
	if field, _ := tt.AccessByRole(ui.RoleTextField, "安全码"); !field.Password {
		t.Fatal("disabled field was revealed")
	}
	disabled.Set(false)
	tt.Frame()
	if err := tt.Click("显示安全码"); err != nil {
		t.Fatal(err)
	}
	password.Set(false)
	tt.Frame()
	if field, _ := tt.AccessByRole(ui.RoleTextField, "安全码"); field.Password || tt.HasText("隐藏安全码") || tt.HasText("显示安全码") {
		t.Fatalf("password mode off, got %+v", field)
	}
	password.Set(true)
	tt.Frame()
	if field, _ := tt.AccessByRole(ui.RoleTextField, "安全码"); !field.Password || !tt.HasText("显示安全码") || secret.Peek() != "value" {
		t.Fatal("password mode did not reset to hidden")
	}
	assertCleanReactiveGraph(t, tt)
}

func TestTextFieldAndCheckbox(t *testing.T) {
	val := ui.NewSignal("")
	secret := ui.NewSignal("1234")
	errSig := ui.NewSignal("")
	checked := ui.NewSignal(false)
	submitted := 0

	tt := ui.NewTester(func() {
		ui.Column().Style(style.Padding(16), style.Gap(12), style.Width(320)).Children(func() {
			TextField(val,
				WithLabel("Gateway"),
				WithPlaceholder("https://vpn.example.edu"),
				WithLeadingIcon(IconGlobe),
				WithError(errSig),
				WithKey("gateway-input"),
				WithFullWidth(),
				WithOnSubmit(func() { submitted++ }),
			)
			TextField(secret,
				WithLabel("PIN"),
				WithPassword(true),
				WithReadOnly(true),
			)
			Checkbox(checked, "Remember password", "remember-box")
		})
	}, 400, 300)

	if err := tt.Click("Gateway"); err != nil {
		t.Fatalf("click Gateway input: %v", err)
	}
	tt.Type("vpn.test")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if val.Peek() != "vpn.test" {
		t.Fatalf("val = %q, want vpn.test", val.Peek())
	}
	if submitted != 1 {
		t.Fatalf("submitted = %d, want 1", submitted)
	}

	errSig.Set("Invalid URL")
	tt.Frame()
	if !tt.HasText("Invalid URL") {
		t.Fatalf("expected error text, got %v", tt.Texts())
	}

	if err := tt.Click("Remember password"); err != nil {
		t.Fatalf("click checkbox: %v", err)
	}
	tt.Frame()
	if !checked.Peek() {
		t.Fatal("checkbox did not toggle checked")
	}

	assertCleanReactiveGraph(t, tt)
}

func TestModalAndModalFor(t *testing.T) {
	open := ui.NewSignal(false)
	locked := ui.NewSignal(false)
	item := ui.NewSignal("")

	tt := ui.NewTester(func() {
		ui.Column().Style(style.Padding(16), style.Gap(8)).Children(func() {
			Button("Open Modal", WithOnClick(func() { open.Set(true) }))
			Button("Edit Item", WithOnClick(func() { item.Set("Profile A") }))
		})
		Modal(open, 360, func(panel ui.Element) {
			ui.Text("Confirm Action")
			Button("Close Modal", WithOnClick(func() { open.Set(false) }))
		}, WithModalLocked(locked), WithModalTitle("Confirm"))
		ModalFor(item, 360, func(v string, panel ui.Element) {
			ui.Text("Editing " + v)
			Button("Done", WithOnClick(func() { item.Set("") }))
		})
	}, 600, 400)

	if err := tt.Click("Open Modal"); err != nil {
		t.Fatalf("click Open Modal: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	if !tt.HasText("Confirm Action") {
		t.Fatalf("modal content not visible: %v", tt.Texts())
	}

	// Escape closes unlocked modal.
	tt.Key(0, ui.KeyEscape)
	tt.Advance(250 * time.Millisecond)
	if open.Peek() {
		t.Fatal("Escape should close unlocked modal")
	}

	// Locked modal refuses Escape.
	locked.Set(true)
	open.Set(true)
	tt.Advance(250 * time.Millisecond)
	tt.Key(0, ui.KeyEscape)
	tt.Advance(50 * time.Millisecond)
	if !open.Peek() {
		t.Fatal("locked modal should stay open on Escape")
	}
	locked.Set(false)
	if err := tt.Click("Close Modal"); err != nil {
		t.Fatalf("click Close Modal: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	if open.Peek() {
		t.Fatal("Close Modal button should close modal")
	}

	// ModalFor opens for non-zero value and closes when cleared.
	if err := tt.Click("Edit Item"); err != nil {
		t.Fatalf("click Edit Item: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	if !tt.HasText("Editing Profile A") {
		t.Fatalf("ModalFor content missing: %v", tt.Texts())
	}
	item.Set("Profile B")
	tt.Advance(300 * time.Millisecond)
	if item.Peek() != "Profile B" || !tt.HasText("Editing Profile B") || tt.HasText("Editing Profile A") {
		t.Fatalf("switching items lost the new dialog: item=%q texts=%v", item.Peek(), tt.Texts())
	}
	if err := tt.Click("Done"); err != nil {
		t.Fatalf("click Done: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	if item.Peek() != "" {
		t.Fatalf("item = %q, want empty", item.Peek())
	}

	assertCleanReactiveGraph(t, tt)
}

func TestToastViewportAndAutoDismiss(t *testing.T) {
	tt := ui.NewTester(func() {
		c := ui.Current()
		MountToastViewport()
		ui.Column().Style(style.Padding(16), style.Gap(8)).Children(func() {
			Button("Show Success", WithOnClick(func() { ToastSuccess(c, "Connected") }))
			Button("Show Error", WithOnClick(func() { ToastError(c, "Auth failed") }))
			Button("Show Info", WithOnClick(func() { ToastInfo(c, "Checking") }))
			Button("Show Warning", WithOnClick(func() { ToastWarning(c, "Expiring") }))
		})
	}, 640, 420)

	if err := tt.Click("Show Success"); err != nil {
		t.Fatalf("click Show Success: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	if !tt.HasText("Connected") {
		t.Fatalf("expected toast text Connected, got %v", tt.Texts())
	}

	// Auto-dismiss after default 4s timeout + exit animation.
	tt.Advance(4500 * time.Millisecond)
	if tt.HasText("Connected") {
		t.Fatalf("expected toast to auto-dismiss after timeout, texts=%v", tt.Texts())
	}

	if err := tt.Click("Show Error"); err != nil {
		t.Fatalf("click Show Error: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	if !tt.HasText("Auth failed") {
		t.Fatalf("expected error toast text, got %v", tt.Texts())
	}

	assertCleanReactiveGraph(t, tt)
}

func TestToastCloseButtonCenteredAndDismisses(t *testing.T) {
	theme := LightTheme()
	hoverBg := theme.Resolve(Tokens.ControlHover)

	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(theme)
		MountToastViewport()
		ui.Column().Style(style.Padding(16), style.Gap(8)).Children(func() {
			Button("Show Info", WithOnClick(func() { ToastInfo(c, "Checking") }))
		})
	}, 640, 420)

	if err := tt.Click("Show Info"); err != nil {
		t.Fatalf("click Show Info: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	if !tt.HasText("Checking") {
		t.Fatalf("expected toast text Checking, got %v", tt.Texts())
	}

	if err := tt.Hover("关闭"); err != nil {
		t.Fatalf("hover 关闭: %v", err)
	}
	tt.Advance(200 * time.Millisecond)

	btnInfo, ok := tt.AccessByRole(ui.RoleButton, "关闭")
	if !ok {
		t.Fatal("missing RoleButton 关闭 in accessibility tree")
	}
	btnRect, ok := tt.Find("关闭")
	if !ok {
		t.Fatal("tt.Find(关闭) failed")
	}
	if btnRect.W != 26 || btnRect.H != 26 || btnInfo.Bounds != btnRect {
		t.Fatalf("close button bounds = %+v (access=%+v), want 26x26", btnRect, btnInfo.Bounds)
	}

	img := tt.Image()
	x0, y0 := int(btnRect.X), int(btnRect.Y)
	x1, y1 := int(btnRect.X+btnRect.W), int(btnRect.Y+btnRect.H)

	absDiff := func(a, b uint8) int {
		if a > b {
			return int(a - b)
		}
		return int(b - a)
	}
	lum := func(r, g, b uint8) float64 {
		return 0.2126*float64(r) + 0.7152*float64(g) + 0.0722*float64(b)
	}
	hoverLum := lum(hoverBg.R, hoverBg.G, hoverBg.B)

	// Verify hover background is painted at the symmetric edge midpoints of the 26x26 button.
	edgePoints := [][2]int{
		{x0 + int(btnRect.W/2), y0 + 2},
		{x0 + int(btnRect.W/2), y1 - 3},
		{x0 + 2, y0 + int(btnRect.H/2)},
		{x1 - 3, y0 + int(btnRect.H/2)},
	}
	for _, pt := range edgePoints {
		px := img.RGBAAt(pt[0], pt[1])
		if absDiff(px.R, hoverBg.R) > 4 || absDiff(px.G, hoverBg.G) > 4 || absDiff(px.B, hoverBg.B) > 4 {
			t.Fatalf("close button hover bg at (%d,%d) = rgb(%d,%d,%d), want %v",
				pt[0], pt[1], px.R, px.G, px.B, hoverBg)
		}
	}

	// Find the bounding box of rendered IconClose glyph ink inside the 26x26 button.
	minX, minY := x1, y1
	maxX, maxY := x0-1, y0-1
	inkPixels := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			px := img.RGBAAt(x, y)
			if hoverLum-lum(px.R, px.G, px.B) > 25 {
				inkPixels++
				if x < minX {
					minX = x
				}
				if x > maxX {
					maxX = x
				}
				if y < minY {
					minY = y
				}
				if y > maxY {
					maxY = y
				}
			}
		}
	}
	if inkPixels < 12 {
		t.Fatalf("expected rendered IconClose ink pixels inside %+v, got %d", btnRect, inkPixels)
	}

	leftMargin := minX - x0
	rightMargin := (x1 - 1) - maxX
	topMargin := minY - y0
	bottomMargin := (y1 - 1) - maxY
	if abs := leftMargin - rightMargin; abs < -1 || abs > 1 {
		t.Fatalf("IconClose not horizontally centered in 26x26 close button: leftMargin=%d rightMargin=%d (ink=[%d..%d] in [%d..%d))",
			leftMargin, rightMargin, minX, maxX, x0, x1)
	}
	if abs := topMargin - bottomMargin; abs < -1 || abs > 1 {
		t.Fatalf("IconClose not vertically centered in 26x26 close button: topMargin=%d bottomMargin=%d (ink=[%d..%d] in [%d..%d))",
			topMargin, bottomMargin, minY, maxY, y0, y1)
	}

	if err := tt.Click("关闭"); err != nil {
		t.Fatalf("click 关闭: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	if tt.HasText("Checking") {
		t.Fatalf("expected toast to dismiss after clicking 关闭, texts=%v", tt.Texts())
	}

	assertCleanReactiveGraph(t, tt)
}

func TestToastLeavesFooterActionsReachable(t *testing.T) {
	pressed := false
	tt := ui.NewTester(func() {
		c := ui.Current()
		MountToastViewport(style.Bottom(88))
		ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			Button("提交预览", WithStyle(style.Position(style.Absolute), style.Bottom(18), style.Right(24)),
				WithOnClick(func() { pressed = true }))
		})
		c.Post(func() {
			ToastSuccess(c, "选择已更新")
			ToastInfo(c, "已恢复原选择")
			ToastWarning(c, "请检查授权")
		})
	}, 840, 560)
	defer tt.Close()
	tt.Advance(300 * time.Millisecond)
	if !tt.HasText("请检查授权") {
		t.Fatal("toast stack missing")
	}
	if err := tt.Click("提交预览"); err != nil || !pressed {
		t.Fatalf("notifications intercepted footer action: %v", err)
	}
	assertCleanReactiveGraph(t, tt)
}

func TestUniformButtonAndBadgeHeights(t *testing.T) {
	checkButtons := func(sz ButtonSize, wantH float32) {
		t.Helper()
		var els []ui.Element
		tt := ui.NewTester(func() {
			ui.Row().Style(style.Padding(12), style.Gap(8), style.Align(style.Center)).Children(func() {
				els = append(els,
					Button("Primary", WithVariant(ButtonPrimary), WithSize(sz)),
					Button("Secondary", WithVariant(ButtonSecondary), WithSize(sz), WithIcon(IconEdit)),
					Button("Soft", WithVariant(ButtonSoftAccent), WithSize(sz), WithIcon(IconPower)),
					Button("Danger", WithVariant(ButtonDanger), WithSize(sz)),
					Button("DangerOutline", WithVariant(ButtonDangerOutline), WithSize(sz)),
					Button("Ghost", WithVariant(ButtonGhost), WithSize(sz)),
					IconButton(IconTrash, "Delete", WithSize(sz)),
					IconButton(IconCopy, "Copy", WithVariant(ButtonSecondary), WithSize(sz)),
				)
			})
		}, 760, 120)

		for i, el := range els {
			h := el.LayoutBounds().H
			if h != wantH {
				t.Fatalf("size=%v button[%d] height = %v, want %v", sz, i, h, wantH)
			}
		}
		assertCleanReactiveGraph(t, tt)
	}

	checkButtons(SizeSM, 32)
	checkButtons(SizeMD, 36)
	checkButtons(SizeLG, 40)

	var badges []ui.Element
	tt := ui.NewTester(func() {
		ui.Row().Style(style.Padding(12), style.Gap(8), style.Align(style.Center)).Children(func() {
			badges = append(badges,
				StatusBadge("已连接", ToneSuccess),
				StatusBadgeDynamic("连接中", func() StatusTone { return ToneWarning }),
				StatusBadgeLoading("待机", func() StatusTone { return ToneNeutral }, func() bool { return false }),
				Badge("开机自启", ToneAccent),
				Badge("4 个应用", ToneNeutral),
			)
		})
	}, 600, 100)

	for i, b := range badges {
		h := b.LayoutBounds().H
		if h != 22 {
			t.Fatalf("badge[%d] height = %v, want 22", i, h)
		}
	}
	assertCleanReactiveGraph(t, tt)
}

func TestStatusBadgeDynamicNoContinuousFrames(t *testing.T) {
	tone := ui.NewSignal(ToneNeutral)

	tt := ui.NewTester(func() {
		ui.Row().Style(style.Padding(16), style.Gap(12), style.Align(style.Center)).Children(func() {
			StatusBadgeDynamic("动态状态", tone.Get)
			StatusBadgeDynamic("静态成功", func() StatusTone { return ToneSuccess })
			StatusBadgeDynamic("静态告警", func() StatusTone { return ToneWarning })
		})
	}, 420, 120)

	for _, next := range []StatusTone{ToneNeutral, ToneSuccess, ToneWarning, ToneDanger, ToneAccent} {
		tone.Set(next)
		tt.Frame()
		tt.Advance(64 * time.Millisecond)
		if tt.FrameRequested() {
			t.Fatalf("StatusBadgeDynamic in tone %v must not request continuous frames", next)
		}
		if img := tt.Image(); img == nil || img.Bounds().Dx() == 0 {
			t.Fatalf("StatusBadgeDynamic in tone %v produced empty image", next)
		}
	}

	assertCleanReactiveGraph(t, tt)
}

func TestSpinnerAnimationAndReduceMotion(t *testing.T) {
	var sp ui.Element
	tt := ui.NewTester(func() {
		ui.Row().Style(style.Padding(16), style.Align(style.Center)).Children(func() {
			sp = Spinner(16, Tokens.Accent)
		})
	}, 120, 120)

	info, ok := tt.AccessByRole(ui.RoleProgress, "")
	if !ok {
		t.Fatal("missing RoleProgress for Spinner")
	}
	if b := sp.LayoutBounds(); b.W != 16 || b.H != 16 || info.Bounds != b {
		t.Fatalf("spinner bounds = %+v (access=%+v), want 16x16", b, info.Bounds)
	}
	if !tt.FrameRequested() {
		t.Fatal("expected active Spinner to request animation frames when ReduceMotion=false")
	}

	snap := func() []byte {
		img := tt.Image()
		b := sp.Bounds()
		x0, y0 := int(b.X), int(b.Y)
		x1, y1 := int(b.X+b.W), int(b.Y+b.H)
		var out []byte
		for y := y0; y < y1; y++ {
			off := y*img.Stride + x0*4
			out = append(out, img.Pix[off:off+(x1-x0)*4]...)
		}
		return out
	}

	px0 := snap()
	tt.Advance(48 * time.Millisecond)
	if !tt.FrameRequested() {
		t.Fatal("expected Spinner to continue requesting animation frames")
	}
	px1 := snap()
	if bytes.Equal(px0, px1) {
		t.Fatal("expected Spinner rotation to change rendered pixels across frames")
	}

	tt.SetReduceMotion(true)
	tt.Frame()
	if tt.FrameRequested() {
		t.Fatal("expected Spinner to stop requesting animation frames under ReduceMotion=true")
	}
	reduced0 := snap()
	tt.Advance(64 * time.Millisecond)
	if tt.FrameRequested() {
		t.Fatal("expected Spinner to remain static under ReduceMotion=true")
	}
	reduced1 := snap()
	if !bytes.Equal(reduced0, reduced1) {
		t.Fatal("expected Spinner pixels to stay fixed under ReduceMotion=true")
	}

	tt.SetReduceMotion(false)
	tt.Frame()
	if !tt.FrameRequested() {
		t.Fatal("expected Spinner to resume requesting animation frames when ReduceMotion=false")
	}

	assertCleanReactiveGraph(t, tt)
}

func TestButtonWithLoading(t *testing.T) {
	loading := ui.NewSignal(false)
	clicks := 0
	var saveBtn, runBtn ui.Element

	tt := ui.NewTester(func() {
		ui.Row().Style(style.Padding(16), style.Gap(12), style.Align(style.Center)).Children(func() {
			saveBtn = Button("Save", WithVariant(ButtonPrimary), WithIcon(IconCheck), WithLoading(loading), WithOnClick(func() { clicks++ }))
			runBtn = Button("Run", WithVariant(ButtonSecondary), WithLoading(loading), WithOnClick(func() { clicks++ }))
		})
	}, 360, 120)

	snapLeading := func(el ui.Element) []byte {
		img := tt.Image()
		b := el.Bounds()
		x0 := int(b.X) + 6
		x1 := min(int(b.X+b.W), x0+24)
		y0 := int(b.Y) + 4
		y1 := int(b.Y+b.H) - 4
		var out []byte
		for y := y0; y < y1; y++ {
			off := y*img.Stride + x0*4
			out = append(out, img.Pix[off:off+(x1-x0)*4]...)
		}
		return out
	}

	runIdleW := runBtn.Bounds().W
	saveIdleW := saveBtn.Bounds().W
	if tt.FrameRequested() {
		t.Fatal("expected no frames requested when loading=false")
	}
	if err := tt.Click("Save"); err != nil {
		t.Fatalf("click Save: %v", err)
	}
	if clicks != 1 {
		t.Fatalf("clicks = %d, want 1", clicks)
	}

	loading.Set(true)
	tt.Frame()
	if !tt.FrameRequested() {
		t.Fatal("expected animation frames requested while button loading=true")
	}
	if runBtn.Bounds().W <= runIdleW {
		t.Fatalf("expected Run button without icon to widen for leading spinner: idle=%v loading=%v", runIdleW, runBtn.Bounds().W)
	}
	if saveBtn.Bounds().W != saveIdleW {
		t.Fatalf("expected Save button width to stay stable when icon is replaced by spinner: idle=%v loading=%v", saveIdleW, saveBtn.Bounds().W)
	}
	px0 := snapLeading(saveBtn)
	tt.Advance(48 * time.Millisecond)
	px1 := snapLeading(saveBtn)
	if bytes.Equal(px0, px1) {
		t.Fatal("expected Save button leading spinner to animate across frames")
	}
	_ = tt.Click("Save")
	_ = tt.Click("Run")
	if clicks != 1 {
		t.Fatalf("loading button fired click: clicks = %d, want 1", clicks)
	}

	loading.Set(false)
	tt.Advance(200 * time.Millisecond)
	if tt.FrameRequested() {
		t.Fatal("expected no frames requested after loading=false settles")
	}
	if runBtn.Bounds().W != runIdleW {
		t.Fatalf("expected Run button width restored after loading=false: got=%v want=%v", runBtn.Bounds().W, runIdleW)
	}
	if err := tt.Click("Run"); err != nil {
		t.Fatalf("click Run: %v", err)
	}
	if clicks != 2 {
		t.Fatalf("clicks = %d, want 2", clicks)
	}

	assertCleanReactiveGraph(t, tt)
}

func TestStatusBadgeLoading(t *testing.T) {
	tone := ui.NewSignal(ToneWarning)
	loading := ui.NewSignal(false)
	var badge ui.Element

	tt := ui.NewTester(func() {
		ui.Row().Style(style.Padding(16), style.Align(style.Center)).Children(func() {
			badge = StatusBadgeLoading(func() string {
				if loading.Get() {
					return "正在登录"
				}
				return "已连接"
			}, tone.Get, loading.Get)
		})
	}, 240, 100)

	if badge.LayoutBounds().H != 22 {
		t.Fatalf("badge height = %v, want 22", badge.LayoutBounds().H)
	}
	if _, ok := tt.AccessByRole(ui.RoleProgress, ""); ok {
		t.Fatal("did not expect RoleProgress when loading=false")
	}
	if tt.FrameRequested() {
		t.Fatal("did not expect frames requested when loading=false")
	}

	loading.Set(true)
	tt.Frame()
	if badge.LayoutBounds().H != 22 {
		t.Fatalf("loading badge height = %v, want 22", badge.LayoutBounds().H)
	}
	if _, ok := tt.AccessByRole(ui.RoleProgress, ""); !ok {
		t.Fatal("expected RoleProgress inside StatusBadgeLoading when loading=true")
	}
	if !tt.FrameRequested() {
		t.Fatal("expected frames requested inside StatusBadgeLoading when loading=true")
	}

	tone.Set(ToneSuccess)
	loading.Set(false)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleProgress, ""); ok {
		t.Fatal("expected RoleProgress removed when loading=false")
	}
	if tt.FrameRequested() {
		t.Fatal("expected no frames requested after StatusBadgeLoading stops loading")
	}

	assertCleanReactiveGraph(t, tt)
}

func TestIconTileAndHeroGradient(t *testing.T) {
	tileTone := ui.NewSignal(ToneAccent)
	var tile32, tile36, tileDyn, heroBox ui.Element
	var c *ui.Context

	tt := ui.NewTester(func() {
		c = ui.Current()
		c.SetTheme(LightTheme())
		ui.Column().Style(style.Padding(16), style.Gap(12)).Children(func() {
			heroBox = ui.Box().Style(
				style.Width(320),
				style.Height(96),
				style.Radius(14),
				style.Padding(16),
				ui.GradientFill(HeroGradient),
			).Children(func() {
				ui.Text("Roxy Hero").Style(style.TextColor(Tokens.AccentText))
			})
			ui.Box().Style(
				style.Width(320),
				style.Height(48),
				style.Radius(12),
				ui.GradientFill(HeroCardGradient(false)),
			)
			ui.Row().Style(style.Gap(10), style.Align(style.Center)).Children(func() {
				tile32 = IconTile(IconGlobe, ToneSuccess, 32)
				tile36 = IconTile(IconServer, ToneWarning, 36)
				tileDyn = IconTileDynamic(IconShield, tileTone.Get, 36)
			})
		})
	}, 420, 320)

	if b := tile32.LayoutBounds(); b.W != 32 || b.H != 32 {
		t.Fatalf("tile32 bounds = %+v, want 32x32", b)
	}
	if b := tile36.LayoutBounds(); b.W != 36 || b.H != 36 {
		t.Fatalf("tile36 bounds = %+v, want 36x36", b)
	}
	if b := tileDyn.LayoutBounds(); b.W != 36 || b.H != 36 {
		t.Fatalf("tileDyn bounds = %+v, want 36x36", b)
	}
	if b := heroBox.LayoutBounds(); b.W != 320 || b.H != 96 {
		t.Fatalf("heroBox bounds = %+v, want 320x96", b)
	}

	tileTone.Set(ToneDanger)
	tt.SetDark(true)
	c.Post(func() { c.SetTheme(DarkTheme()) })
	tt.Frame()
	if img := tt.Image(); img == nil || img.Bounds().Dx() == 0 {
		t.Fatal("dark hero gradient render produced empty image")
	}

	assertCleanReactiveGraph(t, tt)
}

func TestUniformControlHeights(t *testing.T) {
	checkSize := func(sz ControlSize, wantH float32) {
		t.Helper()
		selVal := ui.NewSignal("Option A")
		dynVal := ui.NewSignal("Dyn A")
		plainVal := ui.NewSignal("")
		iconVal := ui.NewSignal("")
		var plainRef, iconRef ui.Element
		type namedEl struct {
			name string
			el   ui.Element
		}
		var els []namedEl

		tt := ui.NewTester(func() {
			ui.Row().Style(style.Padding(12), style.Gap(8), style.Align(style.Center)).Children(func() {
				els = append(els,
					namedEl{"Button(Primary)", Button("Save", WithVariant(ButtonPrimary), WithSize(sz))},
					namedEl{"Button(Icon)", Button("Edit", WithVariant(ButtonSecondary), WithSize(sz), WithIcon(IconEdit))},
					namedEl{"IconButton", IconButton(IconCopy, "Copy", WithSize(sz))},
					namedEl{"Select", Select(selVal, []string{"Option A", "Option B"}, WithSelectSize(sz), WithAriaLabel("Select"))},
					namedEl{"SelectDynamic", SelectDynamic(dynVal, func() []string { return []string{"Dyn A", "Dyn B"} }, WithSelectSize(sz), WithAriaLabel("SelectDynamic"))},
					namedEl{"TextField(plain)", TextField(plainVal, WithInputSize(sz), WithPlaceholder("Plain"), WithInputRef(&plainRef))},
					namedEl{"TextField(icon)", TextField(iconVal, WithInputSize(sz), WithLeadingIcon(IconSearch), WithPlaceholder("Search"), WithInputRef(&iconRef))},
				)
			})
		}, 1200, 140)

		for _, item := range els {
			b := item.el.Bounds()
			if b.H != wantH {
				t.Fatalf("size=%v %s Bounds().H = %v, want %v (bounds=%+v)", sz, item.name, b.H, wantH, b)
			}
			t.Logf("size=%v %s height=%.1f", sz, item.name, b.H)
		}

		// Verify single-line text & caret stay vertically centered and unclipped inside fixed-height inputs.
		for _, tc := range []struct {
			name  string
			label string
			ref   ui.Element
			val   *ui.Signal[string]
		}{
			{"plain", "Plain", plainRef, plainVal},
			{"icon", "Search", iconRef, iconVal},
		} {
			if err := tt.Click(tc.label); err != nil {
				t.Fatalf("size=%v click %s input: %v", sz, tc.name, err)
			}
			tt.Type("abc")
			tt.Frame()
			if tc.val.Peek() != "abc" {
				t.Fatalf("size=%v %s typed value = %q, want abc", sz, tc.name, tc.val.Peek())
			}
			r := tc.ref.Bounds()
			caret := tt.TextInputState().Caret
			midY := float32(caret.Y) + float32(caret.H)/2
			if caret.H <= 0 || float32(caret.Y) < r.Y || float32(caret.Y+caret.H) > r.Y+r.H {
				t.Fatalf("size=%v %s caret clipped/out of bounds: caret=%+v input=%+v", sz, tc.name, caret, r)
			}
			if midY < r.Y+r.H/3 || midY > r.Y+2*r.H/3 {
				t.Fatalf("size=%v %s caret not vertically centered: midY=%v input=%+v", sz, tc.name, midY, r)
			}
		}

		assertCleanReactiveGraph(t, tt)
	}

	if got := ControlHeight(SizeSM); got != 32 {
		t.Fatalf("ControlHeight(SizeSM) = %v, want 32", got)
	}
	if got := ControlHeight(SizeMD); got != 36 {
		t.Fatalf("ControlHeight(SizeMD) = %v, want 36", got)
	}
	if got := ControlHeight(SizeLG); got != 40 {
		t.Fatalf("ControlHeight(SizeLG) = %v, want 40", got)
	}

	checkSize(SizeSM, 32)
	checkSize(SizeMD, 36)
	checkSize(SizeLG, 40)
}

func TestButtonDangerOutlineVisualStates(t *testing.T) {
	theme := LightTheme()
	cardBg := theme.Resolve(Tokens.CardBg)
	dangerBorder := theme.Resolve(Tokens.DangerBorder)
	danger := theme.Resolve(Tokens.Danger)
	dangerSoft := theme.Resolve(Tokens.DangerSoft)

	blendOver := func(fg, bg style.Color) style.Color {
		a := float64(fg.A) / 255.0
		return style.Color{
			R: uint8(float64(fg.R)*a + float64(bg.R)*(1-a) + 0.5),
			G: uint8(float64(fg.G)*a + float64(bg.G)*(1-a) + 0.5),
			B: uint8(float64(fg.B)*a + float64(bg.B)*(1-a) + 0.5),
			A: 255,
		}
	}
	absDiff := func(a, b uint8) int {
		if a > b {
			return int(a - b)
		}
		return int(b - a)
	}
	closeColor := func(gotR, gotG, gotB uint8, want style.Color, tol int) bool {
		return absDiff(gotR, want.R) <= tol && absDiff(gotG, want.G) <= tol && absDiff(gotB, want.B) <= tol
	}

	var c *ui.Context
	var outlineEl, ghostEl ui.Element
	tt := ui.NewTester(func() {
		c = ui.Current()
		c.SetTheme(theme)
		ui.Row().Style(style.Background(Tokens.CardBg), style.Padding(20), style.Gap(16), style.Align(style.Center)).Children(func() {
			outlineEl = Button("Delete Profile",
				WithVariant(ButtonDangerOutline),
				WithSize(SizeMD),
				WithIcon(IconTrash),
				WithKey("btn-danger-outline"),
			)
			ghostEl = Button("Ghost Action",
				WithVariant(ButtonGhost),
				WithSize(SizeMD),
				WithKey("btn-ghost"),
			)
		})
	}, 480, 120)
	defer tt.Close()

	// Ensure pointer is away so both buttons are at rest.
	tt.MoveTo(ui.Point{X: 2, Y: 2})
	tt.Advance(220 * time.Millisecond)

	outlineRect := outlineEl.Bounds()
	ghostRect := ghostEl.Bounds()
	if outlineRect.H != ControlHeightMD {
		t.Fatalf("ButtonDangerOutline height = %v, want %v", outlineRect.H, ControlHeightMD)
	}

	img := tt.Image()
	// Interior padding pixel (right side inside border, away from text) must be transparent (shows CardBg).
	interiorX := int(outlineRect.X+outlineRect.W) - 6
	interiorY := int(outlineRect.Y) + 5
	interiorPx := img.RGBAAt(interiorX, interiorY)
	if !closeColor(interiorPx.R, interiorPx.G, interiorPx.B, cardBg, 2) {
		t.Fatalf("at rest interior pixel (%d,%d) = rgb(%d,%d,%d), want transparent over CardBg=%v",
			interiorX, interiorY, interiorPx.R, interiorPx.G, interiorPx.B, cardBg)
	}

	// 1px border on the top/bottom/left/right edge midpoints must show visible DangerBorder (unlike Ghost).
	borderMidTop := img.RGBAAt(int(outlineRect.X+outlineRect.W/2), int(outlineRect.Y))
	ghostMidTop := img.RGBAAt(int(ghostRect.X+ghostRect.W/2), int(ghostRect.Y))
	if !closeColor(ghostMidTop.R, ghostMidTop.G, ghostMidTop.B, cardBg, 2) {
		t.Fatalf("ghost button edge = rgb(%d,%d,%d), want CardBg=%v", ghostMidTop.R, ghostMidTop.G, ghostMidTop.B, cardBg)
	}
	if !closeColor(borderMidTop.R, borderMidTop.G, borderMidTop.B, dangerBorder, 12) ||
		int(borderMidTop.R)-int(borderMidTop.G) < 30 {
		t.Fatalf("ButtonDangerOutline rest top border = rgb(%d,%d,%d), want visible DangerBorder near %v",
			borderMidTop.R, borderMidTop.G, borderMidTop.B, dangerBorder)
	}

	// Hovering fills interior with DangerSoft and deepens border to Danger.
	if err := tt.Hover("Delete Profile"); err != nil {
		t.Fatalf("hover ButtonDangerOutline: %v", err)
	}
	tt.Advance(220 * time.Millisecond)

	hoverImg := tt.Image()
	wantHoverFill := blendOver(dangerSoft, cardBg)
	hoverInteriorPx := hoverImg.RGBAAt(interiorX, interiorY)
	if !closeColor(hoverInteriorPx.R, hoverInteriorPx.G, hoverInteriorPx.B, wantHoverFill, 4) {
		t.Fatalf("hovered interior pixel (%d,%d) = rgb(%d,%d,%d), want DangerSoft blended over CardBg=%v",
			interiorX, interiorY, hoverInteriorPx.R, hoverInteriorPx.G, hoverInteriorPx.B, wantHoverFill)
	}
	hoverBorderPx := hoverImg.RGBAAt(int(outlineRect.X+outlineRect.W/2), int(outlineRect.Y))
	if !closeColor(hoverBorderPx.R, hoverBorderPx.G, hoverBorderPx.B, danger, 16) {
		t.Fatalf("hovered border pixel = rgb(%d,%d,%d), want Danger near %v",
			hoverBorderPx.R, hoverBorderPx.G, hoverBorderPx.B, danger)
	}

	// Dark theme renders cleanly as well.
	tt.SetDark(true)
	c.Post(func() { c.SetTheme(DarkTheme()) })
	tt.Advance(220 * time.Millisecond)
	if darkImg := tt.Image(); darkImg == nil || darkImg.Bounds().Dx() == 0 {
		t.Fatal("dark mode render produced empty image")
	}

	assertCleanReactiveGraph(t, tt)
}
