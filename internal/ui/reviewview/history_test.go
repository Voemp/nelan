package reviewview

import (
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"nelan/internal/profile"
)

func TestHistoryVirtualizedPreviewOnly(t *testing.T) {
	items := make([]profile.Revision, 12000)
	now := time.Date(2026, 8, 27, 18, 41, 30, 0, time.Local)
	for i := range items {
		items[i] = profile.Revision{Version: fmt.Sprintf("%012x%052x", i+1, i+2), SavedAt: now.Add(-time.Duration(i) * time.Hour)}
	}
	var preview []string
	back := false
	tt := tester(t, 980, 650, false, func() {
		History(HistoryOptions{
			Items: items, Current: items[0].Version,
			Back:    func() { back = true },
			Preview: func(id string) { preview = append(preview, id) },
		})
	})
	shown(t, tt, "当前版本")
	if n := len(tt.Texts()); n > 180 {
		t.Fatalf("unbounded history mounted %d texts", n)
	}
	screenshot(t, tt, "history")
	click(t, tt, "预览回退 000000000002")
	if len(preview) != 1 || preview[0] != items[1].Version {
		t.Fatal("incorrect version", preview)
	}
	tt.Resize(358, 450)
	tt.Advance(350 * time.Millisecond)
	inside(t, tt, 358, 450, "返回", "已保存的配置版本", "预览回退 000000000002")
	focus(t, tt, "已保存的配置版本")
	tt.Key(0, ui.KeyHome)
	tt.Key(0, ui.KeyEnter)
	tt.Key(0, ui.KeyEnd)
	tt.Key(0, ui.KeyEnter)
	if len(preview) != 2 || preview[1] != items[len(items)-1].Version {
		t.Fatal("keyboard activation did not respect current version", preview)
	}
	click(t, tt, "返回")
	if !back {
		t.Fatal("missing back callback")
	}
}

func TestHistoryEmptyAndMissingData(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		tt := tester(t, 380, 360, true, func() { History(HistoryOptions{}) })
		shown(t, tt, "暂无历史版本")
	})
	t.Run("no time", func(t *testing.T) {
		tt := tester(t, 390, 400, true, func() {
			History(HistoryOptions{Items: []profile.Revision{{Version: "0123456789ab"}, {}}})
		})
		shown(t, tt, "时间未知")
		shown(t, tt, "版本未知")
		screenshot(t, tt, "history-compact-dark")
	})
}
