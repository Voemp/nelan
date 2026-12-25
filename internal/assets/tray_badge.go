package assets

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"sync"
)

var (
	trayIconBadgeOnce     sync.Once
	trayIconBadgePNG      []byte
	trayTemplateBadgeOnce sync.Once
	trayTemplateBadgePNG  []byte
)

// TrayIconBadgePNG returns the 32x32 color tray icon with a notification dot
// in the upper-right corner, indicating that a new version is available.
func TrayIconBadgePNG() []byte {
	trayIconBadgeOnce.Do(func() {
		trayIconBadgePNG = renderColorTrayBadgePNG()
	})
	return trayIconBadgePNG
}

// TrayTemplateBadgePNG returns the 36x36 monochrome tray mask with a
// separated notification dot in the upper-right corner.
func TrayTemplateBadgePNG() []byte {
	trayTemplateBadgeOnce.Do(func() {
		trayTemplateBadgePNG = renderTemplateTrayBadgePNG()
	})
	return trayTemplateBadgePNG
}

func renderColorTrayBadgePNG() []byte {
	dst := decodeTrayImage(TrayIconPNG)
	if dst == nil {
		return TrayIconPNG
	}
	// Keep a transparent margin at the icon's top-right corner so the badge
	// respects the system icon corner transparency rule.
	overlayCircle(dst, 24, 8, 6.8, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
	overlayCircle(dst, 24, 8, 5.2, color.NRGBA{R: 239, G: 68, B: 68, A: 255})
	return encodeTrayPNG(dst, TrayIconPNG)
}

func renderTemplateTrayBadgePNG() []byte {
	dst := decodeTrayImage(TrayTemplatePNG)
	if dst == nil {
		return TrayTemplatePNG
	}
	// The template is tinted from its alpha mask, so cut a transparent ring
	// around the dot to keep the badge distinct from the icon silhouette.
	clearCircle(dst, 27, 9, 7.8)
	overlayCircle(dst, 27, 9, 5.4, color.NRGBA{R: 0, G: 0, B: 0, A: 255})
	return encodeTrayPNG(dst, TrayTemplatePNG)
}

func decodeTrayImage(data []byte) *image.NRGBA {
	src, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	b := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)
	return dst
}

func encodeTrayPNG(img *image.NRGBA, fallback []byte) []byte {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return fallback
	}
	return buf.Bytes()
}

func circleCoverage(x, y int, cx, cy, radius float64) float64 {
	const samples = 4
	inside := 0
	r2 := radius * radius
	for sy := 0; sy < samples; sy++ {
		for sx := 0; sx < samples; sx++ {
			px := float64(x) + (float64(sx)+0.5)/samples
			py := float64(y) + (float64(sy)+0.5)/samples
			dx := px - cx
			dy := py - cy
			if dx*dx+dy*dy <= r2 {
				inside++
			}
		}
	}
	return float64(inside) / (samples * samples)
}

func overlayCircle(dst *image.NRGBA, cx, cy, radius float64, src color.NRGBA) {
	overlayCircleWith(dst, cx, cy, radius, func(x, y int, coverage float64) {
		blendNRGBA(dst, x, y, src, coverage)
	})
}

func clearCircle(dst *image.NRGBA, cx, cy, radius float64) {
	overlayCircleWith(dst, cx, cy, radius, func(x, y int, coverage float64) {
		i := dst.PixOffset(x, y)
		if dst.Pix[i+3] == 0 {
			return
		}
		dst.Pix[i+3] = uint8(math.Round(float64(dst.Pix[i+3]) * (1 - coverage)))
		if dst.Pix[i+3] == 0 {
			dst.Pix[i], dst.Pix[i+1], dst.Pix[i+2] = 0, 0, 0
		}
	})
}

func overlayCircleWith(dst *image.NRGBA, cx, cy, radius float64, apply func(x, y int, coverage float64)) {
	b := dst.Bounds()
	x0 := max(b.Min.X, int(math.Floor(cx-radius)))
	x1 := min(b.Max.X-1, int(math.Ceil(cx+radius)))
	y0 := max(b.Min.Y, int(math.Floor(cy-radius)))
	y1 := min(b.Max.Y-1, int(math.Ceil(cy+radius)))
	for y := y0; y <= y1; y++ {
		for x := x0; x <= x1; x++ {
			coverage := circleCoverage(x, y, cx, cy, radius)
			if coverage <= 0 {
				continue
			}
			apply(x, y, coverage)
		}
	}
}

func blendNRGBA(dst *image.NRGBA, x, y int, src color.NRGBA, coverage float64) {
	alpha := coverage * float64(src.A) / 255
	if alpha <= 0 {
		return
	}
	i := dst.PixOffset(x, y)
	da := float64(dst.Pix[i+3]) / 255
	outA := alpha + da*(1-alpha)
	if outA <= 0 {
		return
	}
	outR := (float64(src.R)/255*alpha + float64(dst.Pix[i])/255*da*(1-alpha)) / outA
	outG := (float64(src.G)/255*alpha + float64(dst.Pix[i+1])/255*da*(1-alpha)) / outA
	outB := (float64(src.B)/255*alpha + float64(dst.Pix[i+2])/255*da*(1-alpha)) / outA
	dst.Pix[i] = uint8(math.Round(outR * 255))
	dst.Pix[i+1] = uint8(math.Round(outG * 255))
	dst.Pix[i+2] = uint8(math.Round(outB * 255))
	dst.Pix[i+3] = uint8(math.Round(outA * 255))
}
