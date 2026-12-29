package topology

import (
	"bytes"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/ui/kit"
)

func TestRateWindowSecondsAndGaps(t *testing.T) {
	const second = time.Second
	start := time.Date(2026, 2, 10, 18, 5, 0, 0, time.UTC)
	w := ratesWindow([]Sample{
		{At: start, Down: 32768},
		{At: start.Add(second), Down: 0, Up: 0},
		{At: start.Add(56 * second), Down: -1},
		{At: start.Add(57 * second), Up: math.NaN()},
		{At: start.Add(58 * second), Down: math.Inf(1)},
		{At: start.Add(59 * second), Down: 8192},
		{At: start.Add(59*second + time.Millisecond), Down: 2048, Up: 512},
		{At: start.Add(60 * second), Down: 4096, Up: 256},
	})
	if !w.present[0] || !w.present[58] || !w.present[59] || w.peak != 4096 {
		t.Fatalf("invalid samples or duplicate seconds affected window: %+v, peak %.0f", w.present, w.peak)
	}
	if slices.Contains(w.present[1:58], true) {
		t.Fatal("missing or invalid samples must leave a gap")
	}
	if got := w.reading(58); got != "18:05:59    ↓ 2.00 KB/s    ↑ 512 B/s" {
		t.Fatalf("reading %q", got)
	}
	if !strings.Contains(w.reading(0), "0 B/s") || !strings.Contains(w.reading(55), "未采样") {
		t.Fatal("measured zero and missing samples should differ")
	}
	series := make([]Sample, 90)
	for i := range series {
		series[i] = Sample{Down: float64(i)}
	}
	w = ratesWindow(series)
	if w.samples[0].Down != 30 || w.samples[59].Down != 89 || !strings.HasPrefix(w.reading(0), "59 秒前") {
		t.Errorf("wrong order or times: %s ... %s", w.reading(0), w.reading(59))
	}
}

func TestRatesRealHoverKeyboardAndLiveRefresh(t *testing.T) {
	samples := make([]Sample, seconds)
	for i := range samples {
		x := float64(i)
		samples[i] = Sample{Down: (5 + math.Cos(x/2) + math.Sin(x/5)) * 1024 * 1024, Up: (1 + math.Sin(x/3)) * 102400}
	}
	samples[29] = Sample{Down: 3 * 1024 * 1024, Up: 32 * 1024}
	history := ui.NewSignalFunc(samples, slices.Equal[[]Sample])
	var chart ui.Element
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Grow(1), style.Padding(12), style.Background(kit.Tokens.CardBg)).Children(func() {
			chart = Rates(history.Get)
		})
	}, 516, 92)
	defer assertCleanReactiveGraph(t, tt)
	r := inputBounds(t, tt, ratesLabel)
	if r.W < 490 || r.H < 66 {
		t.Fatalf("chart did not fill parent: %+v", r)
	}
	initial := bytes.Clone(tt.Image().Pix)
	tt.MoveTo(ui.Point{X: r.X + 3 + (r.W-6)*29/59, Y: r.Center().Y})
	assertReadout := func(want string) {
		t.Helper()
		got, ok := tt.AccessNamed(ratesLabel)
		if !ok || !strings.Contains(got.Description, want) {
			t.Fatalf("got %+v, want reading %q", got, want)
		}
	}
	assertReadout("30 秒前    ↓ 3.00 MB/s    ↑ 32.00 KB/s")
	if bytes.Equal(initial, tt.Image().Pix) {
		t.Fatal("hover did not repaint")
	}
	screenshot(t, tt, "rates")
	newSamples := slices.Clone(samples)
	newSamples[29].Up = 512
	history.Set(newSamples)
	tt.Advance(time.Second)
	assertReadout("↑ 512 B/s")
	tt.MoveTo(ui.Point{X: 1, Y: 1})
	assertReadout("当前")
	chart.Focus()
	tt.Key(0, ui.KeyLeft)
	assertReadout("1 秒前")
	tt.Key(0, ui.KeyHome)
	assertReadout("59 秒前")
	tt.Key(0, ui.KeyRight)
	assertReadout("58 秒前")
	tt.Key(0, ui.KeyEnd)
	assertReadout("当前")
	tt.Resize(204, 80)
	tt.SetDark(true)
	screenshot(t, tt, "rates-narrow")
	tt.Key(0, ui.KeyEscape)
	history.Set(nil)
	tt.Frame()
	assertReadout("未采样")
	if tt.Image().Bounds().Empty() {
		t.Fatal("failed to render empty rates")
	}
}

func TestRatesStaticEmpty(t *testing.T) {
	tt := ui.NewTester(func() { Rates(nil) }, 300, 60)
	assertCleanReactiveGraph(t, tt)
}

func TestRateCurveStaysWithinMeasuredRange(t *testing.T) {
	values := []float32{0, 1, 2, 100}
	for _, previous := range values {
		for _, start := range values {
			for _, end := range values {
				for _, next := range values {
					a, b := rateControls(previous, start, end, next)
					if min(a, b) < min(start, end) || max(a, b) > max(start, end) || math.IsNaN(float64(a+b)) {
						t.Errorf("unbounded controls %v,%v on %v→%v", a, b, start, end)
					}
				}
			}
		}
	}
	if a, b := rateControls(0, 3, 6, 9); a != 4 || b != 5 {
		t.Fatal("linear ramp should stay straight")
	}
	if a, b := rateControls(0, 3, 1, 4); a != 3 || b != 1 {
		t.Fatal("peaks must have a horizontal tangent")
	}
}
