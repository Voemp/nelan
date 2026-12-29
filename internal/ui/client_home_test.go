package workspace

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"nelan/internal/device"
)

func mountMeshHome(t *testing.T, initial device.Snapshot) (*clientTester, *workspaceMesh) {
	t.Helper()
	w, mesh := mountDeviceClient(t, new(workspaceProxy), initial)
	path := filepath.Join(t.TempDir(), "local.yaml")
	if err := os.WriteFile(path, []byte(uiSample), 0600); err != nil {
		t.Fatal(err)
	}
	w.PickYAML = func(context.Context) (string, error) { return path, nil }
	w.importFile()
	return w, mesh
}

func waitForHomeMesh(w *clientTester, on bool) {
	w.t.Helper()
	w.await("首页组网开关", func() bool {
		control, ok := w.AccessByRole(ui.RoleSwitch, "Tailscale")
		return ok && !control.Disabled && control.Checked == on
	})
}

func TestClientMeshFirstUseAndPendingLoginNeedSetup(t *testing.T) {
	w, mesh := mountMeshHome(t, device.Snapshot{})
	w.press("Tailscale")
	if !w.has("开启 Tailscale 组网") || mesh.toggles.Load() != 0 {
		t.Fatal("first click started an unconfigured node", w.Texts())
	}
	w.press("开启 Tailscale 组网")
	w.await("等待组网", func() bool { return w.has("正在连接组网") })
	mesh.publish(device.Snapshot{Enabled: true, LoginRequired: true})
	w.await("等待登录", func() bool { return w.has("打开登录页") })
	w.press("Tailscale 组网")
	w.await("关闭未登录的节点", func() bool { return w.has("开启 Tailscale 组网") })
	w.press("首页")
	waitForHomeMesh(w, false)
	w.press("Tailscale")
	if !w.has("开启 Tailscale 组网") || mesh.toggles.Load() != 2 || mesh.Snapshot().Enabled {
		t.Fatal("abandoned login counted as a configured node")
	}
}

func TestClientMeshCanReconnectAndHandlesDelayedApproval(t *testing.T) {
	for _, prompt := range []struct {
		status device.Snapshot
		label  string
	}{
		{device.Snapshot{Enabled: true, LoginRequired: true}, "打开登录页"},
		{device.Snapshot{Enabled: true, ApprovalRequired: true}, "等待设备批准"},
	} {
		t.Run(prompt.label, func(t *testing.T) {
			w, mesh := mountMeshHome(t, terminalPeers(device.Independent))
			waitForHomeMesh(w, true)
			w.press("Tailscale")
			waitForHomeMesh(w, false)
			if st := mesh.Snapshot(); !st.CanReconnect || st.Self.ID != "" {
				t.Fatal("invalid stopped identity", st)
			}
			w.press("设备")
			w.press("首页")
			w.press("Tailscale")
			waitForHomeMesh(w, true)
			if mesh.toggles.Load() != 2 || w.has("Tailscale 组网") {
				t.Fatal("configured node required setup again")
			}
			mesh.publish(prompt.status)
			w.await("异步登录或批准要求", func() bool { return w.has(prompt.label) })
			w.press("首页")
			waitForHomeMesh(w, true)
			w.press("Tailscale")
			waitForHomeMesh(w, false)
			w.press("Tailscale")
			if mesh.toggles.Load() != 3 || !w.has("开启 Tailscale 组网") {
				t.Fatal("invalid identity retained the shortcut", w.Texts())
			}
		})
	}
}

func TestClientMeshSharingStillConfirmsShutdown(t *testing.T) {
	initial := terminalPeers(device.Independent)
	initial.Sharing = true
	w, mesh := mountMeshHome(t, initial)
	w.press("Tailscale")
	w.press("取消")
	if mesh.toggles.Load() != 0 || !mesh.Snapshot().Sharing {
		t.Fatal("cancel stopped sharing")
	}
	w.press("Tailscale")
	w.press("关闭组网")
	waitForHomeMesh(w, false)
	if mesh.toggles.Load() != 1 || mesh.Snapshot().Sharing {
		t.Fatal("confirmed network shutdown did not stop sharing")
	}
}
