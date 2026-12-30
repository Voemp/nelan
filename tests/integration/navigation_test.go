package integration_test

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"nelan/internal/app"
	"nelan/internal/network"
	"nelan/internal/network/routing"
	"nelan/internal/store"
	"nelan/internal/ui"
	"nelan/internal/vpn"
)

func TestSidebarCollapseAndNavigation(t *testing.T) {
	service, err := app.Open(filepath.Join(t.TempDir(), "config.json"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	tt := ui.NewTester(workspace.View(service, network.DefaultSOCKSAddress, workspace.NetworkOptions{}), 1080, 700)
	defer tt.Close()

	if !tt.HasText("nelan") {
		t.Fatalf("展开状态应显示 nelan 标题：%v", tt.Texts())
	}

	// Collapse sidebar
	if err := tt.Click("收起侧边栏"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(240 * time.Millisecond)
	if wm, ok := tt.AccessNamed("nelan"); !ok || !wm.Offscreen || wm.Bounds.W != 0 {
		t.Fatalf("折叠状态应裁剪隐藏 nelan 文字：ok=%v info=%+v", ok, wm)
	}

	// Navigate while collapsed via aria-label
	if err := tt.Click("应用"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("暂无接入点") {
		t.Fatalf("未能切换到应用页面：%v", tt.Texts())
	}

	if err := tt.Click("覆写"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("YAML 覆写") {
		t.Fatalf("未能切换到覆写页面：%v", tt.Texts())
	}

	if err := tt.Click("日志"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("暂无运行日志") {
		t.Fatalf("未能切换到日志页面：%v", tt.Texts())
	}

	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("网络与代理") {
		t.Fatalf("未能切换到设置页面：%v", tt.Texts())
	}

	// Expand sidebar back by clicking the bottom toggle button ("展开侧边栏").
	if err := tt.Click("展开侧边栏"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(240 * time.Millisecond)
	if wm, ok := tt.AccessNamed("nelan"); !ok || wm.Offscreen || wm.Bounds.W <= 0 {
		t.Fatalf("展开后应恢复 nelan wordmark 可见：ok=%v info=%+v", ok, wm)
	}
	if toggleBtn, ok := tt.AccessByRole(ui.RoleButton, "收起侧边栏"); !ok || toggleBtn.Offscreen || toggleBtn.Bounds.W <= 0 {
		t.Fatalf("展开后应恢复「收起侧边栏」按钮：ok=%v info=%+v", ok, toggleBtn)
	}

	if err := tt.Click("首页"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("暂无接入点") || !tt.HasText("0 / 0 在线") || tt.HasText("0 活跃连接") || tt.HasText("↑ 0 B") || tt.HasText("↓ 0 B") {
		t.Fatalf("未能切换回首页：%v", tt.Texts())
	}

	assertCleanUI(t, tt)
}

func TestShortcutsAppsFilterLogsFilterAndWorstCase(t *testing.T) {
	secrets := newMemSecrets()

	// Build 120 apps for stress & virtualization verification.
	resources := make([]routing.Resource, 0, 120)
	for i := 1; i <= 120; i++ {
		appID := fmt.Sprintf("app-%03d", i)
		appName := fmt.Sprintf("企业核心业务应用服务平台-%03d", i)
		domain := fmt.Sprintf("svc-%03d.internal.corp.example.com", i)
		if i == 1 {
			appName = "OA 门户核心系统"
			domain = "oa-portal.corp.example.com"
		}
		resources = append(resources, routing.Resource{
			AppID:     appID,
			AppName:   appName,
			Domain:    domain,
			FirstPort: 443,
			LastPort:  443,
			Protocol:  "tcp",
		})
	}

	service, err := app.Open(filepath.Join(t.TempDir(), "config.json"), secrets, func(_ context.Context, _ vpn.Settings, _ func(context.Context, vpn.Challenge) (vpn.Answer, error)) (app.Session, error) {
		return &fakeSession{resources: resources}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	longName := "超长接入点名称测试-华东零信任核心办公接入网关节点-生产环境集群-01"
	longGW := "enterprise-zero-trust-gateway-east-01.corp.example.com:8443"
	if err := service.SaveProfileWithPassword(store.Profile{
		ID:        "p-long",
		Name:      longName,
		Gateway:   longGW,
		Method:    "auth/psw",
		Username:  "super.long.username@corp.example.com",
		Remember:  true,
		AutoLogin: true,
	}, "pw1"); err != nil {
		t.Fatal(err)
	}
	if err := service.SaveProfileWithPassword(store.Profile{
		ID:       "p-backup",
		Name:     "备援节点",
		Gateway:  "vpn-dr.corp.example.com",
		Method:   "auth/psw",
		Username: "alice",
		Remember: true,
	}, "pw2"); err != nil {
		t.Fatal(err)
	}

	// Populate 500 logs across INFO / WARN / ERROR.
	for i := 1; i <= 496; i++ {
		service.Logf(app.LogInfo, "健康检查流水日志 #%03d: 连接通道稳定", i)
	}
	service.Log(app.LogWarn, "告警事件: 备用链路延迟升高至 210ms")
	service.Log(app.LogWarn, "告警事件: DNS 缓存命中超时")
	service.Log(app.LogError, "严重错误: TUN 网卡初始化失败 (errno=5)")
	service.Log(app.LogError, "严重错误: 网关心跳握手被重置")

	// Render directly at minimum window size 840x560 (break-ui stress check).
	tt := ui.NewTester(workspace.View(service, network.DefaultSOCKSAddress, workspace.NetworkOptions{}), 840, 560)
	defer tt.Close()

	// Verify long profile buttons remain unclipped inside 840x560 viewport.
	loginRect, ok := tt.Find("登录 " + longName)
	if !ok || loginRect.W <= 0 || loginRect.X+loginRect.W > 840 {
		t.Fatalf("窄窗口下长名称卡片登录按钮被裁剪或越界: ok=%v rect=%+v", ok, loginRect)
	}

	// Connect both profiles individually (Home header no longer has "全部连接").
	if tt.HasText("全部连接") {
		t.Fatalf("首页不应展示「全部连接」按钮：%v", tt.Texts())
	}
	if err := tt.Click("登录 " + longName); err != nil {
		t.Fatalf("点击登录长名称节点失败：%v", err)
	}
	waitUntil(t, tt, "first profile connected", func() bool {
		return tt.HasText("1 / 2 在线")
	})
	tt.Advance(4200 * time.Millisecond) // Dismiss toast before clicking lower card at 840x560
	tt.Scroll(ui.Point{X: 500, Y: 400}, 0, 120)
	tt.Frame()
	if err := tt.Click("登录 备援节点"); err != nil {
		t.Fatalf("点击登录备援节点失败：%v", err)
	}
	waitUntil(t, tt, "all profiles connected", func() bool {
		return tt.HasText("2 / 2 在线") && !tt.HasText("在线运行")
	})

	// Ctrl+B toggles sidebar collapse & expand.
	tt.Key(ui.Cmd, ui.KeyB)
	tt.Advance(240 * time.Millisecond)
	if wm, ok := tt.AccessNamed("nelan"); !ok || !wm.Offscreen || wm.Bounds.W != 0 {
		t.Fatalf("Ctrl+B 应折叠侧边栏并裁剪隐藏 nelan：ok=%v info=%+v", ok, wm)
	}
	tt.Key(ui.Cmd, ui.KeyB)
	tt.Advance(240 * time.Millisecond)
	if wm, ok := tt.AccessNamed("nelan"); !ok || wm.Offscreen || wm.Bounds.W <= 0 {
		t.Fatalf("再次按 Ctrl+B 应展开侧边栏：ok=%v info=%+v", ok, wm)
	}
	if toggleBtn, ok := tt.AccessByRole(ui.RoleButton, "收起侧边栏"); !ok || toggleBtn.Offscreen {
		t.Fatalf("再次按 Ctrl+B 应恢复「收起侧边栏」按钮：ok=%v info=%+v", ok, toggleBtn)
	}

	// Ctrl+N opens Add Profile modal, Escape closes it.
	tt.Key(ui.Cmd, ui.KeyN)
	tt.Advance(240 * time.Millisecond)
	if !tt.HasText("保存接入点") {
		t.Fatalf("Ctrl+N 应打开添加接入点弹窗：%v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Advance(240 * time.Millisecond)
	if tt.HasText("保存接入点") {
		t.Fatalf("Escape 应关闭添加接入点弹窗：%v", tt.Texts())
	}

	// Ctrl+2 -> Apps page (120 virtualized apps), Ctrl+F focuses search, filter pills & batch actions.
	tt.Key(ui.Cmd, ui.Key2)
	tt.Frame()
	if !tt.HasText("已启用 120 / 120") {
		t.Fatalf("应用页面应显示 已启用 120 / 120：%v", tt.Texts())
	}

	// Atomic disable all, then enable all.
	if err := tt.Click("全部停用"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "all 120 apps disabled", func() bool {
		return tt.HasText("已启用 0 / 120")
	})
	if err := tt.Click("全部启用"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "all 120 apps enabled", func() bool {
		return tt.HasText("已启用 120 / 120")
	})

	// Disable app-001 so we can test 已停用 filter.
	if err := service.SetEnabled("p-long", "app-001", false); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "app-001 disabled", func() bool {
		return tt.HasText("已启用 119 / 120")
	})

	if err := tt.Click("已停用"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("OA 门户核心系统") {
		t.Fatalf("筛选「已停用」后应展示 OA 门户核心系统：%v", tt.Texts())
	}
	if err := tt.Click("全部"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	// Ctrl+F focuses app search input -> filter by keyword.
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Type("oa-portal")
	tt.Frame()
	if !tt.HasText("OA 门户核心系统") || tt.HasText("企业核心业务应用服务平台-002") {
		t.Fatalf("应用关键字搜索结果不正确：%v", tt.Texts())
	}

	// Ctrl+3 -> Override page.
	tt.Key(ui.Cmd, ui.Key3)
	tt.Frame()
	if !tt.HasText("YAML 覆写") || !tt.HasText("复制覆写") {
		t.Fatalf("Ctrl+3 未切换到覆写页面：%v", tt.Texts())
	}

	// Ctrl+4 -> Logs page (500+ virtualized logs), level filter & Ctrl+F keyword search.
	tt.Key(ui.Cmd, ui.Key4)
	tt.Frame()
	totalLogs := len(service.Logs().Entries())
	if totalLogs < 500 || !tt.HasText(fmt.Sprintf("%d 条", totalLogs)) {
		t.Fatalf("日志页面应显示 %d 条：%v", totalLogs, tt.Texts())
	}
	if err := tt.Click("ERROR"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(fmt.Sprintf("2 / %d 条", totalLogs)) || !tt.HasText("TUN 网卡初始化失败") {
		t.Fatalf("ERROR 级别筛选结果不正确：%v", tt.Texts())
	}
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Type("心跳握手")
	tt.Frame()
	if !tt.HasText(fmt.Sprintf("1 / %d 条", totalLogs)) || !tt.HasText("网关心跳握手被重置") {
		t.Fatalf("日志 Ctrl+F 搜索结果不正确：%v", tt.Texts())
	}

	// Ctrl+5 -> Settings page, Ctrl+1 -> Home page & DisconnectAll.
	tt.Key(ui.Cmd, ui.Key5)
	tt.Frame()
	if !tt.HasText("网络与代理") {
		t.Fatalf("Ctrl+5 未切换到设置页面：%v", tt.Texts())
	}
	tt.Key(ui.Cmd, ui.Key1)
	tt.Advance(4200 * time.Millisecond) // Let earlier stacked toasts auto-dismiss at 840x560
	tt.Scroll(ui.Point{X: 500, Y: 400}, 0, -200)
	tt.Frame()
	if err := tt.Click("断开 " + longName); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "first profile disconnected", func() bool {
		return tt.HasText("1 / 2 在线")
	})
	tt.Scroll(ui.Point{X: 500, Y: 400}, 0, 120)
	tt.Frame()
	if err := tt.Click("断开 备援节点"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "all profiles disconnected", func() bool {
		return tt.HasText("0 / 2 在线") && !tt.HasText("0 活跃连接") && !tt.HasText("↑ 0 B") && !tt.HasText("↓ 0 B") && !tt.HasText("待机")
	})

	assertCleanUI(t, tt)
}

func TestPageHeadersAligned(t *testing.T) {
	service, err := app.Open(filepath.Join(t.TempDir(), "config.json"), nil, func(_ context.Context, _ vpn.Settings, _ func(context.Context, vpn.Challenge) (vpn.Answer, error)) (app.Session, error) {
		return &fakeSession{
			resources: []routing.Resource{
				{
					AppID:     "app-oa",
					AppName:   "OA 审批系统",
					Domain:    "oa.example.com",
					FirstPort: 443,
					LastPort:  443,
					Protocol:  "tcp",
				},
			},
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	_ = service.SaveProfile(store.Profile{
		ID:       "p-office",
		Name:     "办公网",
		Gateway:  "office.example.com",
		Method:   "auth/psw",
		Username: "u1",
	})
	if err := service.Connect("p-office", "pw"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st := service.State(); len(st.Profiles) > 0 && st.Profiles[0].Status == app.Online {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	tt := ui.NewTester(workspace.View(service, network.DefaultSOCKSAddress, workspace.NetworkOptions{}), 1080, 700)
	defer tt.Close()

	assertAlignedMode := func(mode string, wantSidebarY float32) {
		t.Helper()
		sb, ok := tt.Find("sidebar")
		if !ok || sb.Y != wantSidebarY {
			t.Fatalf("%s 下 sidebar.Y = %v (ok=%v), want %.1f", mode, sb.Y, ok, wantSidebarY)
		}
		mainCard, ok := tt.Find("main-card")
		if !ok || mainCard.Y != wantSidebarY {
			t.Fatalf("%s 下 main-card.Y = %v (ok=%v), want %.1f", mode, mainCard.Y, ok, wantSidebarY)
		}
		if _, hasHeader := tt.Find("page-header"); hasHeader {
			t.Fatalf("%s 下不应再存在 page-header", mode)
		}
		if _, hasTitle := tt.Find("page-title"); hasTitle {
			t.Fatalf("%s 下不应再存在 page-title", mode)
		}
		t.Logf("%s: sidebar=%+v main-card=%+v", mode, sb, mainCard)
	}

	// 1. Fullscreen / default headless TitleBar{} (Height=0): titlebar collapses cleanly to 12px outer margin.
	assertAlignedMode("Fullscreen(initial)", 12)
	if !tt.DragRegionAt(ui.Point{X: 500, Y: 6}) || !tt.DragRegionAt(ui.Point{X: 100, Y: 38}) {
		t.Fatal("全屏顶部边距与侧边栏品牌区应支持拖拽窗口")
	}

	// 2. Windowed Windows TitleBarHeight=32 inset titlebar (Right=138 for caption buttons).
	tt.SetTitleBar(ui.TitleBar{Height: 32, Right: 138, Bottom: 32})
	tt.Frame()
	assertAlignedMode("Windowed-Windows(32px)", 32)
	if !tt.DragRegionAt(ui.Point{X: 500, Y: 16}) || !tt.DragRegionAt(ui.Point{X: 100, Y: 58}) {
		t.Fatal("Windows 32px 标题栏条带及侧边栏品牌拖拽区域未生效")
	}

	pages := []struct {
		nav      string
		controls []string
	}{
		{nav: "首页", controls: []string{"添加接入点"}},
		{nav: "应用", controls: []string{"全部启用", "全部停用"}},
		{nav: "覆写", controls: []string{"复制覆写"}},
		{nav: "日志", controls: []string{"清空"}},
		{nav: "设置", controls: []string{"监听地址", "统一入口端口"}},
	}

	verifyPagesAt := func(w, h float32) {
		t.Helper()
		for _, pg := range pages {
			if err := tt.Click(pg.nav); err != nil {
				t.Fatalf("%.0fx%.0f 切换到 %s 失败: %v", w, h, pg.nav, err)
			}
			tt.Frame()
			if _, hasHeader := tt.Find("page-header"); hasHeader {
				t.Fatalf("%.0fx%.0f 页面 %s 不应存在 page-header", w, h, pg.nav)
			}
			if _, hasTitle := tt.Find("page-title"); hasTitle {
				t.Fatalf("%.0fx%.0f 页面 %s 不应存在 page-title", w, h, pg.nav)
			}
			mainCard, ok := tt.Find("main-card")
			if !ok {
				t.Fatalf("%.0fx%.0f 页面 %s 未找到 main-card", w, h, pg.nav)
			}
			checkCtrl := func(ctrl string) {
				t.Helper()
				r, ok := tt.Find(ctrl)
				if !ok || r.W <= 0 || r.H <= 0 {
					t.Fatalf("%.0fx%.0f 页面 %s 未找到或隐藏了控件 %q: ok=%v rect=%+v", w, h, pg.nav, ctrl, ok, r)
				}
				if r.Y < 32 {
					t.Fatalf("%.0fx%.0f 页面 %s 控件 %q 顶边 %.1f 侵入 Windows 32px 标题栏控件区", w, h, pg.nav, ctrl, r.Y)
				}
				if r.X < mainCard.X || r.Y < mainCard.Y || r.X+r.W > mainCard.X+mainCard.W || r.Y+r.H > mainCard.Y+mainCard.H {
					t.Fatalf("%.0fx%.0f 页面 %s 控件 %q 越出 main-card (%+v): rect=%+v", w, h, pg.nav, ctrl, mainCard, r)
				}
				t.Logf("%.0fx%.0f page %s control %q bounds=(%.1f, %.1f, %.1fx%.1f)",
					w, h, pg.nav, ctrl, r.X, r.Y, r.W, r.H)
			}
			for _, ctrl := range pg.controls {
				checkCtrl(ctrl)
			}
			if pg.nav == "设置" {
				if r, ok := tt.Find("检查更新"); !ok || r.Y+r.H > mainCard.Y+mainCard.H {
					tt.Scroll(ui.Point{X: mainCard.X + mainCard.W/2, Y: mainCard.Y + mainCard.H/2}, 0, 500)
					tt.Frame()
				}
				checkCtrl("检查更新")
			}
		}
	}

	verifyPagesAt(1080, 700)

	// Verify minimum window width 840x560 keeps all relocated controls below 32px Windows strip and inside FloatingMainCard.
	tt.Resize(840, 560)
	verifyPagesAt(840, 560)

	// 3. Windowed macOS traffic lights (Height=32, Left=68, Bottom=22): slim 32px bar across full width, aligned at Y=32.
	tt.Resize(1080, 700)
	tt.SetTitleBar(ui.TitleBar{Height: 32, Left: 68, Bottom: 22})
	tt.Frame()
	assertAlignedMode("Windowed-macOS(32px)", 32)
	if err := tt.Click("首页"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if addBtn, ok := tt.Find("添加接入点"); !ok || math.Abs(float64((addBtn.X+addBtn.W)-(1080-12-1-24))) > 1 {
		t.Fatalf("macOS TitleBar 下添加接入点按钮右侧应与卡片内边距对齐 (1043): ok=%v rect=%+v", ok, addBtn)
	}

	// 4. Transition back to Fullscreen (TitleBar{} zero): collapses cleanly from 32px to 12px while staying aligned.
	tt.SetTitleBar(ui.TitleBar{})
	tt.Frame()
	assertAlignedMode("Fullscreen(re-entered)", 12)

	assertCleanUI(t, tt)
}

func TestSidebarCollapseSharedElementTransition(t *testing.T) {
	service, err := app.Open(filepath.Join(t.TempDir(), "config.json"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	tt := ui.NewTester(workspace.View(service, network.DefaultSOCKSAddress, workspace.NetworkOptions{}), 1080, 700)
	defer tt.Close()

	targets := []string{
		"sidebar-logo-image",
		"nav-home-icon",
		"nav-apps-icon",
		"nav-override-icon",
		"nav-logs-icon",
		"sidebar-toggle-icon",
		"nav-settings-icon",
	}

	capture := func() map[string]ui.Rect {
		out := make(map[string]ui.Rect, len(targets))
		for _, name := range targets {
			r, ok := tt.Find(name)
			if !ok {
				t.Fatalf("未找到元素 %q", name)
			}
			out[name] = r
		}
		return out
	}

	assertStationary := func(phase string, base, cur map[string]ui.Rect) {
		t.Helper()
		for _, name := range targets {
			b, c := base[name], cur[name]
			if c.X != b.X || c.Y != b.Y || c.W != b.W || c.H != b.H {
				t.Fatalf("%s 阶段 %q 发生位移或缩放: got=%+v want=%+v", phase, name, c, b)
			}
		}
	}

	expanded := capture()
	sbExpanded, ok := tt.Find("sidebar")
	if !ok || sbExpanded.W != 212 {
		t.Fatalf("展开状态 sidebar 宽度 = %v (ok=%v), want 212", sbExpanded.W, ok)
	}

	// Verify sidebar-toggle sits directly above nav-settings at the bottom of the sidebar.
	toggleRect, ok := tt.Find("收起侧边栏")
	if !ok {
		t.Fatal("未找到「收起侧边栏」按钮")
	}
	settingsRect, ok := tt.Find("设置")
	if !ok {
		t.Fatal("未找到「设置」导航项")
	}
	if toggleRect.Y+toggleRect.H >= settingsRect.Y || toggleRect.X != settingsRect.X {
		t.Fatalf("sidebar-toggle 应紧贴位于 nav-settings 正上方且同 X: toggle=%+v settings=%+v", toggleRect, settingsRect)
	}
	t.Logf("expanded sidebar=%.1f logo=(%.1f,%.1f) nav-home-icon=(%.1f,%.1f) toggle-icon=(%.1f,%.1f) toggle=(%.1f,%.1f,%.1fx%.1f) settings=(%.1f,%.1f,%.1fx%.1f)",
		sbExpanded.W,
		expanded["sidebar-logo-image"].X, expanded["sidebar-logo-image"].Y,
		expanded["nav-home-icon"].X, expanded["nav-home-icon"].Y,
		expanded["sidebar-toggle-icon"].X, expanded["sidebar-toggle-icon"].Y,
		toggleRect.X, toggleRect.Y, toggleRect.W, toggleRect.H,
		settingsRect.X, settingsRect.Y, settingsRect.W, settingsRect.H)

	// Collapse via bottom toggle button.
	if err := tt.Click("收起侧边栏"); err != nil {
		t.Fatal(err)
	}

	// Mid-transition (~100ms into 200ms transition).
	tt.Advance(100 * time.Millisecond)
	mid := capture()
	sbMid, _ := tt.Find("sidebar")
	if sbMid.W >= 212 || sbMid.W <= 68 {
		t.Fatalf("过渡中 sidebar 宽度应介于 68..212，实际=%v", sbMid.W)
	}
	assertStationary("mid-collapse(100ms)", expanded, mid)

	// Settled collapsed state (350ms total).
	tt.Advance(250 * time.Millisecond)
	collapsed := capture()
	sbCollapsed, _ := tt.Find("sidebar")
	if sbCollapsed.W != 68 {
		t.Fatalf("折叠状态 sidebar 宽度 = %v, want 68", sbCollapsed.W)
	}
	assertStationary("collapsed(350ms)", expanded, collapsed)

	// Pill shrinks cleanly to 44px width when collapsed.
	homePill, ok := tt.Find("首页")
	if !ok || homePill.W != 44 {
		t.Fatalf("折叠状态 nav-home 胶囊宽度 = %v (ok=%v), want 44", homePill.W, ok)
	}

	// Clicking logo while collapsed must NOT expand the sidebar.
	logoRect, ok := tt.Find("sidebar-logo")
	if !ok {
		t.Fatal("折叠状态下未找到 sidebar-logo")
	}
	tt.ClickAt(logoRect.Center())
	tt.Advance(250 * time.Millisecond)
	if sbStillCollapsed, _ := tt.Find("sidebar"); sbStillCollapsed.W != 68 {
		t.Fatalf("折叠状态下点击 sidebar-logo 不应展开侧边栏: width=%v, want 68", sbStillCollapsed.W)
	}

	// Bottom toggle button switches to enabled "展开侧边栏"; wordmark is clipped offscreen.
	toggleInfo, ok := tt.AccessByRole(ui.RoleButton, "展开侧边栏")
	if !ok || toggleInfo.Disabled {
		t.Fatalf("折叠状态下底部切换按钮应处于可用「展开侧边栏」状态: ok=%v info=%+v", ok, toggleInfo)
	}
	if wm, ok := tt.AccessNamed("nelan"); !ok || !wm.Offscreen || wm.Bounds.W != 0 {
		t.Fatalf("折叠状态 wordmark 应被裁剪不可见: ok=%v info=%+v", ok, wm)
	}

	// Click bottom toggle item to expand back to 212px without moving icons/logo/toggle-icon.
	if err := tt.Click("展开侧边栏"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(100 * time.Millisecond)
	assertStationary("mid-expand(100ms)", expanded, capture())

	tt.Advance(250 * time.Millisecond)
	sbReexpanded, _ := tt.Find("sidebar")
	if sbReexpanded.W != 212 {
		t.Fatalf("重新展开后 sidebar 宽度 = %v, want 212", sbReexpanded.W)
	}
	assertStationary("re-expanded(350ms)", expanded, capture())

	assertCleanUI(t, tt)
}

func TestControlHeightsUnifiedInPages(t *testing.T) {
	service, err := app.Open(filepath.Join(t.TempDir(), "config.json"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	tt := ui.NewTester(workspace.View(service, network.DefaultSOCKSAddress, workspace.NetworkOptions{}), 1080, 700)
	defer tt.Close()

	// Override page: Select, TextField, and Button must share canonical SizeMD height (36px).
	if err := tt.Click("覆写"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	for _, name := range []string{"接入点范围", "代理名称", "路由测试目标", "测试路由", "复制覆写"} {
		r, ok := tt.Find(name)
		if !ok {
			t.Fatalf("覆写页面未找到控件 %q", name)
		}
		if r.H != 36 {
			t.Fatalf("覆写页面控件 %q 高度 = %v, want 36 (bounds=%+v)", name, r.H, r)
		}
		t.Logf("override control %q height=%.1f", name, r.H)
	}

	// Logs page: search TextField uses canonical SizeSM height (32px).
	if err := tt.Click("日志"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if r, ok := tt.Find("筛选日志"); !ok || r.H != 32 {
		t.Fatalf("日志页搜索框高度 = %v (ok=%v), want 32", r.H, ok)
	}

	assertCleanUI(t, tt)
}

func TestNonClickableCardsHaveNoHover(t *testing.T) {
	service, err := app.Open(filepath.Join(t.TempDir(), "config.json"), nil, func(_ context.Context, _ vpn.Settings, _ func(context.Context, vpn.Challenge) (vpn.Answer, error)) (app.Session, error) {
		return &fakeSession{
			resources: []routing.Resource{
				{
					AppID:     "app-oa",
					AppName:   "OA 审批系统",
					Domain:    "oa.example.com",
					FirstPort: 443,
					LastPort:  443,
					Protocol:  "tcp",
				},
			},
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	if err := service.SaveProfile(store.Profile{
		ID:       "p-office",
		Name:     "办公网",
		Gateway:  "office.example.com",
		Method:   "auth/psw",
		Username: "alice",
	}); err != nil {
		t.Fatal(err)
	}
	if err := service.SaveProfile(store.Profile{
		ID:       "p-apps",
		Name:     "内网应用点",
		Gateway:  "apps.example.com",
		Method:   "auth/psw",
		Username: "bob",
	}); err != nil {
		t.Fatal(err)
	}

	tt := ui.NewTester(workspace.View(service, network.DefaultSOCKSAddress, workspace.NetworkOptions{}), 1080, 700)
	defer tt.Close()

	assertNoCardHoverEffect := func(label string) {
		t.Helper()
		tt.MoveTo(ui.Point{X: 4, Y: 4})
		tt.Advance(240 * time.Millisecond)

		rect, ok := tt.Find(label)
		if !ok {
			t.Fatalf("未找到卡片 %q", label)
		}
		for _, forbidden := range []string{"在线运行", "待机", "运行状态", "正在连接"} {
			if tt.HasText(forbidden) {
				t.Fatalf("Hero 卡片不应渲染 %q：%v", forbidden, tt.Texts())
			}
		}

		restImg := tt.Image()

		// Hover on the card's top-padding area away from any child buttons or switches.
		hoverPt := ui.Point{X: rect.X + rect.W/2, Y: rect.Y + 4}
		tt.MoveTo(hoverPt)
		tt.Advance(240 * time.Millisecond)
		hoverImg := tt.Image()

		minX := max(0, int(rect.X))
		minY := max(0, int(rect.Y))
		maxX := min(restImg.Bounds().Max.X, int(rect.X+rect.W))
		maxY := min(restImg.Bounds().Max.Y, int(rect.Y+rect.H))
		for y := minY; y < maxY; y++ {
			for x := minX; x < maxX; x++ {
				c1 := restImg.RGBAAt(x, y)
				c2 := hoverImg.RGBAAt(x, y)
				if c1 != c2 {
					t.Fatalf("不可点击卡片 %q 在悬停时外观发生变化：pixel(%d,%d) rest=%+v hover=%+v", label, x, y, c1, c2)
				}
			}
		}
	}

	// Home: Hero card, SOCKS5 card, System Proxy card, TUN Mode card, and offline Profile card must have no hover effect.
	for _, cardLabel := range []string{
		"home-hero-card",
		"home-socks-card",
		"home-proxy-card",
		"home-tun-card",
		"profile-card-p-office",
	} {
		assertNoCardHoverEffect(cardLabel)
	}

	// Connect p-apps so Hero card glows (online) and Apps page shows app-card-app-oa, then verify neither has a hover effect.
	if err := service.Connect("p-apps", "pw"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "p-apps online", func() bool {
		for _, p := range service.State().Profiles {
			if p.ID == "p-apps" && p.Status == app.Online {
				return true
			}
		}
		return false
	})
	tt.Advance(280 * time.Millisecond)
	tt.SetReduceMotion(true)
	assertNoCardHoverEffect("home-hero-card")
	tt.SetReduceMotion(false)

	if err := tt.Click("应用"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("内网应用点"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(240 * time.Millisecond)
	assertNoCardHoverEffect("app-card-app-oa")

	// Override: config card and code preview card must have no hover effect.
	if err := tt.Click("覆写"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	assertNoCardHoverEffect("override-config-card")
	assertNoCardHoverEffect("override-preview-card")

	// Settings: Open-source thanks card rows must have no hover effect.
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, 500)
	tt.Frame()
	if err := tt.Click("致谢开源项目"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, 500)
	tt.Frame()
	assertNoCardHoverEffect("thanks-card-MyGo")

	assertCleanUI(t, tt)
}
