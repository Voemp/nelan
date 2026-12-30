package workspace

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"nelan/internal/app"
	"nelan/internal/store"
	"nelan/internal/vpn"
)

func openAuthForm(t *testing.T, detect app.GatewayDetector) (*app.Service, *ui.Tester) {
	t.Helper()
	svc, err := app.Open(filepath.Join(t.TempDir(), "config.json"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	svc.SetDetector(detect)
	tt := ui.NewTester(View(svc, "127.0.0.1:1080", NetworkOptions{}), 1080, 700)
	t.Cleanup(func() {
		assertCleanUI(t, tt)
		tt.Close()
		svc.Close()
	})
	clickAuthControl(t, tt, "添加接入点")
	clickAuthControl(t, tt, "名称")
	tt.Type("办公网")
	clickAuthControl(t, tt, "网关地址")
	tt.Type("vpn.example.test")
	return svc, tt
}

func clickAuthControl(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	tt.Advance(250 * time.Millisecond)
}

func waitForAuthText(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !tt.HasText(label) {
		tt.Advance(20 * time.Millisecond)
		if time.Now().After(deadline) {
			t.Fatalf("waiting for %q, got %v", label, tt.Texts())
		}
	}
	tt.Advance(250 * time.Millisecond)
}

type blockingProfileSecrets struct {
	testSecrets
	started chan struct{}
	release chan error
}

type deniedSPASecrets struct{ testSecrets }

func (s deniedSPASecrets) Get(key string) ([]byte, error) {
	if strings.HasSuffix(key, ".spa") {
		return nil, errors.New("private vault detail")
	}
	return s.testSecrets.Get(key)
}

func TestProfileDiscoveryDoesNotDropUnreadableSPA(t *testing.T) {
	svc, err := app.Open(filepath.Join(t.TempDir(), "config.json"), deniedSPASecrets{testSecrets{}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	var calls atomic.Int32
	svc.SetDetector(func(context.Context, string) (vpn.GatewayAuth, error) {
		calls.Add(1)
		return vpn.GatewayAuth{}, errors.New("unexpected network access")
	})
	if err := svc.SaveProfile(store.Profile{ID: "office", Name: "办公网", Gateway: "vpn.example.test"}); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(View(svc, "", NetworkOptions{}), 1080, 700)
	defer tt.Close()
	defer assertCleanUI(t, tt)
	clickAuthControl(t, tt, "编辑 办公网")
	clickAuthControl(t, tt, "检测")
	waitForAuthText(t, tt, "无法读取已保存的安全码")
	if calls.Load() != 0 || tt.HasText("private vault detail") || tt.HasText("unexpected network access") {
		t.Fatalf("vault failure triggered insecure discovery or exposed details: %v", tt.Texts())
	}
}

func (s blockingProfileSecrets) Set(key string, value []byte) error {
	select {
	case s.started <- struct{}{}:
	default:
	}
	select {
	case err := <-s.release:
		if err != nil {
			return err
		}
		return s.testSecrets.Set(key, value)
	case <-time.After(3 * time.Second):
		return errors.New("test secret write timed out")
	}
}

func TestProfileSaveCannotBeDismissedWhileWriting(t *testing.T) {
	secrets := blockingProfileSecrets{testSecrets{}, make(chan struct{}, 1), make(chan error, 1)}
	svc, err := app.Open(filepath.Join(t.TempDir(), "config.json"), secrets, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	svc.SetDetector(func(context.Context, string) (vpn.GatewayAuth, error) {
		return vpn.GatewayAuth{}, errors.New("offline")
	})
	p := store.Profile{ID: "office", Name: "办公网", Gateway: "vpn.example.test", Remember: true}
	if err := svc.SaveProfile(p); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(View(svc, "", NetworkOptions{}), 1080, 700)
	defer tt.Close()
	defer assertCleanUI(t, tt)
	defer close(secrets.release)
	clickAuthControl(t, tt, "编辑 办公网")
	clickAuthControl(t, tt, "安全码（SPA）")
	tt.Type("fc14116030915409")
	clickAuthControl(t, tt, "保存接入点")
	select {
	case <-secrets.started:
	case <-time.After(time.Second):
		t.Fatal("secret write did not begin")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Advance(300 * time.Millisecond)
	if !tt.HasText("编辑接入点") {
		t.Fatal("Escape dismissed a pending save")
	}
	secrets.release <- errors.New("vault unavailable")
	waitForAuthText(t, tt, "无法更新登录凭据或安全码，请检查系统凭据库")
	if !tt.HasText("编辑接入点") {
		t.Fatal("failed save should leave the draft open for retry")
	}
	secrets.release <- nil
	clickAuthControl(t, tt, "保存接入点")
	waitForAuthText(t, tt, "接入点已保存")
	if tt.HasText("编辑接入点") || !svc.HasSavedSPA(p.ID) {
		t.Fatal("save retry should persist the draft and dismiss the editor")
	}
}

func TestRedetectKeepsAutomaticDomainAndSavedPassword(t *testing.T) {
	secrets := testSecrets{}
	svc, err := app.Open(filepath.Join(t.TempDir(), "config.json"), secrets, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	p := store.Profile{ID: "a", Name: "办公网", Gateway: "vpn.example.test", AutoLogin: true, Username: "alice"}
	if err := svc.SaveProfileWithPassword(p, "test-password"); err != nil {
		t.Fatal(err)
	}
	svc.SetDetector(func(context.Context, string) (vpn.GatewayAuth, error) {
		return vpn.GatewayAuth{DefaultDomain: "corp", Options: []vpn.AuthOption{
			{AuthType: "auth/psw", LoginDomain: "corp", AuthName: "企业账号", Supported: true},
			{AuthType: "auth/psw", LoginDomain: "other", AuthName: "其他账号", Supported: true},
		}}, nil
	})
	tt := ui.NewTester(View(svc, "", NetworkOptions{}), 1080, 700)
	defer tt.Close()
	defer assertCleanUI(t, tt)
	for _, changed := range []bool{false, true} {
		clickAuthControl(t, tt, "编辑 办公网")
		clickAuthControl(t, tt, "检测")
		waitForAuthText(t, tt, "企业账号")
		if changed {
			clickAuthControl(t, tt, "认证域")
			clickAuthControl(t, tt, "其他账号")
		}
		clickAuthControl(t, tt, "保存接入点")
		if changed {
			waitForAuthText(t, tt, "登录身份已变更，请重新输入密码")
		} else {
			waitForAuthText(t, tt, "接入点已保存")
		}
		if svc.State().Profiles[0].Domain != "" || string(secrets["a.password"]) != "test-password" {
			t.Fatal("detection silently changed the profile or cleared its password")
		}
	}
}

func TestFailedPasswordSaveKeepsEditorOpen(t *testing.T) {
	secrets := blockingProfileSecrets{testSecrets{}, make(chan struct{}, 1), make(chan error, 1)}
	svc, err := app.Open(filepath.Join(t.TempDir(), "config.json"), secrets, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	p := store.Profile{ID: "a", Name: "办公网", Gateway: "vpn.example.test", Remember: true}
	if err := svc.SaveProfile(p); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(View(svc, "", NetworkOptions{}), 1080, 700)
	defer tt.Close()
	defer assertCleanUI(t, tt)
	clickAuthControl(t, tt, "编辑 办公网")
	clickAuthControl(t, tt, "密码")
	tt.Type("test-password")
	secrets.release <- errors.New("private write failure")
	clickAuthControl(t, tt, "保存接入点")
	waitForAuthText(t, tt, "无法保存密码")
	if !tt.HasText("编辑接入点") || tt.HasText("接入点已保存") || tt.HasText("private write failure") {
		t.Fatalf("incorrect failed save feedback: %v", tt.Texts())
	}
	secrets.release <- nil
	clickAuthControl(t, tt, "保存接入点")
	waitForAuthText(t, tt, "接入点已保存")
	if string(secrets.testSecrets["a.password"]) != "test-password" {
		t.Fatal("password draft lost on retry")
	}
}

func TestAutoLoginRememberHintAndOptIn(t *testing.T) {
	secrets := testSecrets{}
	svc, err := app.Open(filepath.Join(t.TempDir(), "config.json"), secrets, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	p := store.Profile{ID: "a", Name: "办公网", Gateway: "vpn.example.test", Username: "alice"}
	if err := svc.SaveProfileWithCredentials(p, "temporary", "", false); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(View(svc, "", NetworkOptions{}), 1080, 700)
	defer tt.Close()
	defer assertCleanUI(t, tt)
	clickAuthControl(t, tt, "编辑 办公网")
	clickAuthControl(t, tt, "应用启动时自动登录")
	waitForAuthText(t, tt, "密码只供本次登录使用")
	if len(secrets) != 0 {
		t.Fatal("auto login implicitly persisted credentials")
	}
	clickAuthControl(t, tt, "记住登录信息")
	if tt.HasText("密码只供本次登录使用") {
		t.Fatal("warning still visible after opt-in")
	}
	clickAuthControl(t, tt, "保存接入点")
	waitForAuthText(t, tt, "接入点已保存")
	if string(secrets["a.password"]) != "temporary" || !svc.State().Profiles[0].AutoLogin {
		t.Fatal("lost password or auto-login setting")
	}
}

func TestProfileAuthAutoDetectFiltersAndPersistsSource(t *testing.T) {
	svc, tt := openAuthForm(t, func(_ context.Context, _ string) (vpn.GatewayAuth, error) {
		return vpn.GatewayAuth{DefaultDomain: "local", Options: []vpn.AuthOption{
			{AuthType: "auth/psw", LoginDomain: "corp", AuthName: "企业账号", Supported: true},
			{AuthType: "auth/psw", LoginDomain: "local", AuthName: "本地密码认证", Supported: true},
			{AuthType: "auth/psw", LoginDomain: "branch", AuthName: "企业账号", Supported: true},
			{AuthType: "auth/cas", LoginDomain: "sso", AuthName: "统一身份认证", Supported: true},
			{AuthType: "auth/qrcode", LoginDomain: "qr", AuthName: "扫码登录"},
		}}, nil
	})
	if !tt.HasText(automaticDomain) {
		t.Fatalf("missing automatic domain: %v", tt.Texts())
	}
	clickAuthControl(t, tt, "账号")
	waitForAuthText(t, tt, "本地密码认证")
	clickAuthControl(t, tt, "认证方式")
	if !tt.HasText("浏览器登录（CAS）") || tt.HasText("短信验证码") || tt.HasText("扫码登录") || tt.HasText("浏览器登录（OAuth2）") {
		t.Fatalf("unexpected primary methods: %v", tt.Texts())
	}
	clickAuthControl(t, tt, "浏览器登录（CAS）")
	if !tt.HasText("统一身份认证") || tt.HasText("密码") {
		t.Fatalf("CAS source did not replace password controls: %v", tt.Texts())
	}
	clickAuthControl(t, tt, "认证域")
	if tt.HasText("本地密码认证") || tt.HasText("企业账号") || !tt.HasText("sso") {
		t.Fatalf("CAS domain list includes unrelated sources: %v", tt.Texts())
	}
	clickAuthControl(t, tt, "统一身份认证")
	clickAuthControl(t, tt, "认证方式")
	clickAuthControl(t, tt, "账号密码")
	if !tt.HasText("本地密码认证") || !tt.HasText("local") {
		t.Fatalf("password method did not restore its default: %v", tt.Texts())
	}
	clickAuthControl(t, tt, "认证域")
	if tt.HasText("统一身份认证") || !tt.HasText("corp") || !tt.HasText("branch") {
		t.Fatalf("unexpected password sources: %v", tt.Texts())
	}
	clickAuthControl(t, tt, "企业账号 · branch")
	clickAuthControl(t, tt, "保存接入点")
	waitForAuthText(t, tt, "编辑 办公网")
	profiles := svc.State().Profiles
	if len(profiles) != 1 || profiles[0].Domain != "branch" || profiles[0].Method != "auth/psw" {
		t.Fatalf("wrong source saved: %+v", profiles)
	}
	clickAuthControl(t, tt, "编辑 办公网")
	clickAuthControl(t, tt, "检测")
	waitForAuthText(t, tt, "企业账号")
	if !tt.HasText("branch") || tt.HasText("local") {
		t.Fatalf("saved source replaced on re-detection: %v", tt.Texts())
	}
}

func TestProfileAuthSavedDetectedDomainReopensAsSelect(t *testing.T) {
	svc, tt := openAuthForm(t, func(context.Context, string) (vpn.GatewayAuth, error) {
		return vpn.GatewayAuth{DefaultDomain: "local", Options: []vpn.AuthOption{
			{AuthType: "auth/psw", LoginDomain: "local", AuthName: "本地密码认证", Supported: true},
			{AuthType: "auth/psw", LoginDomain: "corp", AuthName: "企业账号", Supported: true},
		}}, nil
	})
	clickAuthControl(t, tt, "检测")
	waitForAuthText(t, tt, "本地密码认证")
	clickAuthControl(t, tt, "认证域")
	clickAuthControl(t, tt, "企业账号 · corp")
	clickAuthControl(t, tt, "保存接入点")
	waitForAuthText(t, tt, "编辑 办公网")
	profiles := svc.State().Profiles
	if len(profiles) != 1 || profiles[0].Domain != "corp" || profiles[0].GatewayAuth == nil {
		t.Fatalf("saved source or detected options missing: %+v", profiles)
	}
	clickAuthControl(t, tt, "编辑 办公网")
	if tt.HasText("手动认证域") || !tt.HasText("企业账号") {
		t.Fatalf("saved detected domain reverted to manual input: %v", tt.Texts())
	}
	clickAuthControl(t, tt, "认证域")
	if !tt.HasText("本地密码认证") || !tt.HasText("corp") {
		t.Fatalf("saved detected domains are not selectable: %v", tt.Texts())
	}
}

func TestEditingSPAInvalidatesDetectedSourcesButKeepsDomain(t *testing.T) {
	for _, supported := range []bool{true, false} {
		_, tt := openAuthForm(t, func(context.Context, string) (vpn.GatewayAuth, error) {
			return vpn.GatewayAuth{Options: []vpn.AuthOption{{
				AuthType: "auth/psw", LoginDomain: "staff", AuthName: "员工账号", Supported: supported,
			}}}, nil
		})
		clickAuthControl(t, tt, "检测")
		if supported {
			waitForAuthText(t, tt, "员工账号")
		} else {
			waitForAuthText(t, tt, "暂无可用方式")
		}
		clickAuthControl(t, tt, "安全码（SPA）")
		tt.Type("fc14116030915409")
		tt.Advance(300 * time.Millisecond)
		if tt.HasText("员工账号") || tt.HasText("暂无可用方式") || !tt.HasText("账号密码") {
			t.Fatalf("previous SPA discovery still controls the editor: %v", tt.Texts())
		}
		if field, ok := tt.AccessByRole(ui.RoleTextField, "手动认证域"); supported && (!ok || field.Value != "staff") {
			t.Fatalf("selected domain lost when editing SPA: field=%+v", field)
		}
		if save, ok := tt.AccessByRole(ui.RoleButton, "保存接入点"); !ok || save.Disabled {
			t.Fatal("old discovery should no longer disable saving")
		}
	}
}

func TestProfileAuthSavedSPAIsScopedToOriginalGateway(t *testing.T) {
	svc, err := app.Open(filepath.Join(t.TempDir(), "config.json"), testSecrets{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	const code = "fc14116030915409"
	p := store.Profile{ID: "spa", Name: "办公网", Gateway: "vpn.example.test", Method: "auth/psw"}
	if err := svc.SaveProfileWithCredentials(p, "", code, false); err != nil {
		t.Fatal(err)
	}
	svc.SetDetector(func(_ context.Context, _ string) (vpn.GatewayAuth, error) {
		return vpn.GatewayAuth{DefaultDomain: "corp", Options: []vpn.AuthOption{
			{AuthType: "auth/psw", LoginDomain: "local", AuthName: "本地密码认证", Supported: true},
			{AuthType: "auth/psw", LoginDomain: "corp", AuthName: "企业账号", Supported: true},
		}}, nil
	})
	tt := ui.NewTester(View(svc, "127.0.0.1:1080", NetworkOptions{}), 1080, 700)
	defer tt.Close()
	clickAuthControl(t, tt, "编辑 办公网")
	clickAuthControl(t, tt, "检测")
	waitForAuthText(t, tt, "企业账号")
	if logs := svc.Logs().FormatAll(); !strings.Contains(logs, "已启用 SPA 安全码") || strings.Contains(logs, code) {
		t.Fatal("original gateway should use its saved security code without logging it")
	}
	svc.Logs().Clear()
	clickAuthControl(t, tt, "网关地址")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("VPN.EXAMPLE.TEST:443")
	tt.Advance(250 * time.Millisecond)
	if !tt.HasText("清除已保存的安全码") || !tt.HasText("企业账号") {
		t.Fatal("equivalent gateway should keep its saved SPA code and selected auth source")
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("other.example.test")
	clickAuthControl(t, tt, "账号")
	waitForAuthText(t, tt, "企业账号")
	if logs := svc.Logs().FormatAll(); !strings.Contains(logs, "other.example.test") || strings.Contains(logs, "已启用 SPA 安全码") {
		t.Fatal("automatic detection should not carry a saved security code to a new host")
	}
	if !tt.HasText("安全码（SPA）") || tt.HasText("清除已保存的安全码") {
		t.Fatalf("unexpected security code fields after changing gateways: %v", tt.Texts())
	}
	assertCleanUI(t, tt)
}

func TestProfileAndLoginFormsRespectRememberOptOut(t *testing.T) {
	for _, form := range []string{"profile", "login"} {
		t.Run(form, func(t *testing.T) {
			secrets := testSecrets{}
			svc, err := app.Open(filepath.Join(t.TempDir(), "config.json"), secrets,
				func(_ context.Context, settings vpn.Settings, _ func(context.Context, vpn.Challenge) (vpn.Answer, error)) (app.Session, error) {
					if settings.Password != "one-time-password" {
						return nil, errors.New("missing one-time password")
					}
					return &mockRouteSession{}, settings.Save([]byte("one-time-session"))
				})
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Close()
			p := store.Profile{ID: "office", Name: "办公网", Gateway: "vpn.example.test", Method: "auth/psw", Remember: true}
			if err := svc.SaveProfile(p); err != nil {
				t.Fatal(err)
			}
			tt := ui.NewTester(View(svc, "127.0.0.1:1080", NetworkOptions{}), 1080, 700)
			defer tt.Close()
			defer assertCleanUI(t, tt)
			if form == "profile" {
				clickAuthControl(t, tt, "编辑 办公网")
				clickAuthControl(t, tt, "密码")
				tt.Type("one-time-password")
				clickAuthControl(t, tt, "记住登录信息")
				clickAuthControl(t, tt, "保存接入点")
				waitForAuthText(t, tt, "接入点已保存")
				clickAuthControl(t, tt, "登录 办公网")
			} else {
				clickAuthControl(t, tt, "登录 办公网")
				clickAuthControl(t, tt, "密码")
				tt.Type("one-time-password")
				clickAuthControl(t, tt, "保存密码以便下次自动登录")
				clickAuthControl(t, tt, "立即登录")
			}
			waitForAuthText(t, tt, "断开 办公网")
			if svc.State().Profiles[0].Remember || svc.HasSavedPassword(p.ID) || len(secrets) != 0 {
				t.Fatal("unchecking remember still retained credentials after login")
			}
		})
	}
}

func TestProfileAuthOfflineManualAndAutomaticDomain(t *testing.T) {
	svc, tt := openAuthForm(t, func(context.Context, string) (vpn.GatewayAuth, error) {
		return vpn.GatewayAuth{}, errors.New("测试网关离线")
	})
	tt.Key(0, ui.KeyEnter)
	waitForAuthText(t, tt, "测试网关离线")
	clickAuthControl(t, tt, "认证域")
	clickAuthControl(t, tt, manualDomain)
	clickAuthControl(t, tt, "手动认证域")
	tt.Type("staff")
	clickAuthControl(t, tt, "保存接入点")
	waitForAuthText(t, tt, "编辑 办公网")
	if got := svc.State().Profiles[0].Domain; got != "staff" {
		t.Fatalf("manual domain = %q", got)
	}
	clickAuthControl(t, tt, "编辑 办公网")
	clickAuthControl(t, tt, "认证域")
	clickAuthControl(t, tt, automaticDomain)
	if tt.HasText("手动认证域") || !tt.HasText(automaticDomain) {
		t.Fatal("switching to automatic did not dismiss the manual domain field")
	}
	clickAuthControl(t, tt, "保存接入点")
	// The home card's edit button is already present behind the modal.
	// The editor only closes after this save has completed successfully.
	deadline := time.Now().Add(3 * time.Second)
	for tt.HasText("编辑接入点") {
		tt.Advance(20 * time.Millisecond)
		if time.Now().After(deadline) {
			t.Fatalf("saving the automatic domain did not close the editor: %v", tt.Texts())
		}
	}
	if got := svc.State().Profiles[0].Domain; got != "" {
		t.Fatalf("automatic selection retained stale domain %q", got)
	}
}

func TestProfileAuthSlowDetectionKeepsNewUserSelection(t *testing.T) {
	release := make(chan struct{}, 1)
	defer close(release)
	_, tt := openAuthForm(t, func(context.Context, string) (vpn.GatewayAuth, error) {
		<-release
		return vpn.GatewayAuth{Options: []vpn.AuthOption{
			{AuthType: "auth/psw", LoginDomain: "local", AuthName: "本地密码认证", Supported: true},
		}}, nil
	})
	clickAuthControl(t, tt, "检测")
	clickAuthControl(t, tt, "认证域")
	clickAuthControl(t, tt, manualDomain)
	clickAuthControl(t, tt, "手动认证域")
	tt.Type("staff")
	release <- struct{}{}
	waitForAuthText(t, tt, "检测")
	if !tt.HasText("手动认证域") || tt.HasText("本地密码认证") {
		t.Fatalf("late result replaced a manual edit: %v", tt.Texts())
	}
}

func TestProfileAuthDiscardsLateResultsAndBlocksUnsupportedLogin(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan struct{})
	release := make(chan struct{}, 1)
	returned := make(chan struct{})
	svc, tt := openAuthForm(t, func(ctx context.Context, gateway string) (vpn.GatewayAuth, error) {
		if gateway != "vpn.example.test" {
			return vpn.GatewayAuth{Options: []vpn.AuthOption{{AuthType: "auth/qrcode"}}}, nil
		}
		close(started)
		<-ctx.Done()
		close(canceled)
		<-release
		defer close(returned)
		return vpn.GatewayAuth{Options: []vpn.AuthOption{{AuthType: "auth/psw", AuthName: "过期结果", Supported: true}}}, nil
	})
	defer close(release)
	clickAuthControl(t, tt, "检测")
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("discovery did not start")
	}
	clickAuthControl(t, tt, "网关地址")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("new.example.test")
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("editing the gateway did not cancel discovery")
	}
	clickAuthControl(t, tt, "检测")
	waitForAuthText(t, tt, "网关未提供当前版本支持的主认证方式")
	release <- struct{}{}
	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Fatal("old gateway did not return")
	}
	tt.Advance(250 * time.Millisecond)
	if tt.HasText("账号密码") || tt.HasText("过期结果") || !tt.HasText("暂无可用方式") {
		t.Fatalf("unsupported gateway showed static methods: %v", tt.Texts())
	}
	if save, ok := tt.AccessByRole(ui.RoleButton, "保存接入点"); !ok || !save.Disabled {
		t.Fatalf("saving an unusable profile must be disabled: %+v", save)
	}
	clickAuthControl(t, tt, "aTrust")
	clickAuthControl(t, tt, "EasyConnect")
	if tt.HasText("认证域") || tt.HasText("检测") || len(svc.State().Profiles) > 0 {
		t.Fatalf("stale aTrust controls after switching protocols: %v", tt.Texts())
	}
}

func TestProfileTCPCompat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	seen := make(chan bool, 1)
	svc, err := app.Open(path, nil, func(_ context.Context, settings vpn.Settings, _ func(context.Context, vpn.Challenge) (vpn.Answer, error)) (app.Session, error) {
		seen <- settings.TCPCompat
		return nil, errors.New("test connector")
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	if err := svc.SaveProfile(store.Profile{ID: "a", Name: "办公网", Gateway: "vpn.example.test", Username: "alice"}); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(View(svc, "", NetworkOptions{}), 1080, 700)
	defer tt.Close()
	defer assertCleanUI(t, tt)
	clickAuthControl(t, tt, "编辑 办公网")
	tt.Scroll(ui.Point{X: 540, Y: 420}, 0, 500)
	tt.Advance(100 * time.Millisecond)
	clickAuthControl(t, tt, "TCP 隧道兼容模式")
	clickAuthControl(t, tt, "保存接入点")
	waitForAuthText(t, tt, "接入点已保存")
	cfg, err := store.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Profiles) != 1 || !cfg.Profiles[0].TCPCompat {
		t.Fatal("TCP compatibility was not persisted")
	}
	if err := svc.Connect("a", ""); err != nil {
		t.Fatal(err)
	}
	select {
	case enabled := <-seen:
		if !enabled {
			t.Fatal("connector did not receive TCP compatibility option")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("connector was not called")
	}
}
