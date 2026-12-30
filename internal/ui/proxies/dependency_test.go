package proxies

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"nelan/internal/profile"
	"nelan/internal/ui/kit"
)

const dependencyFixture = `proxies:
  - {name: Tokyo, type: http, server: sensitive-gateway, dialer-proxy: Relay}
  - {name: Relay, type: socks5, server: sensitive-hop, dialer-proxy: Gateway}
  - {name: Gateway, type: direct}
proxy-groups:
  - {name: Office, type: fallback, proxies: [Tokyo, Tokyo, Gateway, DIRECT], use: [local.feed], empty-fallback: REJECT}
  - {name: Media, type: url-test, proxies: [Gateway, Tokyo]}
proxy-providers:
  local.feed: {type: http, url: 'https://sensitive-feed', proxy: Gateway}
rule-providers:
  Sites: {type: file, path: /sensitive-path}
rules:
  - RULE-SET,Sites,Office
  - DOMAIN,sensitive-target,Media
  - MATCH,DIRECT
dns:
  enable: true
  nameserver: ['https://sensitive-query#Office']
  nameserver-policy: {'rule-set:Sites': 'https://sensitive-policy#Media'}
  fallback: ['tls://sensitive-data#RULES']
`

func (w *workspace) openDependencyView(label string) {
	w.t.Helper()
	w.click(label)
	for range 1500 {
		runtime.Gosched()
		w.Advance(16 * time.Millisecond)
		if w.HasText("当前 YAML") {
			w.Advance(300 * time.Millisecond)
			return
		}
	}
	w.t.Fatal("dependency view did not finish loading", w.Texts())
}

func (w *workspace) dependencyLocation(path string) {
	w.t.Helper()
	want, ok := w.doc.Peek().Locate(path)
	if !ok || want != w.location {
		w.t.Fatalf("location %q (%d,%d), want %q (%d,%d)", w.location.Path, w.location.Line, w.location.Column, path, want.Line, want.Column)
	}
}

func (w *workspace) visibleDependencyActions(labels ...string) {
	w.t.Helper()
	for _, label := range labels {
		control, ok := w.AccessNamed(label)
		if !ok || control.Offscreen || control.Bounds.H < 24 || control.Bounds.W < 24 ||
			control.Bounds.H+1 < control.UnclippedBounds.H || control.Bounds.W+1 < control.UnclippedBounds.W {
			w.t.Fatalf("missing or clipped %q, visible %v, layout %v", label, control.Bounds, control.UnclippedBounds)
		}
	}
}

func TestDependencyViewFollowLocateAndReturn(t *testing.T) {
	d := document(t, dependencyFixture)
	w := mount(t, d, nil, nil)
	w.click("列表")
	w.fill("搜索代理", "offICE")
	w.click("查看Office策略")
	w.openDependencyView("查看配置依赖")
	w.visibleDependencyActions("返回代理", "查看策略组 Office", "定位定义", "搜索引用", "定位空组回退 · REJECT")
	w.render("dependencies-wide")
	if !w.Checked("查看策略组 Office") || !w.HasText("未发现循环或失效引用") || w.location.Path != "" {
		t.Fatal(w.Texts())
	}
	w.click("定位故障转移 2 · Tokyo")
	w.dependencyLocation("proxy-groups[0].proxies[1]")
	w.click("定位空组回退 · REJECT")
	w.dependencyLocation("proxy-groups[0].empty-fallback")
	w.click("追踪故障转移 1 · Tokyo")
	w.box("拨号链  Tokyo → Relay → Gateway")
	w.click("定位定义")
	w.dependencyLocation("proxies[0]")
	w.click("定位拨号中转 · Relay")
	w.dependencyLocation("proxies[0].dialer-proxy")
	w.click("追踪拨号中转 · Relay")
	w.click("被引用")
	w.click("定位拨号中转 · Tokyo")
	w.dependencyLocation("proxies[0].dialer-proxy")
	w.click("上一级")
	w.click("上一级")
	w.click("追踪节点提供方 1 · local.feed")
	w.click("定位定义")
	w.dependencyLocation(`proxy-providers["local.feed"]`)
	w.click("上一级")
	w.click("被引用")
	w.click("追踪规则出口 · 规则 1")
	w.click("定位匹配规则集 · Sites")
	w.dependencyLocation("rules[0]")
	w.click("追踪匹配规则集 · Sites")
	w.click("定位定义")
	w.dependencyLocation("rule-providers.Sites")
	w.click("追踪匹配规则集 1 · nameserver-policy 1")
	w.click("定位DNS 出口 · Media")
	w.dependencyLocation("dns.nameserver-policy.rule-set:Sites")
	w.click("返回代理")
	if !w.Checked("列表") || w.model.query.Peek() != "offICE" || !w.HasText("组定义") || len(w.selected) != 0 || string(d.Raw) != dependencyFixture {
		t.Fatal("lost inspector state or changed routing", w.Texts())
	}
}

func TestDependencyViewNarrowSearchAndRemount(t *testing.T) {
	var c *ui.Context
	w := mount(t, document(t, dependencyFixture), nil, func(o *Options) { c = ui.Current() })
	w.Resize(460, 600)
	w.Advance(time.Second)
	w.openDependencyView("配置依赖")
	w.click("依赖类型")
	w.click("DNS")
	w.model.Focus()
	w.Type("offICE")
	w.Advance(300 * time.Millisecond)
	w.click("查看DNS nameserver 1")
	w.click("定位DNS 出口 · Office")
	w.dependencyLocation("dns.nameserver[0]")
	w.click("追踪DNS 出口 · Office")
	w.visibleDependencyActions("上一级", "返回列表", "定位定义", "搜索配置依赖", "搜索引用", "定位故障转移 1 · Tokyo")
	if w.box("搜索引用").W < 125 {
		t.Fatal("reference filter is too narrow for its placeholder")
	}
	w.render("dependencies-narrow")
	w.click("定位故障转移 1 · Tokyo")
	w.dependencyLocation("proxy-groups[0].proxies[0]")
	w.mounted.Set(false)
	w.Advance(time.Second)
	w.mounted.Set(true)
	w.Advance(time.Second)
	w.click("上一级")
	w.click("返回列表")
	w.box("查看DNS nameserver 1")
	w.click("清空搜索配置依赖")
	w.fill("搜索配置依赖", "sensitive")
	w.box("没有匹配的依赖")
	w.click("清除依赖筛选")
	w.click("依赖类型")
	w.click("拨号链")
	w.click("查看节点 Tokyo")
	w.MoveTo(ui.Point{X: 5, Y: 5})
	w.SetDark(true)
	c.Post(func() { c.SetTheme(kit.DarkTheme()) })
	w.Advance(time.Second)
	w.render("dependencies-narrow-dark")
	w.click("返回代理")
	w.box("搜索代理")
}

func TestDependencyListScrollRestoredOnReturn(t *testing.T) {
	var raw strings.Builder
	raw.WriteString("proxy-groups: [{name: Group, type: select, proxies: [DIRECT]}]\nrules:\n")
	for i := range 300 {
		fmt.Fprintf(&raw, "- DOMAIN,example-%d,Group\n", i)
	}
	w := mount(t, document(t, raw.String()), nil, nil)
	w.Resize(460, 600)
	w.Advance(time.Second)
	w.openDependencyView("配置依赖")
	w.Scroll(w.box("依赖对象列表").Center(), 0, 620)
	w.Advance(time.Second)
	const row = "查看规则 规则 11"
	y := w.box(row).Y
	w.click(row)
	w.click("定位定义")
	w.dependencyLocation("rules[10]")
	w.click("追踪规则出口 · Group")
	w.click("返回列表")
	if got := w.box(row).Y; got < y-1 || got > y+1 {
		t.Fatalf("lost object list scroll, y=%f want %f", got, y)
	}
	w.click(row)
	w.click("追踪规则出口 · Group")
	w.click("被引用")
	w.Scroll(w.box("配置引用列表").Center(), 0, 630)
	w.Advance(time.Second)
	const link = "追踪规则出口 · 规则 12"
	y = w.box(link).Y
	w.click(link)
	w.click("上一级")
	if got := w.box(link).Y; got < y-1 || got > y+1 {
		t.Fatalf("lost reference list scroll, y=%f want %f", got, y)
	}
}

func TestDependencyViewIssuesAndPrivateFields(t *testing.T) {
	d := document(t, `proxies: [{name: Endpoint, type: http, server: sensitive, dialer-proxy: Pick}]
proxy-groups: [{name: Pick, type: select, include-all: true}]
proxy-providers: {'https://sensitive-name': {type: file, path: sensitive-path, dialer-proxy: sensitive-missing}}
dns: {nameserver: ['https://sensitive-address#sensitive-interface']}
rules: ['DOMAIN,sensitive-condition,Pick']
`)
	w := mount(t, d, nil, nil)
	w.openDependencyView("配置依赖")
	w.click("5 处待检查")
	w.render("dependencies-issues")
	if !w.HasText("循环引用") {
		t.Fatal(w.Texts())
	}
	w.click("定位自动包含 · 本地节点集合")
	w.dependencyLocation("proxy-groups[0].include-all")
	w.click("查看节点提供方 •••")
	w.box("失效引用 · 未找到定义")
	w.click("定位拨号中转 · 未解析")
	w.dependencyLocation("proxy-providers.https://sensitive-name.dialer-proxy")
	w.click("查看DNS nameserver 1")
	w.box("未匹配出口，可能指定了网卡")
	values := w.Texts()
	for _, n := range w.AccessAll() {
		values = append(values, n.Name, n.Value, n.Description, n.Placeholder)
	}
	if strings.Contains(strings.Join(values, " "), "sensitive") {
		t.Fatal("leaked private values")
	}
}

func TestDependencyViewKeepsUnsupportedGroupIntact(t *testing.T) {
	const raw = "proxy-groups: [{name: Legacy, type: relay, proxies: [DIRECT, REJECT]}]\n"
	w := mount(t, document(t, raw), nil, func(o *Options) {
		o.Locate = nil
		o.Preview = func(string, []byte) { t.Fatal("inspection requested a configuration change") }
	})
	w.openDependencyView("配置依赖")
	if !w.HasText("已不支持 relay") || !w.HasText("dialer-proxy") || w.HasText("定位定义") {
		t.Fatal(w.Texts())
	}
	w.click("追踪中继 1 · DIRECT")
	w.box("内核内置策略，本文件没有对应定义。")
	w.click("返回代理")
	if string(w.doc.Peek().Raw) != raw || len(w.selected) != 0 {
		t.Fatal("inspection changed the imported strategy")
	}
}

func TestDependencyViewLargeAndReplacement(t *testing.T) {
	var raw strings.Builder
	raw.WriteString("proxy-groups: [{name: Group, type: select, proxies: [DIRECT]}]\nrules:\n")
	for i := range 10000 {
		fmt.Fprintf(&raw, "- DOMAIN,hidden-%d,Group\n", i)
	}
	w := mount(t, document(t, raw.String()), nil, nil)
	w.openDependencyView("配置依赖")
	w.click("被引用")
	if len(w.Texts()) > 180 || w.HasText("规则 9500") {
		t.Fatal("list not virtualized", len(w.Texts()))
	}
	w.fill("搜索引用", "规则 9500")
	w.click("定位规则出口 · 规则 9500")
	w.dependencyLocation("rules[9499]")
	w.click("追踪规则出口 · 规则 9500")
	w.click("上一级")
	w.box("追踪规则出口 · 规则 9500")
	w.location = profile.Location{}
	w.doc.Set(document(t, fixture))
	w.Advance(time.Second)
	w.awaitText("查看策略组 Work")
	if w.HasText("规则 9500") || w.location.Path != "" {
		t.Fatal("reused old dependency selection")
	}
	w.model.Reveal("Work", "B")
	w.Advance(time.Second)
	w.box("Work  /  B")
	if len(w.selected) != 0 || w.location.Path != "" {
		t.Fatal("inspection switched proxies or located a field")
	}
}

func TestDependencySearchLargeGroupKeepsOccurrences(t *testing.T) {
	const size = 12000
	d := document(t, "proxy-groups: [{name: Group, type: fallback, proxies: ["+strings.Repeat("DIRECT,", size)+"]}]\n")
	g := indexDependencies(t.Context(), d)
	if got := g.rows("故障转移", "故障转移 11999"); len(got) != 1 || got[0] != 0 {
		t.Fatalf("missing numbered member in %v", got)
	}
	// Typing in either search box should not allocate a formatted label per
	// examined edge on every keystroke. A miss traverses the entire group.
	n := testing.AllocsPerRun(3, func() { g.rows(allDependencies, "no-result") })
	t.Logf("%.0f search allocations for %d references", n, size)
	if n > 16 {
		t.Fatalf("full search used %.0f allocations for %d repeated references", n, size)
	}
}

func TestDependencyViewRevealsOffscreenDefinitionAndRestoresOriginalList(t *testing.T) {
	var raw strings.Builder
	raw.WriteString("proxies:\n")
	for i := range 2000 {
		fmt.Fprintf(&raw, "- {name: Node-%04d, type: http}\n", i)
	}
	w := mount(t, document(t, raw.String()), nil, nil)
	w.click("列表")
	w.model.Reveal("", "Node-1880")
	w.Advance(time.Second)
	const label = "Node-1880"
	before := w.box(label)
	w.openDependencyView("查看配置依赖")
	w.visibleDependencyActions("查看节点 Node-1880", "定位定义")
	if !w.Checked("查看节点 Node-1880") || len(w.Texts()) > 180 {
		t.Fatal("definition was not revealed in the virtual index")
	}
	w.click("定位定义")
	w.dependencyLocation("proxies[1880]")
	w.click("返回代理")
	after := w.box(label)
	if !w.Checked("列表") || after.Y < before.Y-1 || after.Y > before.Y+1 {
		t.Fatalf("lost original position %v -> %v", before, after)
	}
}

func TestDependencyViewBeforeImportAndChangingRevision(t *testing.T) {
	w := mount(t, nil, nil, nil)
	w.click("配置依赖")
	w.click("导入配置")
	if !w.imported || w.HasText("未发现循环") {
		t.Fatal("absent document treated as checked")
	}
	w.model.Focus()
	w.doc.Set(document(t, "rules: ['MATCH,REJECT']\n"))
	w.Advance(time.Second)
	w.awaitText("查看规则 规则 1")
	w.Advance(time.Second)
	if !w.Focused("搜索配置依赖") {
		t.Fatal("pending search focus was lost")
	}
	w.click("定位规则出口 · REJECT")
	w.dependencyLocation("rules[0]")
	w.doc.Set(document(t, "mode: rule\n"))
	w.Advance(time.Second)
	w.awaitText("没有可展示的配置依赖")
	w.doc.Set(nil)
	w.Advance(time.Second)
	w.box("暂无代理组或节点")
	w.click("返回代理")
	w.box("搜索代理")
}
