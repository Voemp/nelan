package proxies

import (
	"context"
	"errors"
	"maps"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

type probeCall struct {
	ctx          context.Context
	name, target string
	group        bool
}

type response struct {
	delays map[string]time.Duration
	err    error
}

type probeStub struct {
	calls chan probeCall
	reply chan response
}

func mountProbes(t *testing.T) (*workspace, *probeStub) {
	t.Helper()
	stub := &probeStub{calls: make(chan probeCall, 2), reply: make(chan response, 1)}
	w := mount(t, document(t, fixture), snapshot(), func(o *Options) {
		o.Delay = func(ctx context.Context, name, target string, group bool) (map[string]time.Duration, error) {
			stub.calls <- probeCall{ctx, name, target, group}
			select {
			case r := <-stub.reply:
				return r.delays, r.err
			case <-ctx.Done():
				// A late response must not land in a new dialog or page.
				return map[string]time.Duration{"B": 77 * time.Millisecond}, nil
			}
		}
	})
	return w, stub
}

func (s *probeStub) call(t *testing.T) probeCall {
	t.Helper()
	select {
	case c := <-s.calls:
		return c
	case <-time.After(2 * time.Second):
		t.Fatal("callback did not start")
	}
	return probeCall{}
}

func (w *workspace) awaitText(text string) {
	w.t.Helper()
	for range 200 {
		runtime.Gosched()
		w.Advance(20 * time.Millisecond)
		if w.HasText(text) {
			return
		}
	}
	w.t.Fatalf("missing %q in %v", text, w.Texts())
}

func (w *workspace) enterTarget(address string) {
	w.t.Helper()
	w.click("测试目标")
	w.Type(address)
	w.Advance(100 * time.Millisecond)
	w.click("核对范围")
}

func TestGroupTestNeedsExplicitURLAndConfirmationForEveryMember(t *testing.T) {
	w, backend := mountProbes(t)
	w.click("搜索代理")
	w.Type("cloud 1")
	w.Advance(200 * time.Millisecond)
	w.click("测试Work整组延迟")
	if !w.HasText("本机 Mihomo") || !w.HasText("全部 6 个运行时成员") || !w.HasText("预计 6 次探测") {
		t.Fatal(w.Texts())
	}
	w.ClickAt(w.box("核对范围").Center())
	if w.HasText("确认测速") {
		t.Fatal("accepted a missing URL")
	}
	const address = "https://check.example.test/path?token=hidden"
	w.enterTarget(address)
	w.box(address)
	w.click("更改目标")
	w.click("核对范围")
	if len(backend.calls) != 0 {
		t.Fatal("sent a speculative probe")
	}
	w.click("确认测速")
	call := backend.call(t)
	if call.name != "Work" || call.target != address || !call.group {
		t.Fatal(call)
	}
	backend.reply <- response{delays: map[string]time.Duration{
		"Cloud 1": 51 * time.Millisecond, "Cloud 2": 0, "B": 5 * time.Millisecond, "Unexpected": time.Millisecond,
	}}
	w.awaitText("成功 2 项，未成功 1 项，未返回 3 项")
	w.click("关闭")
	w.box("51 ms · 手测")
	w.click("查看Work · Cloud 1详情")
	if !w.HasText("本机手动测试") || !w.HasText("https://check.example.test/path?…") || w.HasText("token=hidden") {
		t.Fatal(w.Texts())
	}
	if m := w.model.samples.Peek(); len(m) != 6 || m["Unexpected"].reported || m["A"].reported || !m["Cloud 2"].reported {
		t.Fatal(m)
	}
	w.click("关闭代理详情")
	w.click("清空搜索")
	w.box("未成功")
	w.box("未返回")
	w.click("文件顺序")
	if w.box("Work · B").X >= w.box("Work · Cloud 1").X || w.box("Work · A").Y <= w.box("Work · B").Y {
		t.Fatal("sorted by an older success instead of the latest test", w.Texts())
	}
	if len(w.selected) > 0 || len(backend.calls) != 0 {
		t.Fatal("test changed selection or ran twice")
	}
	w.running.Set(false)
	w.Advance(time.Second)
	if len(w.model.samples.Peek()) != 0 || w.HasText("手测") {
		t.Fatal("stale results after core shutdown")
	}
}

func TestSingleProbeRedactsErrorAndRetainsCoreBasis(t *testing.T) {
	w, backend := mountProbes(t)
	w.click("查看Work · B详情")
	w.click("测试延迟")
	w.enterTarget("http://speed.example.test/")
	if !w.HasText("预计 1 次探测") || len(backend.calls) != 0 {
		t.Fatal(w.Texts())
	}
	w.click("确认测速")
	call := backend.call(t)
	if call.name != "B" || call.group {
		t.Fatal(call)
	}
	backend.reply <- response{err: errors.New("unsafe internal controller secret")}
	w.awaitText("未能完成测试")
	if w.HasText("unsafe") || w.HasText("secret") {
		t.Fatal(w.Texts())
	}
	w.click("关闭")
	if !w.HasText("内核最近记录 43 ms") || len(w.model.samples.Peek()) != 0 {
		t.Fatal(w.Texts())
	}
	w.click("测试延迟")
	w.enterTarget("http://speed.example.test/")
	w.click("确认测速")
	backend.call(t)
	backend.reply <- response{delays: map[string]time.Duration{"B": 67 * time.Millisecond}}
	w.awaitText("成功 1 项")
	w.click("关闭")
	w.box("67 ms · 手测")
	if !w.HasText("http://speed.example.test/") || w.HasText("内核最近记录 43 ms") {
		t.Fatal(w.Texts())
	}
	w.doc.Set(document(t, fixture+"\n# new revision\n"))
	w.Advance(time.Second)
	if len(w.model.samples.Peek()) > 0 || w.HasText("内核最近记录 43 ms") {
		t.Fatal("cross-version measurement", w.Texts())
	}
	w.live.Set(snapshot())
	w.Advance(time.Second)
	if !w.HasText("内核最近记录 43 ms") {
		t.Fatal("missing refreshed history", w.Texts())
	}
}

func TestURLTestGroupNeverSubstitutesItsOwnTarget(t *testing.T) {
	w, backend := mountProbes(t)
	if _, ok := w.Find("测试Auto整组延迟"); ok {
		t.Fatal("url-test group endpoint ignores the approved target")
	}
	w.click("测试Auto当前线路延迟")
	w.enterTarget("https://choice.example.test")
	if !w.HasText("这里只测试当前线路") || len(backend.calls) != 0 {
		t.Fatal(w.Texts())
	}
	w.click("确认测速")
	call := backend.call(t)
	if call.group || call.target != "https://choice.example.test" || call.name != "Auto" {
		t.Fatal(call)
	}
	backend.reply <- response{delays: map[string]time.Duration{"Auto": time.Millisecond}}
	w.awaitText("成功 1 项")
	w.click("关闭")
	w.click("查看Auto策略")
	if !w.HasText("choice.example.test") || w.model.samples.Peek()["B"].reported {
		t.Fatal(w.Texts())
	}
	w.click("关闭代理详情")
	w.click("测试Work整组延迟")
	w.enterTarget("https://choice.example.test")
	next := maps.Clone(w.live.Peek())
	g := next["Work"]
	g.Type = "URLTest"
	next["Work"] = g
	w.live.Set(next)
	w.Advance(time.Second)
	if !w.HasText("范围已变化") || w.HasText("确认测速") {
		t.Fatal(w.Texts())
	}
}

func TestProbeCancelAndSnapshotReplacement(t *testing.T) {
	for _, action := range []string{"escape", "cancel", "unmount", "revision", "membership", "offline"} {
		t.Run(action, func(t *testing.T) {
			w, backend := mountProbes(t)
			w.click("测试Work整组延迟")
			w.enterTarget("https://example.test")
			w.click("确认测速")
			call := backend.call(t)
			switch action {
			case "escape":
				w.Key(0, ui.KeyEscape)
			case "cancel":
				w.click("取消")
			case "unmount":
				w.mounted.Set(false)
			case "revision":
				w.doc.Set(document(t, fixture+"\n# update\n"))
			case "membership":
				next := maps.Clone(w.live.Peek())
				g := next["Work"]
				g.All = []string{"A", "B", "C", "D", "E", "F"}
				next["Work"] = g
				w.live.Set(next)
			case "offline":
				w.running.Set(false)
			}
			w.Advance(time.Second)
			select {
			case <-call.ctx.Done():
			default:
				t.Fatal("probe context still active", w.Texts())
			}
			w.mounted.Set(true)
			w.running.Set(true)
			w.Advance(time.Second)
			if len(w.model.samples.Peek()) != 0 || w.HasText("77 ms") || len(backend.calls) != 0 {
				t.Fatal("late response changed state", w.Texts())
			}
		})
	}
}

func TestChangedScopeRejectsApprovalAndBadTargets(t *testing.T) {
	w, backend := mountProbes(t)
	w.click("测试Work整组延迟")
	w.click("测试目标")
	w.Type("https://user:password@check.test")
	w.Advance(100 * time.Millisecond)
	w.ClickAt(w.box("核对范围").Center())
	if !w.HasText("请填写完整") || w.HasText("确认测速") {
		t.Fatal(w.Texts())
	}
	w.click("取消")
	w.click("测试Work整组延迟")
	w.enterTarget("https://example.test")
	next := maps.Clone(w.live.Peek())
	g := next["Work"]
	g.All = append(g.All, "another")
	next["Work"] = g
	w.live.Set(next)
	w.Advance(time.Second)
	if !w.HasText("范围已变化") || w.HasText("确认测速") || len(backend.calls) != 0 {
		t.Fatal(w.Texts())
	}
	w.click("关闭")
	for _, bad := range []string{"", "file:///tmp/test", "https://", "https://a.test:65536", "http://test:0", "http://test:", "https://host/#private", "https://token@host", "http://test/a b", "http://test\\x", "https://host?\r\n"} {
		if validTarget(bad) {
			t.Errorf("accepted invalid target %q", bad)
		}
	}
	for _, good := range strings.Fields("http://127.0.0.1:8080/test https://example.test/a?case=1 https://[::1]/") {
		if !validTarget(good) {
			t.Errorf("refused valid target %q", good)
		}
	}
}
