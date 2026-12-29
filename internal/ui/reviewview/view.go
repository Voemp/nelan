// Package reviewview displays read-only configuration reviews and history.
// Mount its pages in a bounded flex parent, outside any ScrollView.
package reviewview

import (
	"strings"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/ui/kit"
)

var (
	fill    = s.Of(s.Width(s.Fill), s.Grow(1), s.MinWidth(0), s.MinHeight(0))
	flex    = s.Of(s.Grow(1), s.MinWidth(0))
	row     = s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.NoShrink(true))
	line    = s.Of(s.SingleLine(true), s.Overflow(s.Clip))
	caption = s.Of(kit.TextCaption, line)
	figures = s.Of(s.FontFeatures("tnum"), line)
)

func button(label, key string, variant kit.ButtonVariant, fn func(), opts ...kit.ButtonOption) ui.Element {
	return kit.Button(label, append(opts, kit.WithKey(key), kit.WithSize(kit.SizeSM),
		kit.WithVariant(variant), kit.WithOnClick(fn))...)
}

func empty(title, note string) {
	ui.Column().Style(fill, s.Align(s.Center), s.Justify(s.Center), s.Gap(6), s.Padding(12)).Children(func() {
		ui.Text(title).Style(kit.TextSection, s.TextAlign(s.Center))
		ui.Text(note).Style(kit.TextMuted, s.TextAlign(s.Center), s.MaxWidth(380))
	})
}

func shortVersion(version string) string {
	if version == "" {
		return "未知"
	}
	if len(version) > 12 {
		return version[:12]
	}
	return version
}

// Never send an unbounded line, even through a tooltip or accessibility label,
// to text measurement. The candidate remains byte-for-byte intact.
func clipped(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return strings.TrimRight(text[:limit], " ") + "…"
}
