package inspector

import (
	"cmp"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/ui/kit"
)

var (
	fill    = s.Of(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.MinWidth(0))
	flex    = s.Of(s.Grow(1), s.MinWidth(0), s.Width(0))
	row     = s.Of(s.Width(s.Fill), s.NoShrink(true), s.Align(s.Center), s.Gap(8))
	line    = s.Of(s.SingleLine(true), s.MinWidth(0), s.Overflow(s.Clip))
	body    = s.Of(kit.TextBody, s.FontSize(14), s.Width(s.Fill))
	note    = s.Of(kit.TextMuted, s.TextColor(kit.Tokens.TextSecondary), s.Width(s.Fill))
	heading = s.Of(kit.TextTitle, s.Width(s.Fill))
)

func page(key, label string, content func()) {
	ui.Column().Key(key).Label(label).Style(fill, s.Gap(10), s.Padding(10, 12), s.Background(kit.Tokens.CardBg), s.Overflow(s.Clip)).Children(content)
}

func scroll(key string, content func()) {
	ui.ScrollView().Key(key).Style(fill).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.PaddingBottom(18), s.Gap(12), s.NoShrink(true)).Children(content)
	})
}

func tabs(value *ui.Signal[string], label string, names ...string) {
	items := make([]kit.TabItem, len(names))
	for i, name := range names {
		items[i] = kit.TabItem{ID: name, Label: name}
	}
	kit.Tabs(value, func() []kit.TabItem { return items }, kit.WithAriaLabel(label), kit.WithFullWidth(), kit.WithTabSize(kit.SizeLG))
}

func button[V ui.StringValue](text V, key string, variant kit.ButtonVariant, click func(), opts ...kit.ButtonOption) ui.Element {
	return kit.Button(text, append(opts, kit.WithKey(key), kit.WithSize(kit.SizeLG), kit.WithVariant(variant),
		kit.WithStyle(s.PaddingX(12)), kit.WithOnClick(click))...)
}

func search(value *ui.Signal[string], key, label string) {
	kit.TextField(value, kit.WithKey(key), kit.WithPlaceholder(label), kit.WithAriaLabel(label), kit.WithLeadingIcon(kit.IconSearch),
		kit.WithInputSize(kit.SizeLG), kit.WithFullWidth())
}

func field(name string, value func() string) {
	ui.Row().Style(row, s.Align(s.Start)).Children(func() {
		ui.Text(name).Style(kit.TextMuted, s.Width(78), s.NoShrink(true))
		ui.Text(func() string { return cmp.Or(value(), "未记录") }).Style(body, flex, s.BreakAll(true))
	})
}

func notice[V ui.StringValue](v V) {
	ui.Text(v).Style(note, s.BreakAll(true), s.Background(kit.Tokens.AccentSoft), s.TextColor(kit.Tokens.AccentFg), s.Padding(10, 12), s.Radius(10))
}

func empty(icon *ui.SVG, title, description string) {
	ui.Column().Style(fill, s.Align(s.Center), s.Justify(s.Center), s.Gap(8), s.Padding(12)).Children(func() {
		kit.Icon(icon, 26, kit.Tokens.TextMuted)
		ui.Text(title).Style(heading, s.TextAlign(s.Center))
		ui.Text(description).Style(note, s.TextAlign(s.Center))
	})
}

// Buttons cover the entire row. A tap activates on release, a moving
// finger pans the List. OnActivate on each List also serves keyboard users.
func touchRow[V ui.StringValue](key string, label V, height float32, selected func() bool, click func(), content func()) {
	ui.ButtonBase().Key(key).Label(label).OnClick(click).Style(row, s.Height(height), s.PaddingX(8), s.Radius(8),
		s.Direction(s.Horizontal), s.When(selected, s.Background(kit.Tokens.AccentSoft)),
		s.Pressed(s.Background(kit.Tokens.ControlPressed))).Children(content)
}

func chevron() {
	kit.Icon(kit.IconChevronDown, 16, kit.Tokens.TextMuted).Style(s.Rotate(-90))
}

func join(parts ...string) string {
	var out []string
	for _, v := range parts {
		if v != "" {
			out = append(out, v)
		}
	}
	return strings.Join(out, "  ·  ")
}
