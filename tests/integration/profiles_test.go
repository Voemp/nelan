package integration_test

import (
	"context"
	"image/color"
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
	"nelan/internal/ui/kit"
	"nelan/internal/vpn"
)

func TestUnifiedChallengeModalClickThenCode(t *testing.T) {
	captchaPNG := makeCaptchaPNG(t, 240, 120)

	var gotPoints [][2]int
	var gotCode string

	service, err := app.Open(filepath.Join(t.TempDir(), "config.json"), nil, func(ctx context.Context, _ vpn.Settings, ask func(context.Context, vpn.Challenge) (vpn.Answer, error)) (app.Session, error) {
		a1, err := ask(ctx, vpn.Challenge{
			Kind:    "click-captcha",
			Message: "请依次点击图中目标文字",
			Image:   captchaPNG,
		})
		if err != nil {
			return nil, err
		}
		gotPoints = a1.Points

		a2, err := ask(ctx, vpn.Challenge{
			Kind:     "code",
			CodeKind: "sms",
			Message:  "请输入短信验证码",
		})
		if err != nil {
			return nil, err
		}
		gotCode = a2.Text
		return &fakeSession{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	if err := service.SaveProfileWithPassword(store.Profile{
		ID:       "office",
		Name:     "办公网",
		Gateway:  "vpn.office.com",
		Method:   "auth/psw",
		Username: "bob",
	}, "pw123"); err != nil {
		t.Fatal(err)
	}

	tt := ui.NewTester(workspace.View(service, network.DefaultSOCKSAddress, workspace.NetworkOptions{}), 1080, 700)
	defer tt.Close()

	if err := tt.Click("登录 办公网"); err != nil {
		t.Fatal(err)
	}

	waitUntil(t, tt, "click-captcha modal shown", func() bool {
		return tt.HasText("图形点选验证") && tt.HasText("已选 0 处")
	})

	imgRect, ok := tt.Find("点选验证码图片")
	if !ok {
		t.Fatal("未找到点选验证码图片元素")
	}
	tt.ClickAt(ui.Point{X: imgRect.X + 40, Y: imgRect.Y + 35})
	tt.ClickAt(ui.Point{X: imgRect.X + 120, Y: imgRect.Y + 70})
	tt.Frame()
	if !tt.HasText("已选 2 处") {
		t.Fatalf("点击两次后应显示已选 2 处：%v", tt.Texts())
	}

	// Undo one point, then click another
	if err := tt.Click("撤销"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("已选 1 处") {
		t.Fatalf("撤销后应显示已选 1 处：%v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: imgRect.X + 160, Y: imgRect.Y + 80})
	tt.Frame()
	if !tt.HasText("已选 2 处") {
		t.Fatalf("再次点击后应显示已选 2 处：%v", tt.Texts())
	}

	// Render frame with numbered markers drawn over image
	if img := tt.Image(); img == nil || img.Bounds().Dx() == 0 {
		t.Fatal("点选验证码渲染图像为空")
	}

	// Submit click-captcha -> transitions in SAME modal to SMS code
	if err := tt.Click("提交验证"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "same modal transitioned to SMS code", func() bool {
		return tt.HasText("短信验证码") && tt.HasText("请输入短信验证码")
	})

	if err := tt.Click("短信验证码"); err != nil {
		t.Fatal(err)
	}
	tt.Type("654321")
	if err := tt.Click("提交验证"); err != nil {
		t.Fatal(err)
	}

	waitUntil(t, tt, "profile online and modal closed", func() bool {
		st := service.State()
		return len(st.Profiles) > 0 && st.Profiles[0].Status == app.Online && !tt.HasText("短信验证码")
	})

	if len(gotPoints) != 2 || gotCode != "654321" {
		t.Fatalf("验证回答不匹配：points=%v, code=%q", gotPoints, gotCode)
	}
	if !tt.HasText("接入点「办公网」已连接") {
		t.Fatalf("未展示连接成功 toast：%v", tt.Texts())
	}

	assertCleanUI(t, tt)
}

func TestTrayCompetingSubscriberAddProfileLoginAndSMSChallenge(t *testing.T) {
	secrets := newMemSecrets()
	loginStarted := make(chan struct{})
	allowChallenge := make(chan struct{})
	var gotSMSCode string

	service, err := app.Open(filepath.Join(t.TempDir(), "config.json"), secrets, func(ctx context.Context, _ vpn.Settings, ask func(context.Context, vpn.Challenge) (vpn.Answer, error)) (app.Session, error) {
		close(loginStarted)
		select {
		case <-allowChallenge:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		ans, err := ask(ctx, vpn.Challenge{
			Kind:     "code",
			CodeKind: "sms",
			Message:  "请输入网关发送的短信验证码。",
		})
		if err != nil {
			return nil, err
		}
		gotSMSCode = ans.Text
		return &fakeSession{
			resources: []routing.Resource{
				{
					AppID:     "app-intranet",
					AppName:   "内网门户",
					Domain:    "portal.corp.example.com",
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
	service.SetDetector(testPasswordGateway)

	// Simulate the desktop app's tray tooltip watcher + another competing Changes() reader.
	trayCtx, cancelTray := context.WithCancel(context.Background())
	defer cancelTray()
	trayUpdates := make(chan int, 16)
	go func() {
		ch, unsub := service.Subscribe()
		defer unsub()
		for {
			select {
			case <-ch:
				trayUpdates <- len(service.State().Profiles)
			case <-trayCtx.Done():
				return
			}
		}
	}()
	go func() {
		legacyCh := service.Changes()
		for {
			select {
			case <-legacyCh:
				_ = service.State()
			case <-trayCtx.Done():
				return
			}
		}
	}()

	tt := ui.NewTester(workspace.View(service, network.DefaultSOCKSAddress, workspace.NetworkOptions{}), 1080, 700)
	defer tt.Close()

	// 1) Add a new profile via the Add Profile modal and verify it appears immediately.
	if err := tt.Click("添加接入点"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(240 * time.Millisecond)
	if !tt.HasText("保存接入点") {
		t.Fatalf("添加接入点弹窗未打开：%v", tt.Texts())
	}

	if err := tt.Click("名称"); err != nil {
		t.Fatal(err)
	}
	tt.Type("公司内网")
	if err := tt.Click("网关地址"); err != nil {
		t.Fatal(err)
	}
	tt.Type("vpn.corp.example.com")
	if err := tt.Click("账号"); err != nil {
		t.Fatal(err)
	}
	tt.Type("alice")
	if err := tt.Click("密码"); err != nil {
		t.Fatal(err)
	}
	tt.Type("s3cr3t")
	if err := tt.Click("保存接入点"); err != nil {
		t.Fatal(err)
	}

	waitUntil(t, tt, "new profile immediately visible in Home list", func() bool {
		return tt.HasText("公司内网") && tt.HasText("未连接") && !tt.HasText("保存接入点")
	})

	// Competing tray subscriber should also have observed the added profile.
	select {
	case n := <-trayUpdates:
		if n != 1 {
			t.Fatalf("tray watcher profile count = %d, want 1", n)
		}
	case <-time.After(time.Second):
		t.Fatal("tray subscriber did not receive SaveProfile notification")
	}

	// 2) Click 登录 -> UI must immediately transition to 正在登录.
	if err := tt.Click("登录 公司内网"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-loginStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("connector did not start login")
	}
	waitUntil(t, tt, "UI transitioned to 正在登录", func() bool {
		return tt.HasText("正在登录")
	})

	// 3) Trigger SMS 2FA challenge -> modal must immediately pop up with 短信验证码.
	close(allowChallenge)
	waitUntil(t, tt, "SMS challenge modal popped up", func() bool {
		return tt.HasText("短信验证码") && tt.HasText("请输入网关发送的短信验证码。")
	})

	if err := tt.Click("短信验证码"); err != nil {
		t.Fatal(err)
	}
	tt.Type("849201")
	if err := tt.Click("提交验证"); err != nil {
		t.Fatal(err)
	}

	waitUntil(t, tt, "login completed to 已连接", func() bool {
		return tt.HasText("已连接") && tt.HasText("1 / 1 在线") && !tt.HasText("请输入网关发送的短信验证码。")
	})
	if gotSMSCode != "849201" {
		t.Fatalf("submitted SMS code = %q, want 849201", gotSMSCode)
	}

	assertCleanUI(t, tt)
}

func TestAutoLoginRaceAndQueuedProfileChallengeModal(t *testing.T) {
	p1Answer := make(chan string, 1)
	p2Answer := make(chan string, 1)

	service, err := app.Open(filepath.Join(t.TempDir(), "config.json"), nil, func(ctx context.Context, settings vpn.Settings, ask func(context.Context, vpn.Challenge) (vpn.Answer, error)) (app.Session, error) {
		if settings.Username == "u1" {
			ans, err := ask(ctx, vpn.Challenge{
				Kind:     "code",
				CodeKind: "sms",
				Message:  "节点1短信验证",
			})
			if err != nil {
				return nil, err
			}
			p1Answer <- ans.Text
			return &fakeSession{}, nil
		}
		ans, err := ask(ctx, vpn.Challenge{
			Kind:     "code",
			CodeKind: "totp",
			Message:  "节点2动态口令",
		})
		if err != nil {
			return nil, err
		}
		p2Answer <- ans.Text
		return &fakeSession{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	if err := service.SaveProfile(store.Profile{
		ID: "p1", Name: "节点1", Gateway: "vpn1.example.com", Method: "auth/smsCheckCode", Username: "u1", AutoLogin: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := service.SaveProfile(store.Profile{
		ID: "p2", Name: "节点2", Gateway: "vpn2.example.com", Method: "auth/smsCheckCode", Username: "u2", AutoLogin: true,
	}); err != nil {
		t.Fatal(err)
	}

	// Start auto-login right alongside creating workspace.View to exercise startup ordering.
	service.StartAutoLogin()

	tt := ui.NewTester(workspace.View(service, network.DefaultSOCKSAddress, workspace.NetworkOptions{}), 1080, 700)
	defer tt.Close()

	// The two logins run concurrently. Preserve the first challenge that
	// actually arrived, including when the second profile wins the race.
	type prompt struct{ message, field, answer string }
	first := prompt{"节点1短信验证", "短信验证码", "111222"}
	second := prompt{"节点2动态口令", "动态口令 (TOTP)", "333444"}
	waitUntil(t, tt, "first auto-login challenge modal opened", func() bool {
		return tt.HasText(first.message) || tt.HasText(second.message)
	})
	if tt.HasText(second.message) {
		first, second = second, first
	}
	if tt.HasText(second.message) {
		t.Fatal("two challenges shown simultaneously")
	}
	submit := func(p prompt) {
		t.Helper()
		if err := tt.Click(p.field); err != nil {
			t.Fatal(err)
		}
		tt.Type(p.answer)
		if err := tt.Click("提交验证"); err != nil {
			t.Fatal(err)
		}
	}
	submit(first)
	waitUntil(t, tt, "second profile queued challenge surfaced", func() bool {
		return tt.HasText(second.field) && tt.HasText(second.message) && !tt.HasText(first.message)
	})
	submit(second)

	waitUntil(t, tt, "both profiles online", func() bool {
		return tt.HasText("2 / 2 在线") && !tt.HasText(second.message) && !tt.HasText(first.message)
	})

	if got1, got2 := <-p1Answer, <-p2Answer; got1 != "111222" || got2 != "333444" {
		t.Fatalf("answers = (%q, %q), want (111222, 333444)", got1, got2)
	}

	assertCleanUI(t, tt)
}

func TestAutoLoginCancelHomeCardAndChallengeModal(t *testing.T) {
	t.Run("HomeCardCancelDuringAutoLogin", func(t *testing.T) {
		entered := make(chan struct{}, 1)
		service, err := app.Open(filepath.Join(t.TempDir(), "config.json"), nil, func(ctx context.Context, _ vpn.Settings, _ func(context.Context, vpn.Challenge) (vpn.Answer, error)) (app.Session, error) {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-ctx.Done()
			return nil, ctx.Err()
		})
		if err != nil {
			t.Fatal(err)
		}
		defer service.Close()

		if err := service.SaveProfile(store.Profile{
			ID:        "p1",
			Name:      "总部内网",
			Gateway:   "vpn1.example.com",
			Method:    "auth/smsCheckCode",
			Phone:     "13800138000",
			AutoLogin: true,
		}); err != nil {
			t.Fatal(err)
		}

		service.StartAutoLogin()
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("自动登录未进入连接流程")
		}

		tt := ui.NewTester(workspace.View(service, network.DefaultSOCKSAddress, workspace.NetworkOptions{}), 1080, 700)
		defer tt.Close()

		waitUntil(t, tt, "home card shows cancel login button", func() bool {
			return tt.HasText("正在登录") && tt.HasText("取消登录")
		})
		if err := tt.Click("取消登录 总部内网"); err != nil {
			t.Fatal(err)
		}
		waitUntil(t, tt, "profile returns to offline after home cancel", func() bool {
			st := service.State()
			return len(st.Profiles) == 1 && st.Profiles[0].Status == app.Offline && tt.HasText("未连接") && tt.HasText("登录") && !tt.HasText("取消登录")
		})
		if !tt.HasText("0 / 1 在线") {
			t.Fatalf("取消登录后首页状态文本异常：%v", tt.Texts())
		}
		assertCleanUI(t, tt)
	})

	t.Run("ChallengeModalCancelAndQueuedNext", func(t *testing.T) {
		service, err := app.Open(filepath.Join(t.TempDir(), "config.json"), nil, func(ctx context.Context, settings vpn.Settings, ask func(context.Context, vpn.Challenge) (vpn.Answer, error)) (app.Session, error) {
			if settings.Phone == "13800000001" {
				_, err := ask(ctx, vpn.Challenge{
					Kind:     "code",
					CodeKind: "sms",
					Message:  "节点1短信验证",
				})
				return nil, err
			}
			_, err := ask(ctx, vpn.Challenge{
				Kind:     "code",
				CodeKind: "totp",
				Message:  "节点2动态口令",
			})
			return nil, err
		})
		if err != nil {
			t.Fatal(err)
		}
		defer service.Close()

		if err := service.SaveProfile(store.Profile{
			ID:        "p1",
			Name:      "节点1",
			Gateway:   "vpn1.example.com",
			Method:    "auth/smsCheckCode",
			Phone:     "13800000001",
			AutoLogin: true,
		}); err != nil {
			t.Fatal(err)
		}
		if err := service.SaveProfile(store.Profile{
			ID:        "p2",
			Name:      "节点2",
			Gateway:   "vpn2.example.com",
			Method:    "auth/smsCheckCode",
			Phone:     "13800000002",
			AutoLogin: true,
		}); err != nil {
			t.Fatal(err)
		}

		service.StartAutoLogin()

		tt := ui.NewTester(workspace.View(service, network.DefaultSOCKSAddress, workspace.NetworkOptions{}), 1080, 700)
		defer tt.Close()

		waitUntil(t, tt, "first auto-login challenge modal opened", func() bool {
			return tt.HasText("短信验证码") && tt.HasText("节点1短信验证")
		})
		if err := tt.Click("取消登录"); err != nil {
			t.Fatal(err)
		}

		waitUntil(t, tt, "p1 offline and p2 challenge surfaced", func() bool {
			st := service.State()
			return len(st.Profiles) == 2 && st.Profiles[0].Status == app.Offline && st.Profiles[0].Pending == nil &&
				tt.HasText("动态口令 (TOTP)") && tt.HasText("节点2动态口令")
		})

		if err := tt.Click("取消登录"); err != nil {
			t.Fatal(err)
		}
		waitUntil(t, tt, "both profiles offline and challenge modal closed", func() bool {
			st := service.State()
			return len(st.Profiles) == 2 &&
				st.Profiles[0].Status == app.Offline &&
				st.Profiles[1].Status == app.Offline &&
				!tt.HasText("节点2动态口令") &&
				!tt.HasText("节点1短信验证")
		})
		assertCleanUI(t, tt)
	})
}

func TestEditProfileModalDeleteButtonOutlineAndDisabledWhenActive(t *testing.T) {
	service, err := app.Open(filepath.Join(t.TempDir(), "config.json"), nil, func(_ context.Context, _ vpn.Settings, _ func(context.Context, vpn.Challenge) (vpn.Answer, error)) (app.Session, error) {
		return &fakeSession{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	if err := service.SaveProfile(store.Profile{
		ID:       "p1",
		Name:     "总部内网",
		Gateway:  "vpn.example.com",
		Method:   "auth/psw",
		Username: "alice",
	}); err != nil {
		t.Fatal(err)
	}

	tt := ui.NewTester(workspace.View(service, network.DefaultSOCKSAddress, workspace.NetworkOptions{}), 1080, 700)
	defer tt.Close()

	light := kit.LightTheme()
	wantBorder := light.Resolve(kit.Tokens.DangerBorder)
	wantCardBg := light.Resolve(kit.Tokens.CardBg)
	absDiff := func(a, b uint8) int {
		if a > b {
			return int(a - b)
		}
		return int(b - a)
	}
	closeColor := func(gotR, gotG, gotB uint8, wantR, wantG, wantB uint8, tol int) bool {
		return absDiff(gotR, wantR) <= tol && absDiff(gotG, wantG) <= tol && absDiff(gotB, wantB) <= tol
	}

	// 1. Offline: open edit-profile modal and inspect "删除接入点" button size, outline pixels, and click behavior.
	if err := tt.Click("编辑 总部内网"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "edit profile modal opened", func() bool {
		return tt.HasText("编辑接入点") && tt.HasText("删除接入点")
	})
	tt.MoveTo(ui.Point{X: 2, Y: 2})
	tt.Advance(240 * time.Millisecond)

	btnInfo, ok := tt.AccessByRole(ui.RoleButton, "删除接入点")
	if !ok {
		t.Fatalf("未找到 RoleButton 删除接入点：%v", tt.Texts())
	}
	if btnInfo.Disabled {
		t.Fatal("离线状态下「删除接入点」按钮不应禁用")
	}
	if math.Abs(float64(btnInfo.Bounds.H-kit.ControlHeightMD)) > 0.5 {
		t.Fatalf("「删除接入点」按钮高度 = %v, want %v", btnInfo.Bounds.H, kit.ControlHeightMD)
	}
	btnRect := btnInfo.Bounds

	img := tt.Image()
	// Verify 1px danger outline border at rest on top and left edge midpoints, and transparent interior.
	// Modal is vertically centered, so btnRect.X/Y may be fractional (.5); check the 1px border band around the edge.
	midX := int(math.Round(float64(btnRect.X + btnRect.W/2)))
	midY := int(math.Round(float64(btnRect.Y + btnRect.H/2)))
	foundTopBorder := false
	var topSamples []color.RGBA
	for y := int(math.Floor(float64(btnRect.Y))) - 1; y <= int(math.Ceil(float64(btnRect.Y)))+1; y++ {
		px := img.RGBAAt(midX, y)
		topSamples = append(topSamples, px)
		if closeColor(px.R, px.G, px.B, wantBorder.R, wantBorder.G, wantBorder.B, 30) && int(px.R)-int(px.G) >= 20 {
			foundTopBorder = true
		}
	}
	if !foundTopBorder {
		t.Fatalf("「删除接入点」上边框未检测到 DangerBorder (rect=%+v, samples=%+v, want=%v)",
			btnRect, topSamples, wantBorder)
	}
	foundLeftBorder := false
	var leftSamples []color.RGBA
	for x := int(math.Floor(float64(btnRect.X))) - 1; x <= int(math.Ceil(float64(btnRect.X)))+1; x++ {
		px := img.RGBAAt(x, midY)
		leftSamples = append(leftSamples, px)
		if closeColor(px.R, px.G, px.B, wantBorder.R, wantBorder.G, wantBorder.B, 30) && int(px.R)-int(px.G) >= 20 {
			foundLeftBorder = true
		}
	}
	if !foundLeftBorder {
		t.Fatalf("「删除接入点」左边框未检测到 DangerBorder (rect=%+v, samples=%+v, want=%v)",
			btnRect, leftSamples, wantBorder)
	}
	interiorPx := img.RGBAAt(int(btnRect.X+btnRect.W)-6, int(btnRect.Y)+5)
	if !closeColor(interiorPx.R, interiorPx.G, interiorPx.B, wantCardBg.R, wantCardBg.G, wantCardBg.B, 2) {
		t.Fatalf("「删除接入点」静止内部背景像素 = rgb(%d,%d,%d), want 透明底透出 CardBg=%v",
			interiorPx.R, interiorPx.G, interiorPx.B, wantCardBg)
	}

	// Clicking opens the delete confirmation modal.
	if err := tt.Click("删除接入点"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "delete confirm modal opened", func() bool {
		return tt.HasText("删除接入点？") && tt.HasText("确认删除")
	})
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(240 * time.Millisecond)

	// 2. Active/online: open edit modal before connecting, then connect -> "删除接入点" becomes disabled and does not open delete confirmation modal.
	if err := tt.Click("编辑 总部内网"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "edit profile modal reopened", func() bool {
		return tt.HasText("编辑接入点") && tt.HasText("删除接入点")
	})
	if err := service.Connect("p1", "pw"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "profile online and delete disabled in modal", func() bool {
		st := service.State()
		return len(st.Profiles) == 1 && st.Profiles[0].Status == app.Online && tt.HasText("断开后可删除")
	})
	tt.Advance(240 * time.Millisecond)

	activeBtnInfo, ok := tt.AccessByRole(ui.RoleButton, "删除接入点")
	if !ok {
		t.Fatal("在线状态下未找到 RoleButton 删除接入点")
	}
	if !activeBtnInfo.Disabled {
		t.Fatal("在线状态下「删除接入点」按钮应保持禁用")
	}
	if math.Abs(float64(activeBtnInfo.Bounds.H-kit.ControlHeightMD)) > 0.5 {
		t.Fatalf("在线状态下「删除接入点」按钮高度 = %v, want %v", activeBtnInfo.Bounds.H, kit.ControlHeightMD)
	}
	_ = tt.Click("删除接入点")
	tt.Advance(200 * time.Millisecond)
	if tt.HasText("删除接入点？") {
		t.Fatal("在线状态下点击禁用的「删除接入点」不应打开删除确认弹窗")
	}

	assertCleanUI(t, tt)
}
