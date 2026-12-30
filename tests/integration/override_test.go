package integration_test

import (
	"context"
	"math"
	"net/netip"
	"path/filepath"
	"strings"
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

func TestOverridePageAndRouteTester(t *testing.T) {
	secrets := newMemSecrets()
	service, err := app.Open(filepath.Join(t.TempDir(), "config.json"), secrets, func(_ context.Context, settings vpn.Settings, _ func(context.Context, vpn.Challenge) (vpn.Answer, error)) (app.Session, error) {
		if strings.Contains(settings.Gateway, "office.example.com") {
			return &fakeSession{
				resources: []routing.Resource{
					{
						AppID:     "app-gitlab",
						AppName:   "内部 GitLab",
						Domain:    "gitlab.corp.example.com",
						FirstPort: 443,
						LastPort:  443,
						Protocol:  "tcp",
					},
					{
						AppID:     "app-cidr",
						AppName:   "办公内网网段",
						First:     netip.MustParseAddr("10.30.0.0"),
						Last:      netip.MustParseAddr("10.30.0.255"),
						FirstPort: 443,
						LastPort:  443,
						Protocol:  "tcp",
					},
					{
						AppID:     "app-ssh",
						AppName:   "跳板机 SSH",
						First:     netip.MustParseAddr("10.20.0.10"),
						Last:      netip.MustParseAddr("10.20.0.10"),
						FirstPort: 22,
						LastPort:  22,
						Protocol:  "tcp",
					},
					{
						AppID:     "app-shared",
						AppName:   "统一认证平台",
						Domain:    "shared.corp.example.com",
						FirstPort: 443,
						LastPort:  443,
						Protocol:  "tcp",
					},
				},
			}, nil
		}
		return &fakeSession{
			resources: []routing.Resource{
				{
					AppID:     "app-shared-dev",
					AppName:   "研发统一认证",
					Domain:    "shared.corp.example.com",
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

	_ = service.SaveProfileWithPassword(store.Profile{
		ID:       "p-office",
		Name:     "办公网",
		Gateway:  "office.example.com",
		Method:   "auth/psw",
		Username: "alice",
		Remember: true,
	}, "pw1")
	_ = service.SaveProfileWithPassword(store.Profile{
		ID:       "p-dev",
		Name:     "研发网",
		Gateway:  "dev.example.com",
		Method:   "auth/psw",
		Username: "bob",
		Remember: true,
	}, "pw2")

	if err := service.Connect("p-office", ""); err != nil {
		t.Fatal(err)
	}
	if err := service.Connect("p-dev", ""); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st := service.State()
		if len(st.Profiles) == 2 && st.Profiles[0].Status == app.Online && st.Profiles[1].Status == app.Online {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := service.SetEnabled("p-office", "app-ssh", false); err != nil {
		t.Fatal(err)
	}

	tt := ui.NewTester(workspace.View(service, network.DefaultSOCKSAddress, workspace.NetworkOptions{}), 1080, 700)
	defer tt.Close()

	// Switch to Override page via Ctrl+3
	tt.Key(ui.Cmd, ui.Key3)
	tt.Frame()
	if !tt.HasText("覆写") || !tt.HasText("JS 脚本") || !tt.HasText("YAML 覆写") || !tt.HasText("2 域名 · 1 CIDR") {
		t.Fatalf("覆写页面初始渲染不正确：%v", tt.Texts())
	}
	if !tt.HasText("function main(config) {") {
		t.Fatalf("覆写页面应默认显示 JS 脚本：%v", tt.Texts())
	}

	// Switch to YAML tab for YAML-specific checks.
	if err := tt.Click("YAML 覆写"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(240 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("'IP-CIDR,10.30.0.0/24,nelan,no-resolve'") {
		t.Fatalf("YAML 默认应包含 no-resolve CIDR 规则：%v", tt.Texts())
	}

	// Toggle no-resolve OFF -> rule loses ,no-resolve
	if err := tt.Click("no-resolve"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("'IP-CIDR,10.30.0.0/24,nelan'") || tt.HasText(",no-resolve") {
		t.Fatalf("关闭 no-resolve 后规则未更新：%v", tt.Texts())
	}
	if err := tt.Click("no-resolve"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	// Change proxy node name
	if err := tt.Click("代理名称"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("CorpProxy")
	tt.Frame()
	if !tt.HasText("'DOMAIN,gitlab.corp.example.com,CorpProxy'") {
		t.Fatalf("修改代理名称后 YAML 规则未更新：%v", tt.Texts())
	}

	// Switch to JS 脚本 tab
	if err := tt.Click("JS 脚本"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(240 * time.Millisecond)
	if !tt.HasText("function main(config) {") || !tt.HasText(`"DOMAIN,gitlab.corp.example.com,CorpProxy",`) {
		t.Fatalf("JS 覆写脚本内容不正确：%v", tt.Texts())
	}

	// Switch to 规则集 tab
	if err := tt.Click("规则集"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(240 * time.Millisecond)
	if !tt.HasText("payload:") || !tt.HasText("'DOMAIN,gitlab.corp.example.com'") {
		t.Fatalf("规则集内容不正确：%v", tt.Texts())
	}

	// Click 复制覆写 -> copies to clipboard, morphs to 已复制, fires toast, restores after 1.5s
	if err := tt.Click("复制覆写"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(50 * time.Millisecond)
	clip := tt.Clipboard()
	if !strings.Contains(clip, "payload:") || !strings.Contains(clip, "'DOMAIN,gitlab.corp.example.com'") {
		t.Fatalf("复制的规则集内容不正确：%q", clip)
	}
	if !tt.HasText("已复制") || !tt.HasText("已复制 Rule-Provider 规则集") {
		t.Fatalf("复制后未展示 morph 或成功 toast：%v", tt.Texts())
	}
	tt.Advance(1600 * time.Millisecond)
	if !tt.HasText("复制覆写") {
		t.Fatalf("1.5s 后复制按钮未恢复：%v", tt.Texts())
	}
	tt.Advance(3000 * time.Millisecond) // Let copy toast auto-dismiss before clicking bottom-right 测试路由

	// Route Tester: Ctrl+F focuses input -> matched case
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Type("gitlab.corp.example.com")
	if err := tt.Click("测试路由"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("已命中") || !tt.HasText("办公网 · 内部 GitLab · gitlab.corp.example.com · 443 tcp") {
		t.Fatalf("路由测试 matched 结果不正确：%v", tt.Texts())
	}

	// Route Tester: disabled case + 立即启用 -> becomes matched
	if err := tt.Click("路由测试目标"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("10.20.0.10:22")
	if err := tt.Click("测试路由"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("应用已停用") || !tt.HasText("立即启用") {
		t.Fatalf("路由测试 disabled 结果不正确：%v", tt.Texts())
	}
	if err := tt.Click("立即启用"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "disabled app re-enabled and route matched", func() bool {
		return tt.HasText("已命中") && tt.HasText("跳板机 SSH")
	})

	// Route Tester: unmatched case (click input first so pointer leaves bottom-right toast, allowing auto-dismiss)
	if err := tt.Click("路由测试目标"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(4500 * time.Millisecond)
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("unknown.public.com")
	if err := tt.Click("测试路由"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("未匹配") {
		t.Fatalf("路由测试 unmatched 结果不正确：%v", tt.Texts())
	}

	// Route Tester: conflict case -> pin choice -> delete choice
	if err := tt.Click("路由测试目标"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("shared.corp.example.com")
	if err := tt.Click("测试路由"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("路由冲突") {
		t.Fatalf("路由测试 conflict 结果不正确：%v", tt.Texts())
	}
	if err := tt.Click("固定归属到 研发网"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "choice pinned and route matched", func() bool {
		return tt.HasText("已命中") && tt.HasText("shared.corp.example.com:443 → 研发网 ×")
	})

	// 成功提示 toast 自动消失需 4 秒且可能遮挡胶囊，胶囊入场折叠过渡也未完成；
	// 先按虚拟时钟推过 toast 生命周期并等过渡动画结束，再点击。
	tt.Advance(4200 * time.Millisecond)
	waitUntil(t, tt, "过渡动画结束", func() bool { return !tt.Animating() })

	// Delete saved choice via pill
	if err := tt.Click("移除路由归属 shared.corp.example.com:443"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "choice deleted and conflict restored", func() bool {
		return !tt.HasText("已固定归属：") && tt.HasText("路由冲突")
	})

	assertCleanUI(t, tt)
}

func TestOverridePageConfigCardAndLayout(t *testing.T) {
	secrets := newMemSecrets()
	service, err := app.Open(filepath.Join(t.TempDir(), "config.json"), secrets, func(_ context.Context, settings vpn.Settings, _ func(context.Context, vpn.Challenge) (vpn.Answer, error)) (app.Session, error) {
		if strings.Contains(settings.Gateway, "office.example.com") {
			return &fakeSession{
				resources: []routing.Resource{
					{
						AppID:     "app-gitlab",
						AppName:   "内部 GitLab",
						Domain:    "gitlab.corp.example.com",
						FirstPort: 443,
						LastPort:  443,
						Protocol:  "tcp",
					},
					{
						AppID:     "app-ssh",
						AppName:   "跳板机 SSH",
						Domain:    "ssh.corp.example.com",
						FirstPort: 22,
						LastPort:  22,
						Protocol:  "tcp",
					},
					{
						AppID:     "app-cidr",
						AppName:   "办公内网网段",
						First:     netip.MustParseAddr("10.30.0.0"),
						Last:      netip.MustParseAddr("10.30.0.255"),
						FirstPort: 443,
						LastPort:  443,
						Protocol:  "tcp",
					},
				},
			}, nil
		}
		return &fakeSession{
			resources: []routing.Resource{
				{
					AppID:     "app-backup",
					AppName:   "灾备控制台",
					Domain:    "backup.corp.example.com",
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

	_ = service.SaveProfileWithPassword(store.Profile{
		ID:       "p-office",
		Name:     "办公网",
		Gateway:  "office.example.com",
		Method:   "auth/psw",
		Username: "alice",
		Remember: true,
	}, "pw1")
	_ = service.SaveProfileWithPassword(store.Profile{
		ID:       "p-backup",
		Name:     "灾备网",
		Gateway:  "backup.example.com",
		Method:   "auth/psw",
		Username: "bob",
		Remember: true,
	}, "pw2")

	// Connect both profiles so both have known resources, then disconnect p-backup. Also disable app-ssh.
	if err := service.Connect("p-office", ""); err != nil {
		t.Fatal(err)
	}
	if err := service.Connect("p-backup", ""); err != nil {
		t.Fatal(err)
	}
	waitOnlineDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(waitOnlineDeadline) {
		st := service.State()
		if len(st.Profiles) == 2 && st.Profiles[0].Status == app.Online && st.Profiles[1].Status == app.Online {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := service.Disconnect("p-backup", false); err != nil {
		t.Fatal(err)
	}
	for time.Now().Before(waitOnlineDeadline) {
		st := service.State()
		if len(st.Profiles) == 2 && st.Profiles[1].Status == app.Offline {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := service.SetEnabled("p-office", "app-ssh", false); err != nil {
		t.Fatal(err)
	}

	tt := ui.NewTester(workspace.View(service, network.DefaultSOCKSAddress, workspace.NetworkOptions{}), 1080, 700)
	defer tt.Close()

	if err := tt.Click("覆写"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	// 1. JS mode (default): no guide comments, labels, aligned 36px controls, and generous code preview.
	removedGuides := []string{
		"粘贴到 Clash Verge Rev",
		"在 Clash Verge Rev / Mihomo Party 中新建 JS 覆写脚本",
		"作为 Mihomo Rule-Provider 规则集 payload 使用",
	}
	assertNoGuideText := func(mode string) {
		t.Helper()
		for _, g := range removedGuides {
			if tt.HasText(g) {
				t.Fatalf("%s 模式不应显示已移除的引导注释 %q：%v", mode, g, tt.Texts())
			}
		}
		if tt.HasText("Clash Verge") {
			t.Fatalf("%s 模式不应显示 \"Clash Verge\" 字样：%v", mode, tt.Texts())
		}
	}
	assertNoGuideText("JS")
	for _, wantText := range []string{"接入点范围", "代理名称", "规则筛选", "输出格式"} {
		if !tt.HasText(wantText) {
			t.Fatalf("覆写控制卡片缺少标签 %q：%v", wantText, tt.Texts())
		}
	}

	scopeRect, ok := tt.Find("接入点范围")
	if !ok || scopeRect.H != 36 {
		t.Fatalf("接入点范围控件异常：ok=%v rect=%+v", ok, scopeRect)
	}
	proxyRect, ok := tt.Find("代理名称")
	if !ok || proxyRect.H != 36 {
		t.Fatalf("代理名称控件异常：ok=%v rect=%+v", ok, proxyRect)
	}
	if math.Abs(float64(scopeRect.Y-proxyRect.Y)) > 0.5 {
		t.Fatalf("接入点范围 (Y=%.1f) 与代理名称 (Y=%.1f) 未垂直对齐", scopeRect.Y, proxyRect.Y)
	}

	previewRect, ok := tt.Find("覆写代码预览")
	if !ok || previewRect.H < 200 {
		t.Fatalf("1080x700 下代码预览区高度不足：ok=%v rect=%+v", ok, previewRect)
	}
	mainCard, ok := tt.Find("main-card")
	if !ok {
		t.Fatal("未找到 main-card")
	}
	for _, ctrl := range []string{"override-config-card", "override-preview-card", "路由测试目标", "测试路由"} {
		r, found := tt.Find(ctrl)
		if !found || r.W <= 0 || r.H <= 0 {
			t.Fatalf("1080x700 缺少控件 %q: ok=%v rect=%+v", ctrl, found, r)
		}
		if r.X < mainCard.X || r.Y < mainCard.Y || r.X+r.W > mainCard.X+mainCard.W || r.Y+r.H > mainCard.Y+mainCard.H {
			t.Fatalf("1080x700 控件 %q 越出 main-card (%+v): rect=%+v", ctrl, mainCard, r)
		}
	}

	if info, found := tt.AccessByRole(ui.RoleTextField, "代理名称"); !found || info.Disabled {
		t.Fatalf("JS 模式下代理名称应可用：found=%v info=%+v", found, info)
	}

	// 2. YAML mode: no guide comments, proxy name stays enabled.
	if err := tt.Click("YAML 覆写"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(240 * time.Millisecond)
	assertNoGuideText("YAML")
	if info, found := tt.AccessByRole(ui.RoleTextField, "代理名称"); !found || info.Disabled {
		t.Fatalf("YAML 模式下代理名称应可用：found=%v info=%+v", found, info)
	}

	// 3. RuleSet mode: no guide comments, proxy name disabled with hint.
	if err := tt.Click("规则集"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(240 * time.Millisecond)
	assertNoGuideText("规则集")
	if !tt.HasText("（规则集不使用）") {
		t.Fatalf("规则集模式缺少禁用提示：%v", tt.Texts())
	}
	if info, found := tt.AccessByRole(ui.RoleTextField, "代理名称"); !found || !info.Disabled {
		t.Fatalf("规则集模式下代理名称应禁用：found=%v info=%+v", found, info)
	}

	// Switching back to YAML re-enables proxy name input and hides RuleSet hint.
	if err := tt.Click("YAML 覆写"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(240 * time.Millisecond)
	assertNoGuideText("YAML")
	if info, found := tt.AccessByRole(ui.RoleTextField, "代理名称"); !found || info.Disabled {
		t.Fatalf("切回 YAML 模式后代理名称应恢复可用：found=%v info=%+v", found, info)
	}
	if tt.HasText("（规则集不使用）") {
		t.Fatalf("切回 YAML 模式后状态未还原：%v", tt.Texts())
	}

	// 4. All 4 grouped option checkboxes work cleanly and update preview.
	// 仅已启用: toggling off exposes disabled ssh.corp.example.com
	if tt.HasText("'DOMAIN,ssh.corp.example.com,nelan'") {
		t.Fatalf("默认开启「仅已启用」不应包含已停用应用：%v", tt.Texts())
	}
	if err := tt.Click("仅已启用"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("'DOMAIN,ssh.corp.example.com,nelan'") {
		t.Fatalf("取消「仅已启用」后应包含已停用应用：%v", tt.Texts())
	}
	if err := tt.Click("仅已启用"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	// 仅在线: toggling off exposes offline backup.corp.example.com
	if tt.HasText("'DOMAIN,backup.corp.example.com,nelan'") {
		t.Fatalf("默认开启「仅在线」不应包含离线接入点：%v", tt.Texts())
	}
	if err := tt.Click("仅在线"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("'DOMAIN,backup.corp.example.com,nelan'") {
		t.Fatalf("取消「仅在线」后应包含离线接入点：%v", tt.Texts())
	}
	if err := tt.Click("仅在线"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	// no-resolve: toggling off removes ,no-resolve
	if !tt.HasText("'IP-CIDR,10.30.0.0/24,nelan,no-resolve'") {
		t.Fatalf("默认开启 no-resolve 应包含 ,no-resolve：%v", tt.Texts())
	}
	if err := tt.Click("no-resolve"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("'IP-CIDR,10.30.0.0/24,nelan'") || tt.HasText(",no-resolve") {
		t.Fatalf("取消 no-resolve 后规则未更新：%v", tt.Texts())
	}

	// 分组注释: toggling off removes group comment line
	if !tt.HasText("  # 办公网 · 内部 GitLab") {
		t.Fatalf("默认开启分组注释应包含分组注释行：%v", tt.Texts())
	}
	if err := tt.Click("分组注释"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("  # 办公网 · 内部 GitLab") {
		t.Fatalf("取消分组注释后不应再显示分组注释：%v", tt.Texts())
	}

	// 5. Smaller 900x640 window preserves non-clipped layout and generous code preview.
	tt.Resize(900, 640)
	tt.Frame()
	smallMain, ok := tt.Find("main-card")
	if !ok {
		t.Fatal("900x640 下未找到 main-card")
	}
	smallPreview, ok := tt.Find("覆写代码预览")
	if !ok || smallPreview.H < 150 {
		t.Fatalf("900x640 下代码预览高度不足：ok=%v rect=%+v", ok, smallPreview)
	}
	for _, ctrl := range []string{"override-config-card", "override-preview-card", "路由测试目标", "测试路由"} {
		r, found := tt.Find(ctrl)
		if !found || r.X < smallMain.X || r.Y < smallMain.Y || r.X+r.W > smallMain.X+smallMain.W || r.Y+r.H > smallMain.Y+smallMain.H {
			t.Fatalf("900x640 控件 %q 越出 main-card (%+v): ok=%v rect=%+v", ctrl, smallMain, found, r)
		}
	}

	assertCleanUI(t, tt)
}
