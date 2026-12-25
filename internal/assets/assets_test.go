package assets

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"os"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestEmbeddedPNGs(t *testing.T) {
	windows, err := os.ReadFile("logo_hd.png")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		data []byte
		w, h int
	}{
		{"AppIconPNG", AppIconPNG, 1024, 1024},
		{"Windows", windows, 1024, 1024},
		{"LogoPNG", LogoPNG, 128, 128},
		{"WindowIconPNG", WindowIconPNG, 64, 64},
		{"TrayIconPNG", TrayIconPNG, 32, 32},
		{"TrayTemplatePNG", TrayTemplatePNG, 36, 36},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if len(tc.data) == 0 {
				t.Fatalf("%s is empty", tc.name)
			}
			if len(tc.data) < 26 || tc.data[24] != 8 || tc.data[25] != 6 {
				t.Fatalf("%s must be an 8-bit-per-channel RGBA PNG", tc.name)
			}
			img, err := png.Decode(bytes.NewReader(tc.data))
			if err != nil {
				t.Fatalf("%s decode failed: %v", tc.name, err)
			}
			b := img.Bounds()
			if b.Dx() != tc.w || b.Dy() != tc.h {
				t.Fatalf("%s dimensions = %dx%d, want %dx%d", tc.name, b.Dx(), b.Dy(), tc.w, tc.h)
			}
			for _, pt := range [][2]int{
				{b.Min.X, b.Min.Y},
				{b.Max.X - 1, b.Min.Y},
				{b.Min.X, b.Max.Y - 1},
				{b.Max.X - 1, b.Max.Y - 1},
			} {
				if _, _, _, a := img.At(pt[0], pt[1]).RGBA(); a != 0 {
					t.Fatalf("%s corner (%d,%d) alpha = %d, want transparent (0)", tc.name, pt[0], pt[1], a)
				}
			}
			cx, cy := b.Min.X+b.Dx()/2, b.Min.Y+b.Dy()/2
			if _, _, _, a := img.At(cx, cy).RGBA(); a != 0xffff {
				t.Fatalf("%s center (%d,%d) alpha = %d, want opaque (65535)", tc.name, cx, cy, a)
			}
		})
	}
}

func TestTrayBadgePNGs(t *testing.T) {
	cases := []struct {
		name   string
		data   []byte
		plain  []byte
		w, h   int
		dotX   int
		dotY   int
		gapX   int
		gapY   int
		redDot bool
	}{
		{"color", TrayIconBadgePNG(), TrayIconPNG, 32, 32, 24, 8, 0, 0, true},
		{"template", TrayTemplateBadgePNG(), TrayTemplatePNG, 36, 36, 27, 9, 20, 9, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if bytes.Equal(tc.data, tc.plain) {
				t.Fatalf("%s badge icon should differ from the plain icon", tc.name)
			}
			img, err := png.Decode(bytes.NewReader(tc.data))
			if err != nil {
				t.Fatalf("decode badge icon: %v", err)
			}
			b := img.Bounds()
			if b.Dx() != tc.w || b.Dy() != tc.h {
				t.Fatalf("badge icon dimensions = %dx%d, want %dx%d", b.Dx(), b.Dy(), tc.w, tc.h)
			}
			for _, pt := range [][2]int{
				{b.Min.X, b.Min.Y},
				{b.Max.X - 1, b.Min.Y},
				{b.Min.X, b.Max.Y - 1},
				{b.Max.X - 1, b.Max.Y - 1},
			} {
				if _, _, _, a := img.At(pt[0], pt[1]).RGBA(); a != 0 {
					t.Fatalf("badge icon corner (%d,%d) alpha = %d, want transparent", pt[0], pt[1], a)
				}
			}
			if _, _, _, a := img.At(b.Dx()/2, b.Dy()/2).RGBA(); a != 0xffff {
				t.Fatalf("badge icon center alpha = %d, want opaque", a)
			}
			if _, _, _, a := img.At(tc.dotX, tc.dotY).RGBA(); a < 0xc000 {
				t.Fatalf("badge dot at (%d,%d) alpha = %d, want opaque", tc.dotX, tc.dotY, a)
			}
			if tc.gapX > 0 {
				if _, _, _, a := img.At(tc.gapX, tc.gapY).RGBA(); a != 0 {
					t.Fatalf("badge gap at (%d,%d) alpha = %d, want transparent", tc.gapX, tc.gapY, a)
				}
			}
			if tc.redDot {
				foundRed := false
				for y := 2; y < 15 && !foundRed; y++ {
					for x := 18; x < 31; x++ {
						r, g, bl, a := img.At(x, y).RGBA()
						if a > 0xf000 && r > 0xd000 && g < 0x6000 && bl < 0x6000 {
							foundRed = true
							break
						}
					}
				}
				if !foundRed {
					t.Fatal("badge icon has no red notification dot in the upper-right area")
				}
			}
		})
	}
}

func TestMenuBarMask(t *testing.T) {
	img, err := png.Decode(bytes.NewReader(TrayTemplatePNG))
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.ReadFile("tray_template.svg")
	if err != nil {
		t.Fatal(err)
	}
	tray, err := ui.ParseSVG(source)
	if err != nil {
		t.Fatal(err)
	}
	if w, h := tray.Size(); w != 18 || h != 18 || len(tray.Unsupported()) > 0 {
		t.Fatalf("invalid menu bar SVG: %vx%v, unsupported: %v", w, h, tray.Unsupported())
	}
	want := tray.Image(36, 36, nil)
	for y := range img.Bounds().Dy() {
		for x := range img.Bounds().Dx() {
			r, g, b, a := img.At(x, y).RGBA()
			if r|g|b != 0 {
				t.Fatalf("menu bar template contains color at (%d,%d)", x, y)
			}
			// Allow a single level of rounding on antialiased edges.
			if diff := int(a>>8) - int(want.RGBAAt(x, y).A); diff < -1 || diff > 1 {
				t.Fatalf("menu bar mask differs from SVG at (%d,%d), run go generate ./internal/assets", x, y)
			}
		}
	}
}

func TestAppIconMatchesResourceFile(t *testing.T) {
	diskBytes, err := os.ReadFile("icon.png")
	if err != nil {
		t.Fatalf("read icon.png: %v", err)
	}
	if !bytes.Equal(AppIconPNG, diskBytes) {
		t.Fatal("AppIconPNG differs from icon.png")
	}
}

func TestMacIconBundleAndDockMargins(t *testing.T) {
	data, err := os.ReadFile("nelan.icns")
	if err != nil {
		t.Fatal(err)
	}
	if len(data) < 8 || string(data[:4]) != "icns" || int(binary.BigEndian.Uint32(data[4:8])) != len(data) {
		t.Fatal("invalid ICNS header")
	}
	foundDock := false
	for data = data[8:]; len(data) > 0; {
		if len(data) < 8 {
			t.Fatal("truncated ICNS entry")
		}
		size := int(binary.BigEndian.Uint32(data[4:8]))
		if size <= 8 || size > len(data) {
			t.Fatal("invalid ICNS entry length")
		}
		id, payload := string(data[:4]), data[8:size]
		if id == "ic10" {
			foundDock = bytes.Equal(payload, AppIconPNG)
		}
		img, err := png.Decode(bytes.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		width := img.Bounds().Dx()
		inset := (width*100 + 512) / 1024
		for i := range width {
			_, _, _, x := img.At(i, width/2).RGBA()
			_, _, _, y := img.At(width/2, i).RGBA()
			inside := i >= inset && i < width-inset
			if (x >= 0x8000) != inside || (y >= 0x8000) != inside {
				t.Fatalf("%s at %d: expected symmetric %d px margin", id, i, inset)
			}
		}
		data = data[size:]
	}
	if !foundDock {
		t.Fatal("regenerate macOS icons with go generate ./internal/assets")
	}
}

func TestEmbeddedSVGs(t *testing.T) {
	ink := color.NRGBA{R: 15, G: 23, B: 42, A: 255}
	cases := []struct {
		name string
		svg  string
		w, h float32
	}{
		{"WordmarkSVG", WordmarkSVG, 168, 56},
		{"WordmarkZhSVG", WordmarkZhSVG, 100, 56},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			parsed, err := ui.ParseSVG([]byte(tc.svg))
			if err != nil {
				t.Fatalf("ParseSVG(%s) failed: %v", tc.name, err)
			}
			if w, h := parsed.Size(); w != tc.w || h != tc.h {
				t.Fatalf("%s size = %vx%v, want %vx%v", tc.name, w, h, tc.w, tc.h)
			}
			if unsupported := parsed.Unsupported(); len(unsupported) > 0 {
				t.Fatalf("%s has unsupported SVG features: %v", tc.name, unsupported)
			}
			if img := parsed.Image(int(tc.w), int(tc.h), ink); !hasOpaqueColor(img, ink) {
				t.Fatalf("%s rendered no opaque pixels in currentColor", tc.name)
			}
		})
	}
}

func hasOpaqueColor(img interface {
	Bounds() image.Rectangle
	RGBAAt(x, y int) color.RGBA
}, want color.NRGBA) bool {
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := img.RGBAAt(x, y)
			if c.A == 255 && c.R == want.R && c.G == want.G && c.B == want.B {
				return true
			}
		}
	}
	return false
}
