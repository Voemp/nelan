package workspace

import (
	"net/netip"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"nelan/internal/app"
	"nelan/internal/client"
	"nelan/internal/device"
	"nelan/internal/network/routing"
	"nelan/internal/profile"
	"nelan/internal/store"
	"nelan/internal/traffic"
	"nelan/internal/ui/connections"
	"nelan/internal/ui/editor"
	"nelan/internal/ui/kit"
	"nelan/internal/ui/proxies"
)

// Publish immutable snapshots without starting the desktop polling loop.
func mountSearch(t *testing.T, raw string) (*clientTester, *clientView) {
	t.Helper()
	doc := searchDocument(t, raw)
	var v *clientView
	w := &clientTester{t: t}
	w.Tester = ui.NewTester(func() {
		ui.Current().SetTheme(kit.LightTheme())
		ws := newTestWorkspace(app.State{})
		ws.ctx, ws.sidebarCollapsed = t.Context(), ui.NewSignal(true)
		v = &clientView{w: ws, c: ui.Current(), query: ui.NewSignal(""), search: ui.NewSignal(false),
			question: ui.NewSignal[*question](nil), chosen: ui.NewSignal(""), field: ui.NewSignal(0),
			doc: ui.NewSignal(doc), mesh: ui.NewSignalFunc(device.Snapshot{}, nil), deviceReveal: ui.NewSignal(""),
			state: ui.NewSignal(&client.State{Document: doc, Index: client.NewIndex(doc)})}
		v.list = connections.New(connections.Options{Records: v.records, Selected: v.chosen})
		v.editor = editor.New(editor.Options{Current: func() string { return string(v.raw()) }, Expand: v.expandEditor})
		v.proxies = proxies.New(proxies.Options{Document: v.doc.Get, Records: v.records,
			Locate: func(loc profile.Location) { v.locate(loc, true) }})
		v.shortcuts()
		ui.DynamicOn(ws.activePage.Get, func(page PageID) {
			switch page {
			case PageEditor:
				v.editor.Expanded()
			case PageConnections:
				v.list.Page()
			case PageProxies:
				v.proxies.Page()
			case PageApps:
				ws.renderAppsPage()
			}
		})
		v.dialogs()
		kit.MountToastViewport()
	}, 1100, 840)
	t.Cleanup(func() { assertCleanUI(t, w.Tester); w.Close() })
	return w, v
}

func searchDocument(t *testing.T, raw string) *profile.Document {
	t.Helper()
	d, err := profile.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func (w *clientTester) searchFor(text string) {
	w.t.Helper()
	w.Key(ui.Cmd, ui.KeyK)
	w.Advance(240 * time.Millisecond)
	w.Type(text)
	w.Advance(240 * time.Millisecond)
	if !w.Focused("全局搜索") || !w.HasText(text) {
		w.t.Fatalf("global query did not receive %q: %q", text, w.Texts())
	}
}

func TestOnlyLatestSwitchToastSurvivesUntilNavigation(t *testing.T) {
	w, v := mountSearch(t, uiSample)
	v.c.Post(func() {
		v.switchToast("success", "线路 A → B")
		kit.ToastWarning(v.c, "独立的系统警告")
	})
	w.Advance(300 * time.Millisecond)
	if !w.HasText("线路 A → B") {
		t.Fatal("missing feedback")
	}
	v.c.Post(func() { v.switchToast("info", "已撤销选择") })
	w.Advance(300 * time.Millisecond)
	if w.HasText("线路 A → B") || !w.HasText("已撤销选择") {
		t.Fatalf("outdated choice still visible: %q", w.Texts())
	}
	v.c.Post(func() { v.navigate(PageProxies) })
	w.Advance(300 * time.Millisecond)
	if w.HasText("已撤销选择") || !w.HasText("独立的系统警告") {
		t.Fatalf("navigation should retire only the change notice: %q", w.Texts())
	}
}

func TestGlobalSearchRefreshesIdenticalConnectionLabels(t *testing.T) {
	for _, action := range []string{"click", "enter"} {
		t.Run(action, func(t *testing.T) {
			w, v := mountSearch(t, uiSample)
			publish := func(ids ...string) {
				s := *v.state.Peek()
				s.Traffic.Records = nil
				for _, id := range ids {
					s.Traffic.Records = append(s.Traffic.Records, traffic.Record{
						ID: id, App: "Mail", Device: "本机", Host: "docs.test", Port: "443", State: traffic.Ended})
				}
				v.state.Set(&s)
				w.Advance(48 * time.Millisecond)
			}
			publish("old", "older")
			w.searchFor("docs.test")
			publish("new", "old")
			if action == "click" {
				w.press("Mail  ·  docs.test:443")
			} else {
				w.Key(0, ui.KeyEnter)
				w.Advance(240 * time.Millisecond)
			}
			if v.search.Peek() || v.w.activePage.Peek() != PageConnections || v.chosen.Peek() != "new" {
				t.Fatalf("selected %q, want current first record", v.chosen.Peek())
			}
			w.searchFor("docs.test")
			publish()
			w.Key(0, ui.KeyEnter)
			w.Advance(240 * time.Millisecond)
			if !w.HasText("没有匹配项") || !v.search.Peek() {
				t.Fatal("opened an expired record")
			}
		})
	}
}

func TestGlobalSearchUsesCurrentRepeatedRuleLocation(t *testing.T) {
	const raw = "rules:\n  - DOMAIN,docs.test,DIRECT\n  - DOMAIN,docs.test,DIRECT\n"
	w, v := mountSearch(t, "# before\n"+raw)
	w.searchFor("docs.test")
	d := searchDocument(t, "# after\n"+raw)
	v.doc.Set(d)
	v.state.Set(&client.State{Document: d, Index: client.NewIndex(d)})
	w.Advance(48 * time.Millisecond)
	w.press("规则 · 第 4 行")
	if line, _ := v.editor.Position(); line != 4 || v.question.Peek() != nil || v.editor.Text() != string(d.Raw) {
		t.Fatalf("selected line %d, expected the second occurrence in the current revision: %q", line, w.Texts())
	}
}

func TestGlobalSearchRevealsRuleAfterHiddenEditorUpdate(t *testing.T) {
	w, v := mountSearch(t, "rules: []\n")
	d := searchDocument(t, uiSample)
	v.doc.Set(d)
	v.state.Set(&client.State{Document: d, Index: client.NewIndex(d)})
	w.searchFor("example.org")
	w.Key(0, ui.KeyEnter)
	w.Advance(240 * time.Millisecond)
	if line, _ := v.editor.Position(); line != d.Rules[0].Line || v.editor.Text() != uiSample {
		t.Fatalf("hidden editor selected line %d, want %d in current text", line, d.Rules[0].Line)
	}
}

func TestGlobalSearchLocatesKnownSettingsWithoutValues(t *testing.T) {
	w, v := mountSearch(t, "mixed-port: 7890\ntun:\n  enable: false\nsecret: sample-private-value\n")
	w.searchFor("TUN.ENABLE")
	if !w.has("配置 · 第 3 行") || w.HasText("sample-private-value") {
		t.Fatalf("missing setting reference or exposed a value: %q", w.Texts())
	}
	w.Key(0, ui.KeyEnter)
	w.Advance(240 * time.Millisecond)
	if line, _ := v.editor.Position(); line != 3 {
		t.Fatalf("did not locate the nested setting, caret at %d", line)
	}
	w.searchFor("mixed-port")
	if !w.has("配置 · 第 1 行") || w.HasText("7890") {
		t.Fatalf("unexpected setting search content: %q", w.Texts())
	}
	w.press("配置 · 第 1 行")
	if line, _ := v.editor.Position(); line != 1 {
		t.Fatalf("did not locate the top-level setting, caret at %d", line)
	}
	w.searchFor("secret")
	if !w.has("没有匹配项") {
		t.Fatal("sensitive setting was indexed")
	}
}

func TestGlobalSearchRevealsCurrentProxyWithoutSwitching(t *testing.T) {
	w, v := mountSearch(t, "proxies: [{name: Office, type: direct}]\nproxy-groups: [{name: Dev, type: select, proxies: [Office, DIRECT]}]\n")
	w.searchFor("Office")
	w.Key(0, ui.KeyEnter)
	w.Advance(240 * time.Millisecond)
	if v.w.activePage.Peek() != PageProxies || !w.has("成员定义") || !w.HasText("Dev  /  Office") {
		t.Fatalf("proxy result did not open its details: %q", w.Texts())
	}
	w.searchFor("Dev")
	w.press("策略组")
	if !w.has("查看Dev策略") || !w.has("关闭代理详情") || w.HasText("Dev  /  Office") || v.field.Peek() != 0 {
		t.Fatalf("group result did not open its details: %q", w.Texts())
	}
}

func TestGlobalSearchDistinguishesPeersAndRejectsExpiredID(t *testing.T) {
	w, v := mountSearch(t, uiSample)
	a := device.Peer{Node: device.Node{ID: "first", Name: "Laptop", IP: netip.MustParseAddr("127.0.0.2")}}
	b := device.Peer{Node: device.Node{ID: "second", Name: a.Name, IP: netip.MustParseAddr("127.0.0.3")}}
	v.mesh.Set(device.Snapshot{Peers: []device.Peer{a, b}})
	w.searchFor("Laptop")
	if !w.has("设备 · 127.0.0.2") || !w.has("设备 · 127.0.0.3") {
		t.Fatalf("identical device names have no distinguishing address: %q", w.Texts())
	}
	expired := ui.Untrack(v.results)[0]
	v.mesh.Set(device.Snapshot{Peers: []device.Peer{b}})
	w.Advance(48 * time.Millisecond)
	expired.run()
	if v.w.activePage.Peek() != PageHome {
		t.Fatal("expired peer opened another device")
	}
	w.Key(ui.Cmd, ui.KeyA)
	w.Type("127.0.0.3")
	w.Advance(48 * time.Millisecond)
	w.Key(0, ui.KeyEnter)
	w.Advance(240 * time.Millisecond)
	if v.w.activePage.Peek() != PageDevices || v.search.Peek() || v.deviceReveal.Peek() != b.ID {
		t.Fatal("address search did not open the current device result")
	}
}

func TestDeviceResultRevealsExactPeerAcrossPageMounts(t *testing.T) {
	st := terminalPeers(device.Independent)
	st.Peers = append(st.Peers, device.Peer{Node: device.Node{ID: "different", Name: st.Peers[0].Name, Online: true, IP: netip.MustParseAddr("127.0.0.4")}})
	w, _ := mountDeviceClient(t, new(workspaceProxy), st)
	for _, addr := range []string{"127.0.0.4", "127.0.0.1", "127.0.0.4"} {
		w.searchFor(addr)
		w.Key(0, ui.KeyEnter)
		w.await("按地址定位同名设备", func() bool { return w.has("复制组网地址 " + addr) })
	}
}

func TestClientFindShortcutTracksMountedSearch(t *testing.T) {
	w, v := mountSearch(t, uiSample)
	v.w.state.Set(app.State{Profiles: []app.ProfileState{{
		Profile:   store.Profile{ID: "access"},
		Resources: []routing.Resource{{AppID: "mail", AppName: "Mail", Domain: "mail.test"}},
	}}})
	v.w.appsTabID.Set("access")
	for _, tc := range []struct {
		page  PageID
		field string
	}{
		{PageProxies, "搜索代理"},
		{PageConnections, "搜索连接"},
		{PageEditor, "查找文本"},
		{PageApps, "搜索应用"},
		{PageConnections, "搜索连接"},
	} {
		v.navigate(tc.page)
		w.Advance(240 * time.Millisecond)
		w.Key(ui.Cmd, ui.KeyF)
		w.Advance(64 * time.Millisecond)
		if !w.Focused(tc.field) || v.search.Peek() {
			t.Fatalf("%s did not focus %q: %q", tc.page, tc.field, w.Texts())
		}
	}
	v.navigate(PageApps)
	v.w.state.Set(app.State{})
	w.Advance(240 * time.Millisecond)
	w.Key(ui.Cmd, ui.KeyF)
	w.Advance(240 * time.Millisecond)
	if !w.Focused("全局搜索") {
		t.Fatalf("missing local search swallowed find: %q", w.Texts())
	}
}

func TestClientFindShortcutInSidebarAndAccessPages(t *testing.T) {
	w := mountClient(t, 1360, 860)
	w.importFile()
	if err := w.Focus("最终配置 YAML，可直接编辑"); err != nil {
		t.Fatal(err)
	}
	w.Key(ui.Cmd, ui.KeyF)
	w.Advance(240 * time.Millisecond)
	if !w.Focused("查找文本") || !w.has("返回工作区") {
		t.Fatalf("sidebar editor did not expand for find: %q", w.Texts())
	}
	w.Key(0, ui.KeyEscape)
	w.Advance(240 * time.Millisecond)
	w.searchFor("安全接入")
	w.Key(0, ui.KeyEnter)
	w.Advance(240 * time.Millisecond)
	w.press("启用安全接入")
	w.press("启用")
	w.await("本地接入页", func() bool { return w.has("覆写") })
	for _, tc := range []struct{ page, field string }{{"覆写", "路由测试目标"}, {"日志", "筛选日志"}} {
		w.press(tc.page)
		w.Key(ui.Cmd, ui.KeyF)
		w.Advance(64 * time.Millisecond)
		if !w.Focused(tc.field) {
			t.Fatalf("%s did not focus %q: %q", tc.page, tc.field, w.Texts())
		}
	}
}
