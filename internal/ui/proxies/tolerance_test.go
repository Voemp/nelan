package proxies

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestToleranceEditsOneValueAndKeepsOriginalBytes(t *testing.T) {
	const withValue = "\ufeffproxy-groups:\r\n  - {name: 快速, type: url-test, tolerance: 42, proxies: [DIRECT]} # keep\r\n"
	for _, tc := range []struct{ raw, want string }{
		{withValue, strings.Replace(withValue, "42", "90", 1)},
		{strings.Replace(withValue, "tolerance: 42, ", "", 1), strings.Replace(withValue, "{name: 快速, type: url-test, tolerance: 42,", "{tolerance: 90, name: 快速, type: url-test,", 1)},
		{"proxy-groups:\r\n  - name: 快速 # comment\r\n    type: url-test\r\n    proxies: [DIRECT]\r\n",
			"proxy-groups:\r\n  - tolerance: 90\r\n    name: 快速 # comment\r\n    type: url-test\r\n    proxies: [DIRECT]\r\n"},
		{"proxy-groups:\n- type: url-test\n  name: Fast\n  tolerance: 0 # keep\n  proxies: [DIRECT]",
			"proxy-groups:\n- type: url-test\n  name: Fast\n  tolerance: 90 # keep\n  proxies: [DIRECT]"},
	} {
		d := document(t, tc.raw)
		r := toleranceRequest{d, d.Groups[0]}
		edit := r.edit()
		if edit == nil {
			t.Fatalf("no edit for %q", tc.raw)
		}
		candidate := edit.candidate(d.Raw, "90")
		if string(candidate) != tc.want || string(d.Raw) != tc.raw {
			t.Fatalf("candidate %q, original %q", candidate, d.Raw)
		}
		next := document(t, string(candidate))
		if next.Groups[0].Type != d.Groups[0].Type || next.Groups[0].Members[0].Name != "DIRECT" {
			t.Fatal(next.Groups)
		}
	}
	for _, raw := range []string{
		"proxy-groups: [{name: Manual, type: select, proxies: [DIRECT]}]",
		"proxy-groups: [&auto {name: Fast, type: url-test, proxies: [DIRECT]}]\nalso: *auto",
		"base: &auto {type: url-test, tolerance: 3}\nproxy-groups: [{name: Fast, <<: *auto, proxies: [DIRECT]}]",
		"proxy-groups: [{name: Fast, type: url-test, tolerance: &a 20, proxies: [DIRECT]}]\nalso: *a",
		"proxy-groups: [{name: Fast, type: url-test, tolerance: '20', proxies: [DIRECT]}]",
	} {
		d := document(t, raw)
		if e := (&toleranceRequest{d, d.Groups[0]}).edit(); e != nil {
			t.Fatalf("offered unsafe edit for %q", raw)
		}
	}
}

func TestToleranceOnlyProposesReviewAgainstCurrentVersion(t *testing.T) {
	d := document(t, fixture)
	var source string
	var raw []byte
	w := mount(t, d, snapshot(), func(o *Options) {
		o.Preview = func(label string, data []byte) { source, raw = label, data }
	})
	w.click("查看Work策略")
	if w.HasText("自动选择容差") {
		t.Fatal("manual group exposes automatic settings")
	}
	w.click("查看Auto策略")
	w.click("自动选择容差")
	w.awaitText("此组未声明")
	w.click("延迟容差")
	w.Type("50")
	w.Advance(50 * time.Millisecond)
	w.click("预览更改")
	if !strings.Contains(source, "Auto") || !bytes.Contains(raw, []byte("tolerance: 50")) || len(w.selected) != 0 || string(w.doc.Peek().Raw) != fixture {
		t.Fatal(source, w.Texts())
	}
	candidate := document(t, string(raw))
	if len(candidate.Groups) != len(d.Groups) {
		t.Fatal("group count changed")
	}
	for i, g := range candidate.Groups {
		old := d.Groups[i]
		if g.Name != old.Name || g.Type != old.Type || len(g.Members) != len(old.Members) {
			t.Fatal("group order or policy changed")
		}
		for j, m := range g.Members {
			if m.Name != old.Members[j].Name {
				t.Fatal("member order changed")
			}
		}
	}
	raw = nil
	w.click("自动选择容差")
	w.awaitText("此组未声明")
	w.click("延迟容差")
	w.Type("10")
	w.Advance(time.Second)
	w.doc.Set(document(t, fixture+"\n# updated\n"))
	w.Advance(time.Second)
	w.box("配置已更新，请关闭后重新检查。")
	w.ClickAt(w.box("预览更改").Center())
	w.click("取消")
	if raw != nil || !reflect.DeepEqual(w.live.Peek(), snapshot()) {
		t.Fatal("stale draft escaped approval")
	}
}

func TestToleranceBounds(t *testing.T) {
	for _, input := range []string{"", " 1", "1ms", "1.0", "0xFF", "012", "-1", "65536", "5\nkey: true"} {
		if validTolerance(input) {
			t.Errorf("accepted %q", input)
		}
	}
	for _, input := range []string{"0", "1", "65535"} {
		if !validTolerance(input) {
			t.Errorf("unexpected rejection %q", input)
		}
	}
}
