package kit

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var (
	toastViewportStyle = style.Of(
		style.Position(style.Absolute),
		style.Bottom(20),
		style.Right(20),
		style.Gap(10),
		style.Align(style.End),
	)

	toastCardStyle = style.Of(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Gap(10),
		style.Padding(12, 14),
		style.MinWidth(280),
		style.MaxWidth(400),
		style.Radius(12),
		style.Background(Tokens.CardBg),
		style.BorderWidth(1),
		style.BorderColor(Tokens.Border),
		style.Shadow(FloatingShadow),
		style.Enter(style.Opacity(0), style.Y(14), style.Scale(0.97)),
		style.Exit(style.Opacity(0), style.Y(14), style.Scale(0.97)),
		ToastTransition,
	)

	toastIconBadgeBase = style.Of(
		style.Size(28, 28),
		style.Radius(8),
		style.Align(style.Center),
		style.Justify(style.Center),
		style.NoShrink(true),
	)

	toastCloseStyle = style.Of(
		style.Size(26, 26),
		style.Radius(7),
		style.Align(style.Center),
		style.Justify(style.Center),
		style.NoShrink(true),
		style.Cursor(style.CursorPointer),
		style.TextColor(Tokens.TextMuted),
		style.Hover(style.Background(Tokens.ControlHover), style.TextColor(Tokens.TextPrimary)),
		style.Pressed(style.Background(Tokens.ControlPressed), style.Scale(0.95)),
		PressTransition,
	)

	toastActionStyle = style.Of(
		style.Padding(4, 10),
		style.Radius(7),
		style.Cursor(style.CursorPointer),
		style.Background(Tokens.AccentSoft),
		style.TextColor(Tokens.AccentFg),
		style.FontSize(12),
		style.FontWeight(style.Medium),
		style.Hover(style.Background(Tokens.AccentSoftHover)),
		style.Pressed(style.Scale(0.965)),
		PressTransition,
	)
)

func toastVisualForType(kind string) (icon *ui.SVG, fg, bg style.Color) {
	switch kind {
	case "success":
		return IconCheckCircle, Tokens.Success, Tokens.SuccessSoft
	case "error":
		return IconAlert, Tokens.Danger, Tokens.DangerSoft
	case "warning":
		return IconAlert, Tokens.Warning, Tokens.WarningSoft
	default:
		return IconInfo, Tokens.Info, Tokens.InfoSoft
	}
}

// MountToastViewport installs nelan's styled, animated toast viewport over
// the window. Call once at the top-level view root.
func MountToastViewport(extra ...style.Attr) {
	ui.ToastViewportBase(func(v ui.Element) {
		v.BaseStyle(toastViewportStyle)
		v.Style(extra...)
	}, func(t ui.ToastParts) {
		icon, fg, bg := toastVisualForType(t.Type)
		t.Root.BaseStyle(toastCardStyle)
		t.Root.Children(func() {
			ui.Box().BaseStyle(toastIconBadgeBase, style.Background(bg)).Children(func() {
				Icon(icon, 16, fg)
			})
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
				ui.Text(t.Title).Style(
					style.FontSize(13.5),
					style.FontWeight(style.Semibold),
					style.TextColor(Tokens.TextPrimary),
				)
				if t.Description != "" {
					ui.Text(t.Description).Style(
						style.FontSize(12.5),
						style.TextColor(Tokens.TextSecondary),
					)
				}
			})
			if t.Action != "" {
				t.ActionButton().BaseStyle(toastActionStyle).Children(func() {
					ui.Text(t.Action).Style(style.SingleLine(true))
				})
			}
			t.CloseButton().Label("关闭").BaseStyle(toastCloseStyle).Children(func() {
				Icon(IconClose, 14, style.Color{})
			})
		})
	})
}

// ToastSuccess shows a success toast notification.
func ToastSuccess(c *ui.Context, msg string) {
	if c == nil {
		c = ui.Current()
	}
	c.AddToast(ui.Toast{Title: msg, Type: "success"})
}

// ToastError shows an error toast notification.
func ToastError(c *ui.Context, msg string) {
	if c == nil {
		c = ui.Current()
	}
	c.AddToast(ui.Toast{Title: msg, Type: "error"})
}

// ToastInfo shows an informational toast notification.
func ToastInfo(c *ui.Context, msg string) {
	if c == nil {
		c = ui.Current()
	}
	c.AddToast(ui.Toast{Title: msg, Type: "info"})
}

// ToastWarning shows a warning toast notification.
func ToastWarning(c *ui.Context, msg string) {
	if c == nil {
		c = ui.Current()
	}
	c.AddToast(ui.Toast{Title: msg, Type: "warning"})
}
