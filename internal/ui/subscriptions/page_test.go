package subscriptions

import (
	"bytes"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	sub "nelan/internal/subscription"
	"nelan/internal/ui/kit"
)

type credentials struct {
	mu        sync.Mutex
	values    map[string][]byte
	beforeSet func()
}

func (c *credentials) Get(key string) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return bytes.Clone(c.values[key]), nil
}
func (c *credentials) Set(key string, value []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.beforeSet != nil {
		c.beforeSet()
		c.beforeSet = nil
	}
	if c.values == nil {
		c.values = map[string][]byte{}
	}
	c.values[key] = bytes.Clone(value)
	return nil
}
func (c *credentials) Delete(key string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.values, key)
	return nil
}

func (c *credentials) holdNextWrite(t *testing.T) (<-chan struct{}, func()) {
	t.Helper()
	started, proceed := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(proceed) })
	t.Cleanup(release)
	c.mu.Lock()
	c.beforeSet = func() {
		close(started)
		<-proceed
	}
	c.mu.Unlock()
	return started, release
}

type transport func(*http.Request) (*http.Response, error)

func (rt transport) RoundTrip(r *http.Request) (*http.Response, error) { return rt(r) }

// The subscription reader copies http.DefaultClient. Tests in this package
// run serially, and restore the default after closing the fixture.
func mockHTTP(t *testing.T, rt transport) {
	t.Helper()
	original := http.DefaultClient
	http.DefaultClient = &http.Client{Transport: rt}
	t.Cleanup(func() { http.DefaultClient = original })
}

func assertCleanUI(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if got := tt.Untracked(); len(got) > 0 {
		t.Errorf("untracked reads %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Errorf("static effects %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Errorf("owned writes %v", got)
	}
}

type fixture struct {
	t       *testing.T
	tt      *ui.Tester
	c       *ui.Context
	current *ui.Signal[string]
	visible *ui.Signal[bool]
	lib     sub.Library
	source  string
	raw     []byte
}

func mount(t *testing.T, base string, sources ...sub.Source) *fixture {
	t.Helper()
	return mountAt(t, 820, 620, base, sources...)
}

func mountAt(t *testing.T, width, height float32, base string, sources ...sub.Source) *fixture {
	t.Helper()
	f := &fixture{t: t, lib: sub.Library{Dir: t.TempDir(), Secrets: &credentials{}}}
	var rev string
	for _, source := range sources {
		c, err := f.lib.SaveSource(rev, source)
		if err != nil {
			t.Fatal(err)
		}
		rev = c.Revision
	}
	f.tt = ui.NewTester(func() {
		f.c = ui.Current()
		f.c.SetTheme(kit.LightTheme())
		f.current = ui.NewSignal(base)
		f.visible = ui.NewSignal(true)
		opts := Options{
			Dir: f.lib.Dir, Secrets: f.lib.Secrets,
			Current: func() []byte {
				if ui.Current() != f.c {
					t.Error("Current called outside UI context")
				}
				return []byte(f.current.Get())
			},
			Preview: func(source string, raw []byte) {
				if ui.Current() != f.c {
					t.Error("Preview called outside UI context")
				}
				f.source, f.raw = source, raw
			},
		}
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(22), s.Background(kit.Tokens.CardBg)).Children(func() {
			ui.Show(f.visible, func() { Page(opts) })
		})
	}, width, height)
	t.Cleanup(func() { assertCleanUI(t, f.tt); f.tt.Close() })
	return f
}

func (f *fixture) wait(label string) {
	f.t.Helper()
	f.waitFor(label, func() bool { return f.tt.HasText(label) })
}
func (f *fixture) waitFor(label string, ready func() bool) {
	f.t.Helper()
	end := time.Now().Add(5 * time.Second)
	for time.Now().Before(end) {
		f.tt.Advance(16 * time.Millisecond)
		if ready() {
			f.tt.Advance(240 * time.Millisecond)
			return
		}
		runtime.Gosched()
	}
	f.t.Fatalf("did not see %q among %q", label, f.tt.Texts())
}
func (f *fixture) click(label string) {
	f.t.Helper()
	if err := f.tt.Click(label); err != nil {
		f.t.Fatalf("%v among %q", err, f.tt.Texts())
	}
	f.tt.Advance(220 * time.Millisecond)
}
func (f *fixture) typeText(label, text string) {
	f.t.Helper()
	f.click(label)
	f.tt.Type(text)
	f.tt.Advance(16 * time.Millisecond)
}
func (f *fixture) screenshot(name string) {
	f.t.Helper()
	for _, n := range f.tt.AccessAll() {
		if n.Offscreen || (!n.Focusable && n.Role != ui.RoleText) {
			continue
		}
		if n.Bounds.W+1 < n.UnclippedBounds.W {
			f.t.Errorf("%s: horizontal clipping at %+v, only %+v visible", name, n.UnclippedBounds, n.Bounds)
		}
	}
	img := f.tt.Image()
	if img.Bounds().Dx() == 0 {
		f.t.Fatal("no rendered pixels")
	}
	if dir := os.Getenv("NELAN_SCREENSHOT_DIR"); dir != "" {
		file, err := os.Create(filepath.Join(dir, "subscriptions-"+name+".png"))
		if err != nil {
			f.t.Fatal(err)
		}
		defer file.Close()
		if err := png.Encode(file, img); err != nil {
			f.t.Fatal(err)
		}
	}
}

const pasted = "proxies:\n  - {name: Tokyo, type: ss, server: test.invalid, port: 443, password: private}\n  - {name: Osaka, type: ss, server: test2.invalid, port: 443, password: private}\n"

func TestOnboardingAndApproval(t *testing.T) {
	f := mount(t, "")
	f.wait("保存并预览")
	f.screenshot("onboarding")
	f.click("粘贴内容")
	f.tt.SetClipboard(pasted)
	f.click("从剪贴板粘贴")
	if f.tt.HasText("private") {
		t.Fatal("revealed pasted secret")
	}
	f.typeText("来源名称", "常用线路")
	f.click("保存并预览")
	f.wait("送至工作区审阅")
	if len(f.raw) > 0 {
		t.Fatal("preview sent without review")
	}
	f.screenshot("review")
	f.click("新手模板与选路")
	f.click("选路条件")
	f.click("固定地区")
	f.typeText("条件值", "JP")
	f.click("生成候选")
	f.wait("没有符合全部条件")
	f.click("已核实 Osaka")
	f.typeText("条件值", "X")
	if f.tt.Checked("已核实 Osaka") {
		t.Fatal("verification survived a changed criterion")
	}
	f.click("已核实 Osaka")
	f.click("生成候选")
	f.wait("送至工作区审阅")
	f.click("来源节点")
	f.typeText("筛选预览", "^tok")
	if f.tt.HasExactText("Osaka") || !f.tt.HasExactText("Tokyo") {
		t.Fatalf("filter not applied %q", f.tt.Texts())
	}
	f.click("送至工作区审阅")
	f.wait("预览更新")
	if f.source == "" || !bytes.Contains(f.raw, []byte("Osaka")) || !bytes.Contains(f.raw, []byte("Tokyo")) || !bytes.Contains(f.raw, []byte("MATCH,代理")) {
		t.Fatalf("candidate %q", f.raw)
	}
	c, err := f.lib.Load()
	if err != nil || len(c.Links) != 0 || c.Pending == nil {
		t.Fatal("premature commit")
	}
	if err = f.lib.Complete(f.source, f.raw); err != nil {
		t.Fatal(err)
	}
	f.c.Post(func() { f.current.Set(string(f.raw)) })
	f.tt.Advance(16 * time.Millisecond)
	f.click("预览更新")
	f.wait("没有节点变更")
	f.click("返回")
	f.click("处理历史")
	f.wait("订阅处理历史")
	if !f.tt.HasExactText("已批准") {
		t.Fatal("history does not show the approved record")
	}
	f.click("返回")
	f.wait("已跟踪 2 个节点")
	f.screenshot("sources")
	f.typeText("查找节点归属", "osa")
	if !f.tt.HasExactText("Osaka") || f.tt.HasExactText("Tokyo") {
		t.Fatal("offline provenance search mismatch")
	}
	f.click("编辑 常用线路")
	f.click("移除来源")
	f.click("取消")
	f.click("移除来源")
	f.click("确认移除")
	f.wait("保存并预览")
}

func TestRemoteAndStaleReview(t *testing.T) {
	mockHTTP(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Query().Get("key") != "private" {
			t.Error("missing request parameter")
		}
		header := http.Header{}
		header.Set("Subscription-Userinfo", "upload=1; download=50; total=100")
		return &http.Response{StatusCode: http.StatusOK, Header: header, Body: io.NopCloser(strings.NewReader(pasted))}, nil
	})
	f := mount(t, "proxies: []\nrules: [\"MATCH,DIRECT\"]\n")
	f.wait("订阅链接")
	f.typeText("订阅链接", "https://source.invalid/?key=private")
	f.click("保存并预览")
	f.wait("送至工作区审阅")
	f.c.Post(func() { f.current.Set("proxies: []\n# external change\n") })
	f.wait("当前 YAML 已变化")
	f.click("重新计算")
	f.wait("送至工作区审阅")
	if f.tt.HasText("当前 YAML 已变化") {
		t.Fatal("stale banner retained")
	}
	f.click("送至工作区审阅")
	f.wait("预览更新")
	if !bytes.Contains(f.raw, []byte("# external change")) || strings.Contains(strings.Join(f.tt.Texts(), ""), "private") {
		t.Fatal("stale candidate or private address exposed")
	}
}

func TestMultiSourceAndConflictFlow(t *testing.T) {
	f := mount(t, "proxies: [{name: Tokyo, type: direct}]\n", sub.Source{Name: "常用线路", Text: pasted}, sub.Source{Name: "工作线路", Text: "proxies: [{name: Other, type: direct}]"})
	f.wait("预览所选")
	f.tt.Resize(650, 520)
	f.tt.SetDark(true)
	f.c.Post(func() { f.c.SetTheme(kit.DarkTheme()) })
	f.tt.Advance(250 * time.Millisecond)
	f.screenshot("sources-dark")
	f.click("下移")
	f.waitFor("工作线路排在首位", func() bool {
		a, okA := f.tt.Find("常用线路")
		b, okB := f.tt.Find("工作线路")
		return okA && okB && b.Y < a.Y
	})
	f.click("全选")
	f.click("预览所选")
	f.wait("待处理 1 项")
	f.screenshot("conflict")
	f.click("处理方式")
	f.click("另存为")
	f.click("确认此项")
	f.wait("送至工作区审阅")
	f.click("处理步骤")
	f.click("变更与影响")
	f.click("送至工作区审阅")
	f.wait("预览所选")
	if !bytes.Contains(f.raw, []byte("Tokyo (2)")) || !bytes.Contains(f.raw, []byte("Other")) || !bytes.Contains(f.raw, []byte("{name: Tokyo, type: direct}")) {
		t.Fatalf("lost nodes: %q", f.raw)
	}
}

func TestUnmountCancelsFetchAndDiscardsLateResult(t *testing.T) {
	started, cancelled := make(chan struct{}), make(chan struct{})
	mockHTTP(t, func(r *http.Request) (*http.Response, error) {
		close(started)
		<-r.Context().Done()
		close(cancelled)
		return nil, r.Context().Err()
	})
	f := mount(t, "", sub.Source{Name: "待取消", URL: "https://source.invalid/"})
	f.wait("预览更新")
	f.click("预览更新")
	f.waitFor("请求已启动", func() bool { return channelClosed(started) })
	f.c.Post(func() { f.visible.Set(false) })
	f.waitFor("取消请求", func() bool { return channelClosed(cancelled) })
	f.c.Post(func() { f.visible.Set(true) })
	f.wait("预览更新")
	if f.source != "" || f.tt.HasText("送至工作区审阅") {
		t.Error("stale fetch escaped page lifetime")
	}
}

func TestUnmountDuringStageWithdrawsUndeliveredCandidate(t *testing.T) {
	f := mount(t, "", sub.Source{Name: "离线来源", Text: pasted})
	f.wait("预览更新")
	f.click("预览更新")
	f.wait("送至工作区审阅")
	started, release := f.lib.Secrets.(*credentials).holdNextWrite(t)
	f.click("送至工作区审阅")
	f.waitFor("登记候选", func() bool { return channelClosed(started) })
	f.c.Post(func() { f.visible.Set(false) })
	f.waitFor("离开订阅页", func() bool { return !f.tt.HasText("送至工作区审阅") })
	release()
	f.waitFor("撤回未交付的候选", func() bool {
		c, err := f.lib.Load()
		return err == nil && c.Pending == nil && len(c.History) == 1 && c.History[0].Status == sub.Rejected
	})
	f.c.Post(func() { f.visible.Set(true) })
	f.wait("预览更新")
	if f.source != "" || f.tt.HasText("刷新批准记录") || f.current.Peek() != "" {
		t.Fatal("abandoned proposal leaked into a new page")
	}
}

func channelClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func TestAdvancedPipelineAndManualConflict(t *testing.T) {
	f := mount(t, "", sub.Source{Name: "示例", Text: pasted})
	f.tt.Resize(980, 850)
	f.wait("预览更新")
	f.click("编辑 示例")
	f.click("筛选、重命名与分组")
	f.click("添加步骤")
	f.click("保存并预览")
	f.wait("送至工作区审阅")
	f.click("处理步骤")
	if !f.tt.HasText("clean") {
		t.Fatalf("step not applied: %q", f.tt.Texts())
	}
	f.click("送至工作区审阅")
	f.wait("预览更新")
	if err := f.lib.Complete(f.source, f.raw); err != nil {
		t.Fatal(err)
	}
	local := strings.Replace(string(f.raw), "test.invalid", "hand.invalid", 1)
	f.c.Post(func() { f.current.Set(local) })
	f.tt.Advance(32 * time.Millisecond)
	f.click("预览更新")
	f.wait("本地节点有手工修改")
	f.click("处理方式")
	f.click("采用订阅")
	f.click("确认此项")
	f.wait("送至工作区审阅")
	f.click("送至工作区审阅")
	f.wait("预览更新")
	if bytes.Contains(f.raw, []byte("hand.invalid")) || f.current.Peek() != local {
		t.Fatal("failed to preview, or changed live document")
	}
}

func TestDeleteReferencedNodeRequiresExplicitReplacement(t *testing.T) {
	first := pasted + "proxy-groups:\n  - name: 备用\n    type: fallback\n    proxies: [Tokyo, DIRECT, Osaka] # 优先级\nrules:\n  - DOMAIN,docs.example,Tokyo\n  - MATCH,备用\n"
	f := mount(t, "", sub.Source{Name: "区域线路", Text: first})
	f.wait("预览更新")
	f.click("预览更新")
	f.wait("送至工作区审阅")
	f.click("送至工作区审阅")
	f.wait("预览更新")
	if string(f.raw) != first {
		t.Fatal("first full YAML was changed")
	}
	if err := f.lib.Complete(f.source, f.raw); err != nil {
		t.Fatal(err)
	}
	f.c.Post(func() { f.current.Set(first) })
	f.tt.Advance(16 * time.Millisecond)
	f.click("编辑 区域线路")
	f.wait("从剪贴板粘贴")
	f.tt.SetClipboard("proxies:\n  - {name: Osaka, type: ss, server: test2.invalid, port: 443, password: private}\n")
	f.click("从剪贴板粘贴")
	f.click("保存并预览")
	f.wait("仍有引用")
	if !f.tt.HasText("备用 · fallback 第 1 项") || !f.tt.HasText("规则 第 1 条") || f.tt.HasText("送至工作区审阅") {
		t.Fatalf("incomplete dependency list %q", f.tt.Texts())
	}
	f.click("处理方式")
	if f.tt.HasText("移除组内引用") {
		t.Fatal("offered to drop a rule target")
	}
	f.click("替换引用")
	f.typeText("将引用改为", "Osaka")
	f.click("确认此项")
	f.wait("送至工作区审阅")
	if string(f.raw) != first {
		t.Fatal("resolution sent before explicit review")
	}
	f.click("送至工作区审阅")
	f.wait("预览更新")
	if !bytes.Contains(f.raw, []byte("[Osaka, DIRECT] # 优先级")) || !bytes.Contains(f.raw, []byte("DOMAIN,docs.example,Osaka")) || bytes.Contains(f.raw, []byte("Tokyo")) || f.current.Peek() != first {
		t.Fatalf("bad candidate or active version changed: %q", f.raw)
	}
}
