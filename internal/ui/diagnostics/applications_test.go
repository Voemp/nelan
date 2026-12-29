package diagnostics

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/egoist/mygo/ui"
	"nelan/internal/diagnosis"
	"nelan/internal/traffic"
)

func fakeApps(context.Context) ([]diagnosis.Application, error) {
	return []diagnosis.Application{
		{Name: "Game", PID: 11, Created: 101},
		{Name: "Game", PID: 12, Created: 102},
	}, nil
}

func chooseGame(t *testing.T, tt *ui.Tester) {
	t.Helper()
	click(t, tt, "读取应用列表")
	synctest.Wait()
	tt.Advance(32 * time.Millisecond)
	click(t, tt, "搜索应用名或 PID")
	tt.Type("12")
	tt.Advance(32 * time.Millisecond)
	click(t, tt, "选择")
	requireText(t, tt, "PID 12", "短时增强观察", "尚未取得请求证据")
}

func enterScope(t *testing.T, tt *ui.Tester) {
	t.Helper()
	click(t, tt, "短时增强观察")
	requireText(t, tt, "授权范围", "当前用户", "不读取正文", "内存", "30 秒")
	click(t, tt, "TCP 目标 IP 和端口")
	tt.Type("127.0.0.1:7890")
	tt.Advance(32 * time.Millisecond)
	requireText(t, tt, "PID 12  ·  TCP 127.0.0.1:7890  ·  30 秒")
}

func TestApplicationDeclineObserveStopDelete(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		lists, samples := 0, 0
		var grant diagnosis.Scope
		tt := testPage(t, 800, 920, func() Options {
			return Options{
				AppMode: true, Status: func() string { return "仅系统代理" }, Version: func() string { return "v42" },
				Applications: func(ctx context.Context) ([]diagnosis.Application, error) {
					lists++
					return fakeApps(ctx)
				},
				Sample: func(ctx context.Context, g diagnosis.Scope) (diagnosis.SocketState, error) {
					samples++
					grant = g
					return diagnosis.Established, nil
				},
				Check: func(context.Context, traffic.Record) (diagnosis.CheckResult, error) {
					t.Error("app flow started a network request")
					return diagnosis.CheckResult{}, nil
				},
			}
		})
		synctest.Wait()
		if lists != 0 || samples != 0 {
			t.Fatal("automatic process or connection inspection")
		}
		chooseGame(t, tt)
		click(t, tt, "没有连接记录")
		click(t, tt, diagnosis.UWP)
		requireText(t, tt, "地址族", "系统拒绝事件")
		enterScope(t, tt)
		click(t, tt, "暂不授权")
		synctest.Wait()
		if samples != 0 || lists != 1 || tt.HasText("127.0.0.1:7890") {
			t.Fatal("declined scope was kept or sampled")
		}
		requireText(t, tt, "仅系统代理", "v42", "尚不能确定", "不添加豁免")
		enterScope(t, tt)
		click(t, tt, "授权并开始")
		synctest.Wait()
		tt.Advance(time.Second)
		if samples != 1 || grant.App.PID != 12 || grant.App.Created != 102 ||
			grant.Target != netip.MustParseAddrPort("127.0.0.1:7890") || grant.Duration != 30*time.Second {
			t.Fatalf("%d samples for %+v", samples, grant)
		}
		requireText(t, tt, "观察中", "连接已建立", "正常本机代理", "请求数")
		click(t, tt, "停止观察")
		synctest.Wait()
		tt.Advance(time.Minute)
		requireText(t, tt, "已停止", "127.0.0.1:7890")
		click(t, tt, "删除观察结果")
		if tt.HasText("连接已建立") || tt.HasText("127.0.0.1:7890") || tt.HasText("最近匹配") {
			t.Fatalf("deleted evidence remained: %v", tt.Texts())
		}
		click(t, tt, "更换应用")
		requireText(t, tt, "读取应用列表")
	})
}

func TestObservationTimeoutDeleteAndNavigationRevokeTheGrant(t *testing.T) {
	for _, action := range []string{"到期", "删除观察结果", "更换应用", "连接记录"} {
		t.Run(action, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var canceled bool
				tt := testPage(t, 780, 800, func() Options {
					return Options{AppMode: true, Applications: fakeApps, Sample: func(ctx context.Context, _ diagnosis.Scope) (diagnosis.SocketState, error) {
						<-ctx.Done()
						canceled = true
						return diagnosis.Established, nil
					}}
				})
				chooseGame(t, tt)
				enterScope(t, tt)
				click(t, tt, "授权并开始")
				synctest.Wait()
				if action == "到期" {
					tt.Advance(31 * time.Second)
					requireText(t, tt, "已到时")
				} else {
					click(t, tt, action)
				}
				synctest.Wait()
				tt.Advance(time.Second)
				if !canceled || tt.HasText("最近匹配") || tt.HasText("停止观察") || (action != "到期" && tt.HasText("127.0.0.1:7890")) {
					t.Fatalf("canceled=%v stale view=%v", canceled, tt.Texts())
				}
			})
		})
	}
}

func TestMissingAccessKeepsManualAdvice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fail := true
		tt := testPage(t, 760, 830, func() Options {
			return Options{AppMode: true, Applications: func(ctx context.Context) ([]diagnosis.Application, error) {
				if fail {
					return nil, errors.New("sensitive")
				}
				return fakeApps(ctx)
			}, Sample: func(context.Context, diagnosis.Scope) (diagnosis.SocketState, error) {
				return diagnosis.NoSocket, errors.New("sensitive")
			}}
		})
		click(t, tt, "读取应用列表")
		synctest.Wait()
		tt.Advance(32 * time.Millisecond)
		requireText(t, tt, "无法读取应用列表", "人工检查", "短连接")
		fail = false
		chooseGame(t, tt)
		enterScope(t, tt)
		click(t, tt, "授权并开始")
		synctest.Wait()
		tt.Advance(time.Second)
		requireText(t, tt, "无法继续观察", "权限或平台能力不足", "人工核对")
		if tt.HasText("sensitive") || tt.HasText("停止观察") {
			t.Fatal(tt.Texts())
		}
	})
}

func TestUnsafeCheckInputDoesNotEnableAnAction(t *testing.T) {
	for _, host := range []string{"http://target.test/a", "a\nother", "a@b.test", "*", "0.0.0.0", "a,b", "", "x." + strings.Repeat("y", 64)} {
		r := exampleRecord()
		r.Host = host
		if checkRestriction(r) == "" {
			t.Errorf("could check %q", host)
		}
	}
	for _, reason := range []string{"安全接入会话失效", "loop", "疑似回送"} {
		r := exampleRecord()
		r.Reason = reason
		if checkRestriction(r) == "" {
			t.Errorf("unsafe retry with %q", reason)
		}
	}
}

func TestReproductionFindsCandidatesButNeverAttributesByName(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var selected *ui.Signal[string]
		var records *ui.Signal[[]traffic.Record]
		old := exampleRecord()
		other := old
		other.App, other.ID, other.Host = "GameHelper", "child", "helper.test"
		tt := testPage(t, 860, 840, func() Options {
			selected = ui.NewSignal(old.ID)
			records = ui.NewSignalFunc([]traffic.Record{old, other}, nil)
			return Options{
				AppMode: true, Applications: fakeApps, Records: records.Get, Selected: selected,
				CheckFrom: func() string { return "" },
				Check: func(context.Context, traffic.Record) (diagnosis.CheckResult, error) {
					t.Error("cannot run a check from an unknown location")
					return diagnosis.CheckResult{}, nil
				},
			}
		})
		chooseGame(t, tt)
		click(t, tt, "查找同名记录")
		requireText(t, tt, "名称相同不能证明属于同一实例", "没有匹配的连接")
		fresh := old
		fresh.ID, fresh.App, fresh.Host = "new", "C:\\demo\\Game", "new.test"
		records.Set([]traffic.Record{old, fresh, other})
		tt.Advance(32 * time.Millisecond)
		requireText(t, tt, "new.test")
		if selected.Peek() != old.ID || tt.HasText("helper.test") || tt.HasText("docs.test") || tt.HasText("实际命中") {
			t.Fatalf("automatically selected or included an unrelated candidate: %v", tt.Texts())
		}
		click(t, tt, "选择")
		if selected.Peek() != fresh.ID || tt.HasText("复测目标") {
			t.Fatal(tt.Texts())
		}
		requireText(t, tt, "复测发起位置未知", "实际命中")
		click(t, tt, "另选连接")
		requireText(t, tt, "helper.test", "docs.test", "new.test")
	})
}
