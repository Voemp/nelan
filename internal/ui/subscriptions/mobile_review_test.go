package subscriptions

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	sub "nelan/internal/subscription"
)

func TestPhoneOfflineImportAndReview(t *testing.T) {
	for _, size := range [][2]float32{{320, 520}, {375, 667}, {430, 780}} {
		w, h := size[0], size[1]
		t.Run(fmt.Sprintf("%gx%g", w, h), func(t *testing.T) {
			f := phone(t, w, h, "")
			f.wait("保存并预览")
			f.tap("粘贴内容")
			f.tt.SetClipboard(pasted)
			f.tap("从剪贴板粘贴")
			f.tap("保存并预览")
			f.wait("送至工作区审阅")
			f.screenshot(fmt.Sprintf("phone-review-%g", w))
			for _, label := range []string{"返回", "重新计算", "新手模板与选路", "变更与影响", "处理步骤", "来源节点", "筛选预览", "送至工作区审阅"} {
				f.touchTarget(label)
			}
			if title, ok := f.tt.Find(sub.Template); !ok || title.W < 102 {
				t.Errorf("template title truncated: %+v", title)
			}
			if !f.tt.HasText("MATCH,代理") || f.source != "" || f.current.Peek() != "" {
				t.Fatal("template changes were not previewed before handoff")
			}
			f.assertPrivate("test.invalid", "private")
			f.tap("处理步骤")
			f.wait("节点列表")
			f.tap("来源节点")
			f.tap("筛选预览")
			f.tt.SetInsets(28, 0, 210, 0)
			f.tt.Type("^osa")
			f.wait("Osaka")
			f.screenshot(fmt.Sprintf("phone-keyboard-%g", w))
			f.touchTarget("筛选预览")
			f.touchTarget("送至工作区审阅")
			if r, ok := f.tt.Find("预览明细"); !ok || r.H < 44 {
				t.Errorf("keyboard collapsed the filtered results: %+v", r)
			}
			f.tt.SetInsets(28, 0, 52, 0)
			if f.tt.HasExactText("Tokyo") {
				t.Fatal("filtered view still contains Tokyo")
			}
			f.tap("送至工作区审阅")
			f.wait("预览更新")
			if f.source == "" || !bytes.Contains(f.raw, []byte("Tokyo")) || !bytes.Contains(f.raw, []byte("Osaka")) ||
				!bytes.Contains(f.raw, []byte("MATCH,代理")) || f.current.Peek() != "" {
				t.Fatal("filter changed the proposal or the active YAML")
			}
		})
	}
}

func TestPhoneFullImportAndManualEdit(t *testing.T) {
	const full = "# 保留文档\nmixed-port: 7990\ndns: {enable: true, nameserver: [system]}\ntun: {enable: true}\n" + pasted +
		"proxy-groups:\n  - {name: 备用, type: fallback, proxies: [Tokyo, Osaka]}\nrules: ['MATCH,备用']\n"
	f := phone(t, 320, 520, "", sub.Source{Name: "完整来源", Text: full})
	f.wait("预览更新")
	f.tap("预览更新")
	f.wait("送至工作区审阅")
	f.screenshot("phone-full")
	if !f.tt.HasText(sub.Initialize) || !f.tt.HasText("后续更新只处理节点") {
		t.Fatal("full configuration import was not distinguished from a node list")
	}
	f.tap("送至工作区审阅")
	f.wait("预览更新")
	if string(f.raw) != full || f.current.Peek() != "" {
		t.Fatal("full import must be delivered to the host unchanged")
	}
	if err := f.lib.Complete(f.source, f.raw); err != nil {
		t.Fatal(err)
	}
	original := f.source
	edited := strings.Replace(full, "test.invalid", "manual.invalid", 1) + "# 手写注释\n"
	f.c.Post(func() { f.current.Set(edited) })
	f.tt.Advance(16 * time.Millisecond)
	f.tap("编辑 完整来源")
	f.wait("从剪贴板粘贴")
	changed := strings.ReplaceAll(strings.Replace(full, "7990", "8899", 1), "test2.invalid", "changed.invalid")
	f.tt.SetClipboard(changed)
	f.tap("从剪贴板粘贴")
	f.tap("保存并预览")
	f.wait("本地节点有手工修改")
	f.screenshot("phone-manual")
	if f.tt.HasText("送至工作区审阅") || f.source != original || !f.tt.HasText("备用 · fallback 第 1 项") {
		t.Fatal("conflict bypassed manual review or lost the policy reference")
	}
	f.tap("处理方式")
	f.tap("保留本地")
	f.tap("确认此项")
	f.wait("无法确认节点身份")
	if !f.tt.HasText("Osaka") || f.tt.HasText("送至工作区审阅") {
		t.Fatal("the second source change did not get its own decision")
	}
	f.tap("处理方式")
	f.tap("采用订阅")
	f.tap("确认此项")
	f.wait("送至工作区审阅")
	f.tap("送至工作区审阅")
	f.wait("预览更新")
	if f.source == original || f.current.Peek() != edited {
		t.Fatal("missing candidate or active YAML was changed before approval")
	}
	// The existing subscription editor double-quotes a replaced string scalar.
	want := strings.Replace(edited, "test2.invalid", "\"changed.invalid\"", 1)
	if string(f.raw) != want {
		t.Fatal("keeping the local node did not preserve hand edits, comments or unrelated settings")
	}
}

func TestPhonePasteNodeLinksAndAggregate(t *testing.T) {
	const uri = "trojan://mock-value@offline.invalid:443#First"
	f := phone(t, 360, 640, "")
	f.wait("订阅链接")
	f.tap("粘贴内容")
	f.tt.SetClipboard(uri)
	f.tap("从剪贴板粘贴")
	f.tap("显示并编辑内容（可能包含认证信息）")
	f.wait("订阅内容")
	f.tap("订阅地址")
	f.tap("粘贴内容")
	f.assertPrivate("mock-value", "offline.invalid")
	f.tap("仅保存来源")
	f.wait("预览更新")
	f.tap("添加订阅")
	f.tap("粘贴内容")
	payload := base64.StdEncoding.EncodeToString([]byte(strings.Replace(uri, "First", "Second", 1)))
	f.tt.SetClipboard(payload)
	f.tap("从剪贴板粘贴")
	f.tap("仅保存来源")
	f.wait("订阅 2")
	f.tap("全选")
	f.tap("跨源去重")
	f.tap("预览所选")
	f.wait("送至工作区审阅")
	f.assertPrivate("mock-value", "offline.invalid", payload)
	f.tap("处理步骤")
	f.wait(sub.URIList)
	f.tap("变更与影响")
	f.tap("筛选预览")
	f.tt.Type("跨源去重")
	f.wait("Second")
	f.tap("送至工作区审阅")
	f.wait("预览所选")
	if bytes.Count(f.raw, []byte("mock-value")) != 1 || !bytes.Contains(f.raw, []byte("First")) || bytes.Contains(f.raw, []byte("Second")) {
		t.Fatal("offline import did not keep the first of two duplicate links")
	}
}

func TestPhonePolicyAndLongRouteList(t *testing.T) {
	var text strings.Builder
	text.WriteString("proxies:\n")
	for i := range 120 {
		fmt.Fprintf(&text, "  - {name: 节点%03d, type: ss, server: node%d.invalid, port: 443}\n", i, i)
	}
	text.WriteString("rules: ['MATCH,DIRECT']\n")
	f := phone(t, 320, 520, "", sub.Source{Name: "模板来源", Text: text.String()})
	f.wait("预览更新")
	f.tap("预览更新")
	f.wait("送至工作区审阅")
	f.tap("新手模板与选路")
	f.tap("只取节点，改用新手模板")
	f.tap("混合端口")
	f.tt.Type("13137")
	f.tap("选路条件")
	f.tap("固定地区")
	f.tap("条件值")
	f.tt.Type("JP")
	f.tap("生成候选")
	f.wait("没有符合全部条件")
	f.pan("可用线路", .42)
	f.screenshot("phone-policy")
	f.tap("已核实 节点000")
	f.tap("条件值")
	f.tt.Type("X")
	if f.tt.Checked("已核实 节点000") {
		t.Fatal("verification survived changing the criterion")
	}
	if f.tt.HasExactText("节点119") {
		t.Fatal("route list mounted offscreen rows")
	}
	f.tap("已核实 节点000")
	for range 6 {
		f.swipeUp("可用线路")
	}
	f.screenshot("phone-policy-scrolled")
	if n, ok := f.tt.AccessNamed("已核实 节点000"); ok && !n.Offscreen {
		t.Fatal("touch scrolling did not move past the verified row")
	}
	f.tap("生成候选")
	f.wait("送至工作区审阅")
	if !f.tt.HasText(sub.Template) || f.source != "" {
		t.Fatal("expected an explicit switch to a node-only template preview")
	}
	f.tap("来源节点")
	f.swipeUp("预览明细")
	f.tap("筛选预览")
	f.tt.Type("119$")
	f.wait("节点119")
	f.tap("送至工作区审阅")
	f.wait("预览更新")
	if !bytes.Contains(f.raw, []byte("mixed-port: 13137")) || !bytes.Contains(f.raw, []byte("MATCH,代理")) || bytes.Contains(f.raw, []byte("MATCH,DIRECT")) {
		t.Fatal("node-only choice was not honored")
	}
}

func TestPhoneLinkLikeNodeNamesStayHidden(t *testing.T) {
	const secretName = "https://node.invalid/path?sensitive-name"
	src := sub.Source{Name: "示例", Text: "proxies: [{name: '" + secretName + "', type: ss, server: test.invalid, port: 443}]"}
	f := phone(t, 320, 520, "", src)
	f.wait("预览更新")
	f.tap("预览更新")
	f.wait("送至工作区审阅")
	f.tap("来源节点")
	f.assertPrivate("sensitive-name")
	f.tap("新手模板与选路")
	f.tap("选路条件")
	f.tap("指定线路")
	f.tap("选用")
	f.assertPrivate("sensitive-name")
	f.tap("生成候选")
	f.wait("送至工作区审阅")
	f.c.Post(func() { f.current.Set("proxies: [{name: '" + secretName + "', type: direct}]\n") })
	f.wait("当前 YAML 已变化")
	f.tap("重新计算")
	f.wait("待处理 1 项")
	f.tap("处理方式")
	f.tap("另存为")
	f.assertPrivate("sensitive-name")
	f.tap("新节点名称")
	f.tt.Type("替代名称")
	f.tap("确认此项")
	f.wait("送至工作区审阅")
	f.assertPrivate("sensitive-name")
	f.tap("送至工作区审阅")
	f.wait("预览更新")
	if !bytes.Contains(f.raw, []byte(secretName)) || !bytes.Contains(f.raw, []byte("替代名称")) {
		t.Fatal("masking affected the candidate or the explicit rename")
	}
}

func TestPhonePreflightRejectsInvalidInput(t *testing.T) {
	f := phone(t, 320, 520, "", sub.Source{Name: "无效来源", Text: "proxies: [\nsecret: confidential"})
	f.wait("预览更新")
	f.tap("预览更新")
	f.wait("YAML 格式无效")
	f.assertPrivate("confidential")
	if f.tt.HasText("送至工作区审阅") || f.source != "" {
		t.Fatal("invalid input reached the host")
	}
	f.tap("编辑 无效来源")
	f.wait("从剪贴板粘贴")
	f.tt.SetClipboard(pasted)
	f.tap("从剪贴板粘贴")
	f.tap("保存并预览")
	f.wait("送至工作区审阅")
	f.c.Post(func() { f.current.Set("proxies: []\n# 新版本\n") })
	f.wait("当前 YAML 已变化")
	disabled, ok := f.tt.AccessByRole(ui.RoleButton, "送至工作区审阅")
	if !ok || !disabled.Disabled {
		t.Fatal("stale preview is still actionable")
	}
	f.tap("重新计算")
	f.wait(sub.Update)
	f.tap("送至工作区审阅")
	f.wait("预览更新")
	if !bytes.Contains(f.raw, []byte("# 新版本")) {
		t.Fatal("recalculation lost the host's latest version")
	}
}

func TestPhoneHostEditDuringStageRequiresRecalculation(t *testing.T) {
	f := phone(t, 320, 520, "", sub.Source{Name: "离线来源", Text: pasted})
	f.wait("预览更新")
	f.tap("预览更新")
	f.wait("送至工作区审阅")
	started, release := f.lib.Secrets.(*credentials).holdNextWrite(t)
	f.tap("送至工作区审阅")
	f.waitFor("登记候选", func() bool { return channelClosed(started) })
	const edited = "# 编辑期间的修改\nproxies: []\nrules: ['MATCH,DIRECT']\n"
	f.c.Post(func() { f.current.Set(edited) })
	f.wait("当前 YAML 已变化")
	release()
	f.wait("配置已变化，请重新计算候选")
	c, err := f.lib.Load()
	if err != nil || c.Pending != nil || len(c.History) != 1 || c.History[0].Status != sub.Rejected || f.source != "" {
		t.Fatal("stale candidate was delivered or left pending")
	}
	f.tap("重新计算")
	f.wait(sub.Update)
	f.tap("送至工作区审阅")
	f.wait("预览更新")
	if f.source == "" || !bytes.Contains(f.raw, []byte("# 编辑期间的修改")) || f.current.Peek() != edited {
		t.Fatal("updated proposal did not retain the latest base or was applied prematurely")
	}
	// Once Preview has accepted the handoff, closing this page must leave
	// the host able to complete the review, even after a remount.
	f.c.Post(func() { f.visible.Set(false) })
	f.tt.Advance(16 * time.Millisecond)
	if err := f.lib.Complete(f.source, f.raw); err != nil {
		t.Fatal(err)
	}
	c, err = f.lib.Load()
	if err != nil || c.Pending != nil || len(c.Links) != 2 || c.History[0].Status != sub.Confirmed {
		t.Fatal("closing the page after handoff withdrew a host-owned candidate")
	}
}
