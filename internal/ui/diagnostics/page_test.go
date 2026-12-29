package diagnostics

import (
	"context"
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"testing/synctest"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"nelan/internal/diagnosis"
	"nelan/internal/traffic"
	"nelan/internal/ui/kit"
)

func assertCleanUI(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if a, b, c := tt.Untracked(), tt.StaticEffects(), tt.OwnedWrites(); len(a)+len(b)+len(c) != 0 {
		t.Errorf("reactive graph: untracked=%v static=%v owned writes=%v", a, b, c)
	}
}

func testPage(t *testing.T, w, h float32, options func() Options) *ui.Tester {
	t.Helper()
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(kit.LightTheme())
		o := options()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(kit.Tokens.CardBg)).Children(func() { Page(o) })
	}, w, h)
	t.Cleanup(func() {
		assertCleanUI(t, tt)
		tt.Close()
	})
	return tt
}

func click(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("click %s: %v (%v)", label, err, tt.Texts())
	}
	tt.Advance(220 * time.Millisecond)
}

func requireText(t *testing.T, tt *ui.Tester, parts ...string) {
	t.Helper()
	for _, text := range parts {
		if !tt.HasText(text) {
			t.Fatalf("missing %q from %v", text, tt.Texts())
		}
	}
}

func capture(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	if dir := os.Getenv("NELAN_SCREENSHOT_DIR"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "diagnostics-"+name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
}

func exampleRecord() traffic.Record {
	return traffic.Record{
		ID: "r/41", State: traffic.Failed, App: "Mail", Host: "docs.test", Port: "443",
		Network: "tcp", Device: "A", Entry: "Mixed", Version: "v1", Seen: time.Unix(900000, 0),
		Rule: "DomainSuffix", Payload: "test", Chain: []string{"DIRECT"}, Reason: "连接超时",
	}
}

func TestConnectionChoiceDraftAndExplicitPolicyActions(t *testing.T) {
	var items *ui.Signal[[]traffic.Record]
	var selected *ui.Signal[string]
	r := exampleRecord()
	other := r
	other.ID, other.Host = "other", "calendar.test"
	action := ""
	tt := testPage(t, 880, 860, func() Options {
		items, selected = ui.NewSignalFunc([]traffic.Record{other, r}, nil), ui.NewSignal("")
		return Options{
			Records: items.Get, Selected: selected,
			Status: func() string { return "系统代理已开启" }, Version: func() string { return "v2" },
			Expected:     func(traffic.Record) string { return "开发" },
			Forecast:     func(traffic.Record) string { return "新策略" },
			OnConnection: func(r traffic.Record) { action = r.ID },
			OnFavorite:   func(r traffic.Record, v string) { action = "favorite " + r.ID + " " + v },
			OnRules:      func(r traffic.Record, v string) { action = "rules " + r.ID + " " + v },
			OnPreview:    func(r traffic.Record, v string) { action = "preview " + r.ID + " " + v },
		}
	})
	click(t, tt, "搜索应用、目标或出口")
	tt.Type("docs")
	tt.Advance(32 * time.Millisecond)
	click(t, tt, "选择")
	if selected.Peek() != r.ID || action != "" {
		t.Fatal("wrong record or automatic action")
	}
	requireText(t, tt, "系统代理已开启", "当前配置 v2", "配置 v1", "DIRECT", "开发", "与预期不同", "仅模拟", "建连超时")
	capture(t, tt, "record")
	click(t, tt, "临时预期")
	tt.Type("Work")
	r.Down = 50
	items.Set([]traffic.Record{r})
	tt.Advance(time.Second)
	requireText(t, tt, "Work", diagnosis.ReturnObserved)
	for _, tc := range []struct{ label, want string }{
		{"查看规则", "rules r/41 Work"}, {"收藏预期", "favorite r/41 Work"},
		{"预览修正", "preview r/41 Work"}, {"查看原连接", "r/41"},
	} {
		click(t, tt, tc.label)
		if action != tc.want {
			t.Fatalf("%s: got %s", tc.label, action)
		}
	}
	tt.Resize(880, 1150)
	click(t, tt, "仍然失败")
	requireText(t, tt, "用户反馈 · 仍然失败")
	click(t, tt, "清除反馈")
	requireText(t, tt, "原操作尚未验证")
	items.Set(nil)
	tt.Advance(32 * time.Millisecond)
	requireText(t, tt, "没有匹配的连接")
	click(t, tt, "从本机应用排查")
	requireText(t, tt, "读取应用列表", "短连接", "原操作尚未验证")
}

func TestNoCheckWithoutValidReviewedRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := exampleRecord()
		var version *ui.Signal[string]
		var calls int
		var result diagnosis.Verification
		tt := testPage(t, 880, 860, func() Options {
			version = ui.NewSignal("v2")
			return Options{
				Records: func() []traffic.Record { return []traffic.Record{r} }, Selected: ui.NewSignal(r.ID),
				CheckFrom: func() string { return "本机 B" }, Version: version.Get,
				Expected: func(traffic.Record) string { return "开发" },
				Check: func(ctx context.Context, in traffic.Record) (diagnosis.CheckResult, error) {
					calls++
					if _, ok := ctx.Deadline(); !ok || in.ID != r.ID {
						t.Error("not scoped")
					}
					in.ID, in.Version, in.Seen = "new", "v3", in.Seen.Add(time.Minute)
					in.Chain, in.State, in.Reason = []string{"egress", "开发"}, traffic.Active, ""
					return diagnosis.CheckResult{Record: in, Connected: true}, nil
				},
				OnVerified: func(_ traffic.Record, v diagnosis.Verification) { result = v },
			}
		})
		click(t, tt, "复测目标")
		requireText(t, tt, "从 本机 B 向 docs.test:443", "最多 15 秒", "当前配置 v2")
		click(t, tt, "取消")
		click(t, tt, "复测目标")
		version.Set("v3")
		tt.Advance(32 * time.Millisecond)
		requireText(t, tt, "复测条件已变化")
		_ = tt.Click("确认复测一次")
		synctest.Wait()
		if calls != 0 {
			t.Fatal("ran without fresh consent")
		}
		click(t, tt, "取消")
		click(t, tt, "复测目标")
		click(t, tt, "确认复测一次")
		synctest.Wait()
		tt.Advance(32 * time.Millisecond)
		if calls != 1 || result.Route.Verdict != diagnosis.RouteMatches || result.Reachability != diagnosis.ConnectedOnly ||
			result.Source.Version != "v3" || result.From != "本机 B" || result.At.IsZero() {
			t.Fatalf("%d calls, result %+v", calls, result)
		}
		requireText(t, tt, "配置 v1", "配置 v3", "复测命中", "复测响应", "原操作尚未验证", diagnosis.ConnectedOnly)
	})
}

func TestCheckCancellationAndStaleResponse(t *testing.T) {
	for _, action := range []string{"取消复测", "更换记录", "离开", "超时"} {
		t.Run(action, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var selected *ui.Signal[string]
				var canceled bool
				tt := testPage(t, 800, 700, func() Options {
					r := exampleRecord()
					selected = ui.NewSignal(r.ID)
					return Options{
						Records: func() []traffic.Record { return []traffic.Record{r} }, Selected: selected,
						Check: func(ctx context.Context, r traffic.Record) (diagnosis.CheckResult, error) {
							<-ctx.Done()
							canceled = true
							return diagnosis.CheckResult{Responded: true}, errors.New("sensitive")
						},
						OnVerified: func(traffic.Record, diagnosis.Verification) { t.Error("late result delivered") },
					}
				})
				click(t, tt, "复测目标")
				click(t, tt, "确认复测一次")
				synctest.Wait()
				requireText(t, tt, "正在复测")
				switch action {
				case "取消复测":
					click(t, tt, action)
				case "更换记录":
					selected.Set("gone")
					tt.Advance(time.Second)
				case "离开":
					click(t, tt, "应用连不上")
				case "超时":
					tt.Advance(checkLimit)
					requireText(t, tt, "本次复测超时")
				}
				synctest.Wait()
				tt.Advance(time.Second)
				if !canceled || tt.HasText("sensitive") || tt.HasText(diagnosis.Responded) {
					t.Fatalf("canceled=%v, %v", canceled, tt.Texts())
				}
			})
		})
	}
}

// Raster rendering uses shared workers. Keep these captures outside the
// isolated clocks used by the asynchronous cancellation tests.
func TestNarrowDarkReviewAndApplicationLayout(t *testing.T) {
	r := exampleRecord()
	r.App = "ExampleApplication"
	r.Host = "docs.very-long-subdomain.technical-department.test"
	r.ID = "run-46ffb1f/c/eb9304f8-94ca-41aa-a5e6-a90c5a59a86c/1510321730000000000"
	tt := testPage(t, 430, 760, func() Options {
		ui.Current().SetTheme(kit.DarkTheme())
		return Options{
			Selected: ui.NewSignal(r.ID), Records: func() []traffic.Record { return []traffic.Record{r} },
			Status: func() string { return "系统代理已启用 · TUN 未开启" }, Version: func() string { return "v42" },
			Applications: fakeApps, Expected: func(traffic.Record) string { return "开发" },
			OnRules: func(traffic.Record, string) {}, OnPreview: func(traffic.Record, string) {},
			OnFavorite: func(traffic.Record, string) {}, OnConnection: func(traffic.Record) {},
			Check: func(context.Context, traffic.Record) (diagnosis.CheckResult, error) {
				t.Error("layout review must not start a check")
				return diagnosis.CheckResult{}, nil
			},
		}
	})
	fits := func(labels ...string) {
		t.Helper()
		for _, label := range labels {
			box, ok := tt.Find(label)
			if !ok || box.X < 0 || box.W < 1 || box.X+box.W > 430.5 {
				t.Errorf("off screen: %q %v", label, box)
			}
		}
	}
	fits("另选连接", "查看原连接", "临时预期", "查看规则", "收藏预期", "预览修正", "复测目标")
	click(t, tt, "复测目标")
	fits("确认复测一次", "取消")
	capture(t, tt, "confirm-narrow-dark")
	click(t, tt, "应用连不上")
	capture(t, tt, "manual-narrow-dark")
	click(t, tt, "读取应用列表")
	deadline := time.Now().Add(3 * time.Second)
	for !tt.HasText("PID 12") {
		if time.Now().After(deadline) {
			t.Fatal("application picker did not load")
		}
		runtime.Gosched()
		if tt.FrameRequested() {
			tt.Frame()
		}
	}
	click(t, tt, "选择")
	click(t, tt, "短时增强观察")
	click(t, tt, "TCP 目标 IP 和端口")
	tt.Type("[::1]:7890")
	tt.Advance(64 * time.Millisecond)
	fits("暂不授权", "授权并开始", "观察时长")
	requireText(t, tt, "TCP [::1]:7890")
	capture(t, tt, "grant-narrow-dark")
	tt.Resize(980, 720)
	capture(t, tt, "grant-dark")
	click(t, tt, "暂不授权")
}
