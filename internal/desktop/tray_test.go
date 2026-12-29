//go:build !android && !ios

package desktop

import (
	"bytes"
	"slices"
	"strings"
	"testing"
	"unicode"

	"nelan/internal/app"
	"nelan/internal/assets"
	"nelan/internal/store"
)

func displayWidthCols(s string) int {
	cols := 0
	for _, r := range s {
		if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) ||
			(r >= 0xFF01 && r <= 0xFF60) || (r >= 0xFFE0 && r <= 0xFFE6) {
			cols += 2
		} else {
			cols++
		}
	}
	return cols
}

func TestPlatformTrayIcon(t *testing.T) {
	for _, tc := range []struct {
		os                   string
		monochrome, template bool
	}{
		{"windows", false, false}, {"windows", true, true},
		{"darwin", false, true}, {"darwin", true, true},
		{"linux", false, false}, {"linux", true, false},
	} {
		opts := trayOptions(tc.os, "test", tc.monochrome)
		want := assets.TrayIconPNG
		if tc.template {
			want = assets.TrayTemplatePNG
		}
		if opts.IconIsTemplate != tc.template || !bytes.Equal(opts.Icon, want) || opts.ToolTip != "test" {
			t.Errorf("wrong tray for %+v", tc)
		}
	}
}

func TestPlatformTrayIconBadge(t *testing.T) {
	for _, tc := range []struct {
		os                   string
		monochrome, template bool
	}{
		{"windows", false, false}, {"windows", true, true},
		{"darwin", false, true}, {"darwin", true, true},
		{"linux", false, false}, {"linux", true, false},
	} {
		opts := trayOptionsWithBadge(tc.os, "test", tc.monochrome, true)
		want := assets.TrayIconBadgePNG()
		if tc.template {
			want = assets.TrayTemplateBadgePNG()
		}
		if opts.IconIsTemplate != tc.template || !bytes.Equal(opts.Icon, want) || opts.ToolTip != "test" {
			t.Errorf("wrong badge tray for %+v", tc)
		}
	}
}

func TestTrayMenuStatusTextCompactWidth(t *testing.T) {
	cases := []struct {
		name         string
		state        app.State
		wantMenuText string
		wantTipText  string
		maxCols      int
		forbidPrefix bool
	}{
		{
			name:         "no_profiles",
			state:        app.State{},
			wantMenuText: "nelan · 待机",
			wantTipText:  "nelan · 待机",
			maxCols:      12,
		},
		{
			name: "two_profiles_zero_online",
			state: app.State{
				Profiles: []app.ProfileState{
					{Profile: store.Profile{ID: "p1"}, Status: app.Offline},
					{Profile: store.Profile{ID: "p2"}, Status: app.Connecting},
				},
			},
			wantMenuText: "0/2 在线",
			wantTipText:  "nelan · 待机",
			maxCols:      10,
			forbidPrefix: true,
		},
		{
			name: "two_profiles_one_online",
			state: app.State{
				Profiles: []app.ProfileState{
					{Profile: store.Profile{ID: "p1"}, Status: app.Online},
					{Profile: store.Profile{ID: "p2"}, Status: app.Offline},
				},
			},
			wantMenuText: "1/2 在线",
			wantTipText:  "nelan · 1/2 在线",
			maxCols:      10,
			forbidPrefix: true,
		},
		{
			name: "three_profiles_all_online",
			state: app.State{
				Profiles: []app.ProfileState{
					{Profile: store.Profile{ID: "p1"}, Status: app.Online},
					{Profile: store.Profile{ID: "p2"}, Status: app.Online},
					{Profile: store.Profile{ID: "p3"}, Status: app.Online},
				},
			},
			wantMenuText: "3/3 在线",
			wantTipText:  "nelan · 3/3 在线",
			maxCols:      10,
			forbidPrefix: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotMenu := trayMenuStatusText(tc.state)
			if gotMenu != tc.wantMenuText {
				t.Fatalf("trayMenuStatusText() = %q, want %q", gotMenu, tc.wantMenuText)
			}
			if tc.forbidPrefix {
				if strings.Contains(gotMenu, "nelan") || strings.Contains(gotMenu, "接入点") {
					t.Fatalf("trayMenuStatusText() = %q must omit \"nelan\" and \"接入点\"", gotMenu)
				}
			}
			if cols := displayWidthCols(gotMenu); cols > tc.maxCols {
				t.Fatalf("trayMenuStatusText() = %q width %d cols > %d", gotMenu, cols, tc.maxCols)
			}

			gotTip := trayToolTipText(tc.state)
			if gotTip != tc.wantTipText {
				t.Fatalf("trayToolTipText() = %q, want %q", gotTip, tc.wantTipText)
			}
			if !strings.HasPrefix(gotTip, "nelan · ") {
				t.Fatalf("trayToolTipText() = %q must include \"nelan · \" prefix", gotTip)
			}

			withProxy := trayMenuLabels(tc.state, true)
			wantWithProxy := []string{tc.wantMenuText, "显示窗口", "系统代理", "退出"}
			if !slices.Equal(withProxy, wantWithProxy) {
				t.Fatalf("trayMenuLabels(hasProxy=true) = %v, want %v", withProxy, wantWithProxy)
			}
			for _, label := range withProxy {
				if cols := displayWidthCols(label); cols > tc.maxCols {
					t.Fatalf("tray menu label %q width %d cols > %d", label, cols, tc.maxCols)
				}
			}

			withoutProxy := trayMenuLabels(tc.state, false)
			wantWithoutProxy := []string{tc.wantMenuText, "显示窗口", "退出"}
			if !slices.Equal(withoutProxy, wantWithoutProxy) {
				t.Fatalf("trayMenuLabels(hasProxy=false) = %v, want %v", withoutProxy, wantWithoutProxy)
			}
		})
	}
}
