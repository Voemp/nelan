package proxies

import (
	"strings"
	"testing"
	"time"
)

func (w *workspace) fill(label, value string) {
	w.t.Helper()
	w.click(label)
	w.Type(value)
	w.Advance(20 * time.Millisecond)
}

func (w *workspace) confirmFacts(name, region, carrier string) {
	w.t.Helper()
	w.click("查看Work · " + name + "详情")
	w.click("核实节点属性")
	if region != "" {
		w.fill("已核实地区", region)
	}
	if carrier != "" {
		w.fill("已核实运营商", carrier)
	}
	w.click("确认本地记录")
	w.click("关闭代理详情")
}

func TestLocalFactsRequireConfirmationAndExactDefinition(t *testing.T) {
	d := document(t, fixture)
	w := mount(t, d, snapshot(), nil)
	for _, name := range []string{"Cloud 1", "Auto", "DIRECT"} {
		w.click("查看Work · " + name + "详情")
		if w.HasText("核实节点属性") || !w.HasText("地区、运营商未知") {
			t.Fatal("no local proxy definition", w.Texts())
		}
		w.click("关闭代理详情")
	}
	w.click("查看Work · A详情")
	w.click("核实节点属性")
	w.fill("已核实地区", "https://private.example.test/code")
	w.ClickAt(w.box("确认本地记录").Center())
	w.Advance(time.Second)
	if !w.HasText("不要输入网址") || len(w.model.facts.Peek()) != 0 {
		t.Fatal(w.Texts())
	}
	w.click("取消")
	w.click("核实节点属性")
	w.fill("已核实地区", "JP")
	w.click("取消")
	if !w.HasText("地区、运营商未知") || len(w.model.facts.Peek()) != 0 {
		t.Fatal(w.Texts())
	}
	w.click("关闭代理详情")
	w.confirmFacts("A", "JP", "ISP")
	w.confirmFacts("B", "JP", "")
	w.click("查看Work · B详情")
	if !w.HasText("地区 JP · 运营商 未知（本机确认）") {
		t.Fatal(w.Texts())
	}
	w.click("关闭代理详情")
	w.click("筛选代理线路")
	w.fill("筛选地区", "jp")
	w.box("Work · B")
	w.box("Work · A")
	if _, ok := w.Find("Work · Cloud 1"); ok {
		t.Fatal("unknown provider accepted")
	}
	w.fill("筛选运营商", "isp")
	w.box("Work · A")
	if _, ok := w.Find("Work · B"); ok {
		t.Fatal("invented a missing carrier")
	}
	w.click("查看Work · A详情")
	w.click("核实节点属性")
	w.click("清除记录")
	w.box("没有匹配的代理")
	if len(w.model.facts.Peek()) != 1 || len(w.selected) > 0 || string(d.Raw) != fixture {
		t.Fatal("facts changed runtime, file or another node")
	}
	w.click("重置条件")
	w.click("查看Work · B详情")
	w.click("核实节点属性")
	w.fill("已核实运营商", "New")
	w.doc.Set(document(t, strings.Replace(fixture, "b.example.test", "new.example.test", 1)))
	w.Advance(time.Second)
	w.ClickAt(w.box("确认本地记录").Center())
	w.Advance(time.Second)
	if !w.HasText("节点定义已变更") || len(w.model.facts.Peek()) != 0 {
		t.Fatal("stale edit was accepted", w.Texts())
	}
	w.click("取消")
	if !w.HasText("地区、运营商未知") || w.HasText("本机确认") {
		t.Fatal("reused evidence after replacing an endpoint", w.Texts())
	}
}
