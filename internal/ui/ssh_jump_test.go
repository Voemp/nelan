package workspace

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"nelan/internal/app"
	"nelan/internal/store"
)

func TestProfileSSHJumpSettingsSave(t *testing.T) {
	secrets := testSecrets{}
	svc, err := app.Open(filepath.Join(t.TempDir(), "config.json"), secrets, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	if err := svc.SaveProfile(store.Profile{ID: "p1", Name: "办公网", Gateway: "vpn.example.test"}); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(View(svc, "127.0.0.1:1080", NetworkOptions{}), 1080, 700)
	defer tt.Close()
	defer assertCleanUI(t, tt)

	clickAuthControl(t, tt, "编辑 办公网")
	clickAuthControl(t, tt, "SSH 跳板")
	if !tt.HasText("启用 SSH 跳板") {
		t.Fatalf("SSH jump section did not expand: %v", tt.Texts())
	}
	tt.Scroll(ui.Point{X: 540, Y: 420}, 0, 500)
	tt.Advance(100 * time.Millisecond)
	clickAuthControl(t, tt, "启用 SSH 跳板（SSH 主机需在当前接入点资源范围内）")
	clickAuthControl(t, tt, "SSH 主机")
	tt.Type("192.168.1.123")
	clickAuthControl(t, tt, "用户名")
	tt.Type("root")
	clickAuthControl(t, tt, "密码 / 私钥口令")
	tt.Type("jump-secret")
	clickAuthControl(t, tt, "允许的目标")
	tt.Type("192.168.1.123:6379, 192.168.1.0/24")
	clickAuthControl(t, tt, "保存接入点")
	waitForAuthText(t, tt, "接入点已保存")

	profile := svc.State().Profiles[0]
	if !profile.SSHJump.Enabled || profile.SSHJump.Host != "192.168.1.123" || profile.SSHJump.Port != 22 ||
		profile.SSHJump.Username != "root" || len(profile.SSHJump.Targets) != 2 {
		t.Fatalf("unexpected saved SSH jump: %+v", profile.SSHJump)
	}
	if string(secrets["p1.ssh"]) != "jump-secret" {
		t.Fatalf("SSH password was not saved to secret store: %q", secrets["p1.ssh"])
	}
	if tt.HasText("编辑接入点") {
		t.Fatal("profile editor should close after saving")
	}
}
