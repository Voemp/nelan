package syncview

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"nelan/internal/configsync"
	"nelan/internal/store"
	"nelan/internal/ui/kit"
)

type fakeSecrets map[string][]byte

func (m fakeSecrets) Get(k string) ([]byte, error) {
	b, ok := m[k]
	if !ok {
		return nil, mygo.ErrSecretNotFound
	}
	return bytes.Clone(b), nil
}
func (m fakeSecrets) Set(k string, value []byte) error { m[k] = bytes.Clone(value); return nil }
func (m fakeSecrets) Delete(k string) error            { delete(m, k); return nil }

const localYAML = `mixed-port: 7890
proxies: [{name: Server, password: private-node-secret}]
proxy-groups:
  - {name: 开发, type: select, proxies: [Server]}
  - {name: 国际, type: select, proxies: [Server]}
rules:
  - DOMAIN-SUFFIX,npmjs.org,开发
  - DOMAIN-SUFFIX,figma.com,国际
  - DOMAIN-SUFFIX,example.org,DIRECT
  - DOMAIN,docs.example.org,开发
  - MATCH,DIRECT
`
const remoteYAML = `rules:
  - DOMAIN-SUFFIX,npmjs.org,国际
  - DOMAIN-SUFFIX,figma.com,DIRECT
  - DOMAIN,docs.example.org,开发
  - DOMAIN-SUFFIX,example.org,DIRECT
  - MATCH,DIRECT
`

func testOptions(t *testing.T) Options {
	t.Helper()
	dir := t.TempDir()
	return Options{
		Dir: dir, Secrets: store.NewSecretStore(fakeSecrets{}, filepath.Join(dir, "secrets")),
		Current: func() []byte { return []byte(localYAML) }, Preview: func(string, []byte) {},
		Locate: func(int) {}, Back: func() {}, Module: "rules",
		Repository: configsync.Repository{Repo: "example/private", Branch: "work/main", Path: "studio/rules.yaml"},
	}
}

func assertCleanReactiveGraph(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if v := tt.Untracked(); len(v) != 0 {
		t.Errorf("untracked %v", v)
	}
	if v := tt.StaticEffects(); len(v) != 0 {
		t.Errorf("static effects %v", v)
	}
	if v := tt.OwnedWrites(); len(v) != 0 {
		t.Errorf("owned writes %v", v)
	}
}

func click(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	if err := tt.Click(name); err != nil {
		t.Fatalf("click %s: %v, elements %v", name, err, tt.Texts())
	}
	tt.Advance(230 * time.Millisecond)
}

func until(t *testing.T, tt *ui.Tester, text string) {
	t.Helper()
	for range 1200 {
		if tt.HasText(text) {
			tt.Advance(240 * time.Millisecond)
			return
		}
		runtime.Gosched()
		tt.Advance(16 * time.Millisecond)
	}
	t.Fatalf("missing %q, elements %v", text, tt.Texts())
}

func capture(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	img := tt.Image()
	if img == nil || img.Bounds().Dx() == 0 {
		t.Fatal("empty image")
	}
	if dir := os.Getenv("NELAN_SCREENSHOT_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "sync-"+name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, img); err != nil {
			t.Error(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDeviceBaselinePartialPreviewAndStaleHandoff(t *testing.T) {
	opts := testOptions(t)
	opts.Incoming = &Incoming{ID: "peer-1/active", Name: "家中主机", Raw: []byte(remoteYAML)}
	var c *ui.Context
	current := []byte(localYAML)
	var got []byte
	located, backs := 0, 0
	checkMain := func() {
		if ui.Current() != c {
			t.Error("callback off the UI thread")
		}
	}
	opts.Current = func() []byte { checkMain(); return current }
	opts.Locate = func(line int) { checkMain(); located = line }
	opts.Back = func() { checkMain(); backs++ }
	opts.Preview = func(source string, b []byte) {
		checkMain()
		if !strings.Contains(source, "家中主机") {
			t.Error("missing source")
		}
		got = b
	}
	tt := ui.NewTester(func() { c = ui.Current(); c.SetTheme(kit.LightTheme()); Page(opts) }, 840, 660)
	defer tt.Close()
	capture(t, tt, "device")
	click(t, tt, "比较设备配置")
	until(t, tt, "确认对应并建立基线")
	if tt.HasText("预览更改") {
		t.Fatal("enabled preview without baseline")
	}
	storage := configsync.Storage{Dir: opts.Dir, Secrets: opts.Secrets}
	if b, err := storage.Baseline("device:peer-1/active", "rules"); err != nil || b != nil {
		t.Fatal("baseline created by comparison")
	}
	click(t, tt, "确认对应并建立基线")
	until(t, tt, "已选 0 项，共 3 项可用")
	base, err := storage.Baseline("device:peer-1/active", "rules")
	if err != nil || len(base) == 0 || bytes.Contains(base, []byte("private-node-secret")) {
		t.Fatal("missing or overbroad baseline")
	}
	click(t, tt, "选择 rules / DOMAIN docs.example.org")
	if located != 10 {
		t.Fatalf("locate line %d", located)
	}
	capture(t, tt, "diff")
	click(t, tt, "预览更改")
	until(t, tt, "送交审阅")
	if !tt.HasText("docs.example.org") || got != nil {
		t.Fatalf("missing impact or early review %v", tt.Texts())
	}
	capture(t, tt, "impact")
	click(t, tt, "兼容性预检")
	if !tt.HasText("内核版本") {
		t.Fatalf("preflight %v", tt.Texts())
	}
	click(t, tt, "所选变更")
	if tt.HasText("rules / DOMAIN-SUFFIX figma.com") {
		t.Fatal("unselected item visible in candidate")
	}
	click(t, tt, "送交审阅")
	if !bytes.Contains(got, []byte("private-node-secret")) || !bytes.Contains(got, []byte("npmjs.org,开发")) ||
		bytes.Index(got, []byte("DOMAIN,docs")) > bytes.Index(got, []byte("DOMAIN-SUFFIX,example")) {
		t.Fatal("wrong review candidate")
	}
	after, err := storage.Baseline("device:peer-1/active", "rules")
	if err != nil || !bytes.Equal(base, after) || string(current) != localYAML {
		t.Fatal("preview changed baseline or local YAML")
	}
	current, got = got, nil
	click(t, tt, "送交审阅")
	if got != nil || !tt.HasText(configsync.ErrChanged.Error()) {
		t.Fatal("stale review handed off")
	}
	click(t, tt, "返回差异")
	click(t, tt, "重新比较")
	until(t, tt, "已选 0 项，共 2 项可用")
	if !tt.HasText("已一致") {
		t.Fatalf("missing aligned entry %v", tt.Texts())
	}
	click(t, tt, "全选可用项")
	click(t, tt, "取消全选")
	tt.Resize(680, 520)
	tt.SetDark(true)
	c.Post(func() { c.SetTheme(kit.DarkTheme()) })
	tt.Advance(250 * time.Millisecond)
	capture(t, tt, "diff-dark")
	click(t, tt, "返回规则")
	if backs != 1 {
		t.Fatal("back callback missing")
	}
	assertCleanReactiveGraph(t, tt)
}

func TestClipboardAndManuallyProvidedBaseline(t *testing.T) {
	opts := testOptions(t)
	var c *ui.Context
	tt := ui.NewTester(func() { c = ui.Current(); Page(opts) }, 760, 560)
	defer tt.Close()
	click(t, tt, "YAML 覆写")
	click(t, tt, "覆写来源名称")
	tt.Type("work-rules")
	c.Post(func() { c.Clipboard().SetText(remoteYAML) })
	tt.Frame()
	click(t, tt, "读取剪贴板并比较")
	until(t, tt, "从剪贴板指定基线")
	c.Post(func() { c.Clipboard().SetText(localYAML) })
	tt.Frame()
	click(t, tt, "从剪贴板指定基线")
	until(t, tt, "确认使用指定基线")
	click(t, tt, "确认使用指定基线")
	until(t, tt, "已选 0 项，共 3 项可用")
	click(t, tt, "重建基线")
	until(t, tt, "确认对应并建立基线")
	click(t, tt, "更换来源")
	click(t, tt, "选择跟踪范围")
	click(t, tt, "单个策略组")
	if !tt.HasText("策略组名称") {
		t.Fatalf("missing group field %v", tt.Texts())
	}
	assertCleanReactiveGraph(t, tt)
}

func TestExampleNeedsNoAuthorizationOrNetwork(t *testing.T) {
	opts := testOptions(t)
	opts.Secrets = nil
	opts.Module = ""
	var candidate []byte
	opts.Preview = func(source string, raw []byte) { candidate = raw }
	tt := ui.NewTester(func() {
		mount(opts, route(func(*http.Request) (*http.Response, error) {
			t.Error("network request from example")
			return nil, fmt.Errorf("no network")
		}))
	}, 760, 580)
	defer tt.Close()
	click(t, tt, "YAML 覆写")
	click(t, tt, "比较示例规则")
	until(t, tt, "已选 0 项，共 3 项可用")
	if tt.HasText("重建基线") || tt.HasText("确认对应并建立基线") {
		t.Fatal("example used persisted baseline")
	}
	click(t, tt, "选择 rules / DOMAIN docs.example.org")
	click(t, tt, "预览更改")
	until(t, tt, "docs.example.org")
	click(t, tt, "送交审阅")
	if !bytes.Contains(candidate, []byte("npmjs.org,开发")) || bytes.Index(candidate, []byte("DOMAIN,docs")) >= bytes.Index(candidate, []byte("DOMAIN-SUFFIX,example")) {
		t.Fatal("example changed more than the selection")
	}
	assertCleanReactiveGraph(t, tt)
}

type route func(*http.Request) (*http.Response, error)

func (f route) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestManualGitHubActionsUseSeparateApproval(t *testing.T) {
	opts := testOptions(t)
	opts.Module = ""
	var gets, writes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fake-auth-for-ui" {
			t.Error("missing authorization")
		}
		const base = "/repos/example/private"
		switch {
		case r.Method == http.MethodGet && r.URL.Path == base:
			gets.Add(1)
			fmt.Fprint(w, `{"id":35,"private":true,"full_name":"example/private"}`)
		case r.Method == http.MethodGet && r.URL.Path == base+"/contents/studio/rules.yaml":
			if r.URL.Query().Get("ref") != "work/main" {
				t.Error("missing ref")
			}
			json.NewEncoder(w).Encode(map[string]any{"type": "file", "sha": strings.Repeat("a", 40), "path": "studio/rules.yaml",
				"size": len(remoteYAML), "encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(remoteYAML))})
		case r.Method == http.MethodPut && r.URL.Path == base+"/contents/studio/rules.yaml":
			writes.Add(1)
			var put map[string]string
			if err := json.NewDecoder(r.Body).Decode(&put); err != nil {
				t.Error(err)
			}
			payload, err := base64.StdEncoding.DecodeString(put["content"])
			if err != nil || !bytes.HasPrefix(payload, []byte("NELAN-YAML-")) || bytes.Contains(payload, []byte("private-node-secret")) {
				t.Error("invalid encryption")
			}
			w.WriteHeader(http.StatusOK)
		default:
			t.Errorf("unexpected request %s", r.URL)
			w.WriteHeader(400)
		}
	}))
	defer server.Close()
	local, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := route(func(r *http.Request) (*http.Response, error) {
		r = r.Clone(r.Context())
		r.URL.Scheme, r.URL.Host = local.Scheme, local.Host
		return server.Client().Transport.RoundTrip(r)
	})
	tt := ui.NewTester(func() { ui.Current().SetTheme(kit.LightTheme()); mount(opts, transport) }, 920, 704)
	defer tt.Close()
	capture(t, tt, "github")
	if gets.Load() != 0 || writes.Load() != 0 {
		t.Fatal("network on mount")
	}
	click(t, tt, "GitHub 授权令牌")
	tt.Type("fake-auth-for-ui")
	if tt.HasText("fake-auth-for-ui") {
		t.Fatal("visible token")
	}
	click(t, tt, "拉取并比较")
	if gets.Load() != 0 || !tt.HasText("请先保存或清空尚未保存的令牌和备份密钥") {
		t.Fatal("used an old credential")
	}
	click(t, tt, "保存授权")
	until(t, tt, "授权令牌已保存，仅供此仓库使用")
	click(t, tt, "生成密钥")
	click(t, tt, "保存密钥")
	until(t, tt, "备份密钥已保存，仅用于此分支和文件")
	if gets.Load() != 0 {
		t.Fatal("storing secrets initiated network access")
	}
	click(t, tt, "拉取并比较")
	until(t, tt, "确认对应并建立基线")
	click(t, tt, "更换来源")
	click(t, tt, "准备上传")
	until(t, tt, "批准上传加密备份")
	if writes.Load() != 0 {
		t.Fatal("uploaded before approval")
	}
	capture(t, tt, "approval")
	click(t, tt, "取消")
	if writes.Load() != 0 {
		t.Fatal("cancel uploaded")
	}
	click(t, tt, "准备上传")
	until(t, tt, "批准上传加密备份")
	click(t, tt, "批准上传加密备份")
	until(t, tt, "已上传到 "+opts.Repository.String()+"，本地配置和基线未变")
	if writes.Load() != 1 {
		t.Fatalf("writes=%d", writes.Load())
	}
	click(t, tt, "上传时加密")
	click(t, tt, "准备上传")
	until(t, tt, "批准上传明文")
	click(t, tt, "取消")
	if writes.Load() != 1 {
		t.Fatal("unexpected second upload")
	}
	assertCleanReactiveGraph(t, tt)
}

func TestUnmountCancelsPull(t *testing.T) {
	opts := testOptions(t)
	storage := configsync.Storage{Dir: opts.Dir, Secrets: opts.Secrets}
	if err := storage.SetToken(opts.Repository.Repo, "test-token"); err != nil {
		t.Fatal(err)
	}
	started, stopped := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		close(stopped)
	}))
	defer server.Close()
	local, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	rt := route(func(r *http.Request) (*http.Response, error) {
		r = r.Clone(r.Context())
		r.URL.Scheme, r.URL.Host = local.Scheme, local.Host
		return server.Client().Transport.RoundTrip(r)
	})
	show := ui.NewSignal(true)
	opts.Back = func() { show.Set(false) }
	tt := ui.NewTester(func() { ui.Show(show, func() { mount(opts, rt) }, func() { ui.Text("已离开") }) }, 800, 640)
	defer tt.Close()
	wait := func(ch <-chan struct{}) {
		t.Helper()
		for range 1500 {
			select {
			case <-ch:
				return
			default:
				runtime.Gosched()
				tt.Advance(16 * time.Millisecond)
			}
		}
		t.Fatal("request lifecycle not observed")
	}
	click(t, tt, "拉取并比较")
	wait(started)
	click(t, tt, "返回规则")
	wait(stopped)
	if !tt.HasText("已离开") {
		t.Fatalf("late update changed unmounted view %v", tt.Texts())
	}
	assertCleanReactiveGraph(t, tt)
}

func TestLargeDiffVirtualizationAndBlockingDependency(t *testing.T) {
	opts := testOptions(t)
	var draft strings.Builder
	draft.WriteString("rules:\n")
	for i := range 1500 {
		fmt.Fprintf(&draft, "  - DOMAIN,host-%d.example,missing\n", i)
	}
	draft.WriteString("  - MATCH,DIRECT\n")
	opts.Incoming = &Incoming{ID: "bulk", Name: "设备 A", Raw: []byte(draft.String())}
	opts.Current = func() []byte { return []byte("rules: ['MATCH,DIRECT']\n") }
	opts.Preview = func(string, []byte) { t.Fatal("invalid candidate handed off") }
	storage := configsync.Storage{Dir: opts.Dir, Secrets: opts.Secrets}
	if err := storage.SetBaseline("device:bulk", "rules", opts.Current()); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func() { Page(opts) }, 650, 530)
	defer tt.Close()
	click(t, tt, "比较设备配置")
	until(t, tt, "已选 0 项，共 1500 项可用")
	r, ok := tt.Find("逐项差异")
	if !ok || r.H <= 0 || r.H > 530 || len(tt.Texts()) > 150 {
		t.Fatalf("unbounded list size %+v, %d texts", r, len(tt.Texts()))
	}
	click(t, tt, "选择 rules / DOMAIN host-0.example")
	tt.Scroll(r.Center(), 0, 900)
	tt.Advance(260 * time.Millisecond)
	if !tt.HasText("已选 1 项，共 1500 项可用") {
		t.Fatal("scroll dropped selection")
	}
	click(t, tt, "预览更改")
	until(t, tt, "阻塞")
	_ = tt.Click("送交审阅")
	if !tt.HasText("缺少节点或策略组 missing") {
		t.Fatalf("missing dependency detail %v", tt.Texts())
	}
	assertCleanReactiveGraph(t, tt)
}
