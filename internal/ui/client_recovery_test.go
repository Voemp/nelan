package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"nelan/internal/app"
	"nelan/internal/client"
	"nelan/internal/device"
	"nelan/tests/testutil"
)

func TestClientLocalNetworkRetryKeepsWorkingCore(t *testing.T) {
	proxy := &workspaceProxy{failEnable: true}
	proxy.hold.Store(true)
	w, _ := mountDeviceClient(t, proxy, terminalPeers(device.Direct))
	file := filepath.Join(t.TempDir(), "local.yaml")
	raw := []byte(fmt.Sprintf("mixed-port: %d\n%s", testutil.MixedLoopback(t).Port, uiSample))
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	w.PickYAML = func(context.Context) (string, error) { return file, nil }
	w.press("导入已有 YAML")
	w.await("预览", func() bool { return w.has("确认应用全部") })
	w.press("确认应用全部")
	w.await("应用", func() bool { return w.has("停止内核") })
	w.press("系统代理")
	w.await("本机代理恢复提示", func() bool { return w.has("重试恢复") })
	r := w.Manager.State().NetworkRecovery
	if r == 0 || proxy.releases.Load() != 1 || w.has("重试解除接管") || w.has("检查磁盘版本") || w.has("停止内核") || w.HasText("已校验并启用") {
		t.Fatal("inconsistent local recovery controls", w.Texts())
	}
	w.Resize(840, 560)
	w.Advance(200 * time.Millisecond)
	captureTerminal(t, w, "local-retry")
	w.press("重试恢复")
	if !w.HasText("本机直连") || !w.HasText("不会启动内核") {
		t.Fatal("missing recovery scope", w.Texts())
	}
	w.press("取消")
	if w.Manager.State().NetworkRecovery != r || proxy.releases.Load() != 1 {
		t.Fatal("cancel changed the system proxy")
	}
	w.press("重试恢复")
	w.press("确认恢复")
	w.await("重试失败后仍可操作", func() bool { return proxy.releases.Load() == 2 && !w.has("正在恢复网络设置") })
	if !w.has("重试恢复") || !w.Manager.State().Running {
		t.Fatal("lost retry after failed confirmation", w.Texts())
	}
	w.Resize(1360, 860)
	w.press("设备")
	if button, ok := w.AccessNamed("使用此出口"); !ok || !button.Disabled || !w.HasText("接管状态未确认") || w.has("入口阻断中") {
		t.Fatal("remote exit not gated during local recovery", w.Texts())
	}
	if !w.ctrl.ToggleProxy() {
		t.Fatal("tray handler not mounted")
	}
	w.await("从托盘回到恢复入口", func() bool { return w.has("系统代理与 TUN 暂不可切换") })
	if proxy.releases.Load() != 2 {
		t.Fatal("tray attempted a restore without confirmation")
	}
	proxy.hold.Store(false)
	w.press("重试恢复")
	w.press("确认恢复")
	w.await("网络已恢复", func() bool { return !w.has("重试恢复") && w.has("停止内核") })
	s := w.Manager.State()
	if s.Proxy || !s.Running || s.Problem != "" || !bytes.Equal(client.Raw(s.Document), raw) || proxy.releases.Load() != 3 {
		t.Fatal("unexpected state after local proxy recovery", w.Texts())
	}
}

type startupJournal struct {
	client.Guard
	retries atomic.Int32
}

func (g *startupJournal) Recover(context.Context) error {
	if g.retries.Add(1) == 1 {
		return errors.New("模拟路由恢复失败")
	}
	return nil
}

func TestClientLocalNetworkRetryWithoutYAML(t *testing.T) {
	dir := t.TempDir()
	svc, err := app.Open(filepath.Join(dir, "config.json"), testSecrets{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	guard := new(startupJournal)
	m, err := client.Open(client.Options{Dir: filepath.Join(dir, "mihomo"), Core: &viewEngine{}, Guard: guard, Service: svc})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close(t.Context())
	opts := &ClientOptions{Manager: m, Dir: dir, Secrets: testSecrets{}}
	w := &clientTester{ClientOptions: opts, t: t, service: svc}
	w.Tester = ui.NewTester(View(svc, "", NetworkOptions{Client: opts}), 840, 560)
	defer w.Close()
	w.await("首次启动恢复入口", func() bool { return w.has("重试恢复") })
	if !w.has("粘贴机场订阅") || !w.has("导入已有 YAML") || !w.has("使用另一台设备") || w.has("检查磁盘版本") {
		t.Fatal("wrong startup actions", w.Texts())
	}
	captureTerminal(t, w, "local-retry-welcome")
	w.press("重试恢复")
	w.press("确认恢复")
	w.await("首次启动恢复完成", func() bool { return !w.has("重试恢复") })
	if guard.retries.Load() != 2 || m.State().Running || m.State().Problem != "" || m.State().Document != nil {
		t.Fatal("unexpected effect of startup recovery", w.Texts())
	}
	assertCleanUI(t, w.Tester)
}
