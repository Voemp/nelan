package subscriptions

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	sub "nelan/internal/subscription"
	"nelan/internal/ui/kit"
)

// Leave room for the host's navigation and safe areas. Together with the
// fixture's padding this gives Page 276 × 396 DIPs on the smallest phone.
func phone(t *testing.T, width, height float32, base string, sources ...sub.Source) *fixture {
	t.Helper()
	f := mountAt(t, width, height, base, sources...)
	f.tt.SetInsets(28, 0, 52, 0)
	f.tt.Advance(250 * time.Millisecond)
	return f
}

func (f *fixture) touchTarget(label string) ui.Rect {
	f.t.Helper()
	for _, n := range f.tt.AccessAll() {
		if n.Name != label || n.Role == ui.RoleText {
			continue
		}
		r := n.Bounds
		if r.W < 1 || r.H < 1 || r.W+1 < n.UnclippedBounds.W || r.H+1 < n.UnclippedBounds.H {
			f.t.Fatalf("%q clipped: visible %+v, layout %+v", label, r, n.UnclippedBounds)
		}
		return r
	}
	f.t.Fatalf("missing touch target %q", label)
	return ui.Rect{}
}

func (f *fixture) tap(label string) {
	f.t.Helper()
	at := f.touchTarget(label).Center()
	f.tt.FingerDown(at)
	f.tt.FingerUp(at)
	f.tt.Advance(240 * time.Millisecond)
}

func (f *fixture) assertPrivate(fragments ...string) {
	f.t.Helper()
	fields := f.tt.Texts()
	for _, n := range f.tt.AccessAll() {
		fields = append(fields, n.Name, n.Value, n.Description, n.Placeholder)
	}
	for _, fragment := range fragments {
		for _, value := range fields {
			if strings.Contains(value, fragment) {
				f.t.Fatal("sensitive input exposed in the view or accessibility tree")
			}
		}
	}
}

func (f *fixture) swipeUp(label string) {
	f.t.Helper()
	f.pan(label, .6)
}

func (f *fixture) pan(label string, fraction float32) {
	f.t.Helper()
	r, ok := f.tt.Find(label)
	if !ok || r.H < 60 {
		f.t.Fatalf("missing or collapsed scroll region %q: %+v", label, r)
	}
	p := ui.Point{X: r.X + r.W/2, Y: r.Y + r.H*(.5+fraction/2)}
	f.tt.FingerDown(p)
	for range 6 {
		p.Y -= r.H * fraction / 6
		f.tt.FingerMove(p)
	}
	f.tt.Advance(180 * time.Millisecond)
	f.tt.FingerMove(p)
	f.tt.FingerUp(p)
	f.tt.Advance(400 * time.Millisecond)
}

func TestPhoneSourceActionsAndTouchScroll(t *testing.T) {
	var sources []sub.Source
	for i := range 32 {
		sources = append(sources, sub.Source{Name: fmt.Sprintf("线路 %02d", i), Text: pasted})
	}
	f := phone(t, 320, 520, "", sources...)
	f.wait("预览所选")
	f.screenshot("phone-sources")
	if r, ok := f.tt.Find("线路 01"); !ok || r.W < 120 {
		t.Fatalf("second source name lost its column: %+v", r)
	}
	for _, label := range []string{"添加订阅", "处理历史", "全选", "跨源去重", "预览所选", "下移", "编辑 线路 00", "预览更新"} {
		f.touchTarget(label)
	}
	f.tap("下移")
	f.waitFor("重新排序", func() bool {
		a, okA := f.tt.Find("线路 00")
		b, okB := f.tt.Find("线路 01")
		return okA && okB && b.Y < a.Y
	})
	f.tap("全选")
	f.tap("跨源去重")
	if !f.tt.HasText("已选 32 / 32") || !f.tt.Checked("跨源去重") {
		t.Fatal("could not select sources and enable deduplication")
	}
	if f.tt.HasExactText("线路 31") {
		t.Fatal("source list rendered all rows on the first frame")
	}
	for range 35 {
		if n, ok := f.tt.AccessNamed("编辑 线路 31"); ok && n.Bounds.H >= n.UnclippedBounds.H-1 && !n.Offscreen {
			break
		}
		f.swipeUp("订阅来源列表")
	}
	f.tap("编辑 线路 31")
	f.wait("编辑订阅")
	f.tap("返回")
	f.wait("已选 32 / 32")
	f.touchTarget("编辑 线路 31")
	f.tap("取消全选")
	f.wait("已选 0 / 32")
}

func TestPhoneLeaveWhileSavingStopsAutomaticPreview(t *testing.T) {
	f := phone(t, 320, 520, "")
	f.wait("保存并预览")
	f.tap("粘贴内容")
	f.tt.SetClipboard(pasted)
	f.tap("从剪贴板粘贴")
	started, release := f.lib.Secrets.(*credentials).holdNextWrite(t)
	f.tap("保存并预览")
	f.waitFor("写入来源", func() bool { return channelClosed(started) })
	f.c.Post(func() { f.visible.Set(false) })
	f.waitFor("离开订阅页", func() bool { return !f.tt.HasText("正在保存来源") })
	release()
	f.c.Post(func() { f.visible.Set(true) })
	f.wait("预览更新")
	c, err := f.lib.Load()
	if err != nil || len(c.Sources) != 1 || c.Pending != nil || len(c.History) != 0 || f.source != "" || f.tt.HasText("送至工作区审阅") {
		t.Fatal("a completed save triggered a preview after the page was closed")
	}
}

func TestPhoneEditorPasteAndSave(t *testing.T) {
	f := phone(t, 320, 520, "")
	f.wait("订阅链接")
	f.screenshot("phone-new")
	f.tap("粘贴内容")
	f.tt.SetClipboard(pasted)
	f.tap("从剪贴板粘贴")
	f.tap("来源名称")
	f.tt.Type("离线节点")
	f.screenshot("phone-pasted")
	f.assertPrivate("private", "test.invalid")
	if !f.tt.HasText("已输入") {
		t.Fatal("expected a byte count without revealing the pasted content")
	}
	f.tap("仅保存来源")
	f.wait("预览更新")
	c, err := f.lib.Load()
	if err != nil || len(c.Sources) != 1 || c.Sources[0].Text != pasted || c.Sources[0].Name != "离线节点" || f.source != "" {
		t.Fatal("save did not keep the pasted source separate from the live document")
	}
	f.tap("编辑 离线节点")
	f.wait("编辑订阅")
	f.swipeUp("订阅表单")
	f.tap("筛选、重命名与分组")
	for range 4 {
		f.swipeUp("订阅表单")
	}
	f.screenshot("phone-steps")
	f.tap("添加步骤")
	f.tap("仅保存来源")
	f.wait("预览更新")
	c, err = f.lib.Load()
	if err != nil || len(c.Sources) != 1 || c.Sources[0].Pipeline != "clean" || c.Sources[0].Text != pasted {
		t.Fatal("editing the source did not preserve its content and script")
	}
}

func TestPhoneLongLabelsAndDarkTheme(t *testing.T) {
	name := strings.Repeat("有较长名称的订阅", 5)
	node := strings.Repeat("Node-01", 12)
	src := sub.Source{Name: name, Text: "proxies: [{name: " + node + ", type: direct}]"}
	f := phone(t, 320, 520, "proxies: []\n", src)
	f.tt.SetDark(true)
	f.c.Post(func() { f.c.SetTheme(kit.DarkTheme()) })
	f.wait("预览更新")
	f.screenshot("phone-long-source")
	if r, ok := f.tt.Find(name); !ok || r.H < 36 {
		t.Fatal("long source name is not wrapping")
	}
	f.tap("预览更新")
	f.wait("送至工作区审阅")
	f.screenshot("phone-long-change")
	if r, ok := f.tt.Find(node); !ok || r.H < 36 {
		t.Fatal("long node name is not wrapping")
	}
}

func TestPhoneLinkAndAuthorizationArePrivate(t *testing.T) {
	const link = "https://source.invalid/path?key=demo-token"
	const auth = "Bearer simulated-auth"
	var requests atomic.Int32
	mockHTTP(t, func(r *http.Request) (*http.Response, error) {
		requests.Add(1)
		if r.URL.String() != link || r.Header.Get("Authorization") != auth {
			t.Error("mock received an incorrect source or authorization")
		}
		return nil, errors.New("mock transport failure " + link + " " + auth)
	})
	f := phone(t, 390, 700, "")
	f.wait("订阅链接")
	f.tt.SetClipboard("https://source.invalid/old")
	f.tap("粘贴链接")
	f.tap("显示订阅链接")
	f.tt.SetClipboard(link)
	f.tap("粘贴链接")
	f.tap("使用请求认证")
	f.tap("请求认证")
	f.tt.Type(auth)
	check := func() {
		t.Helper()
		for _, field := range []string{"订阅链接", "请求认证"} {
			n, ok := f.tt.AccessByRole(ui.RoleTextField, field)
			if !ok || !n.Password {
				t.Fatalf("%s was not masked", field)
			}
		}
		f.assertPrivate("source.invalid", "demo-token", "simulated-auth")
	}
	check()
	f.screenshot("phone-private")
	f.tap("仅保存来源")
	f.wait("预览更新")
	if requests.Load() != 0 {
		t.Fatal("saving a URL must not fetch it")
	}
	index, err := os.ReadFile(filepath.Join(f.lib.Dir, "subscriptions.json"))
	if err != nil || bytes.Contains(index, []byte("source.invalid")) || bytes.Contains(index, []byte("simulated-auth")) {
		t.Fatal("the public index must only contain a revision")
	}
	f.tap("编辑 订阅 1")
	f.wait("请求认证")
	check()
	f.tap("保存并预览")
	f.wait("无法获取订阅")
	if requests.Load() != 1 || f.source != "" {
		t.Fatal("fetch failure must not stage a proposal")
	}
	f.assertPrivate("source.invalid", "demo-token", "simulated-auth")
	f.screenshot("phone-error")
}

func TestPhoneApprovedOriginsHistoryAndRemoval(t *testing.T) {
	var text strings.Builder
	text.WriteString("proxies:\n")
	for i := range 100 {
		fmt.Fprintf(&text, "  - {name: 原线路%03d, type: direct}\n", i)
	}
	src := sub.Source{Name: "离线来源", Text: text.String(), Pipeline: "rename ^原线路 => 节点"}
	const base = "proxies: []\n"
	f := phone(t, 320, 520, base, src)
	f.wait("预览更新")
	c, err := f.lib.Load()
	if err != nil {
		t.Fatal(err)
	}
	batch, err := sub.Prepare(t.Context(), c.Sources, nil)
	if err != nil {
		t.Fatal(err)
	}
	proposal, err := batch.Plan([]byte(base), nil, sub.PlanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	staged, err := f.lib.Stage(c.Revision, batch, proposal)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.lib.Complete(staged.Pending.Source, proposal.Raw); err != nil {
		t.Fatal(err)
	}
	f.c.Post(func() { f.visible.Set(false) })
	f.tt.Advance(16 * time.Millisecond)
	f.c.Post(func() {
		f.current.Set(string(proposal.Raw))
		f.visible.Set(true)
	})
	f.wait("节点归属")
	f.tap("选择 离线来源")
	f.screenshot("phone-approved")
	f.tap("节点归属")
	f.wait("已批准的节点归属")
	f.screenshot("phone-origins")
	if f.tt.HasExactText("节点099") || !f.tt.HasExactText("原名 原线路000") {
		t.Fatal("node origins were not virtualized or lost their remote names")
	}
	f.swipeUp("已批准的节点归属")
	f.tap("查找节点归属")
	f.tt.Type("原线路099")
	f.wait("节点099")
	if f.tt.HasText("节点000") {
		t.Fatal("node origin filter was not applied")
	}
	f.tap("返回")
	f.wait("已选 1 / 1")
	f.tap("处理历史")
	f.wait("订阅处理历史")
	f.screenshot("phone-history")
	if !f.tt.HasExactText("已批准") || !f.tt.HasText("100 项变更") {
		t.Fatal("approval history is incomplete")
	}
	f.tap("返回")
	f.tt.Resize(900, 680)
	f.tt.Advance(240 * time.Millisecond)
	f.touchTarget("查找节点归属")
	f.tt.Resize(320, 520)
	f.tt.Advance(240 * time.Millisecond)
	f.tap("编辑 离线来源")
	f.tap("移除来源")
	f.tap("确认移除")
	f.wait("保存并预览")
	f.tap("处理历史")
	f.wait("已批准")
	if f.current.Peek() != string(proposal.Raw) {
		t.Fatal("removing a source altered active nodes")
	}
}
