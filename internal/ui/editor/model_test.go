package editor

import (
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestBaselineSyncDiscardAndExport(t *testing.T) {
	h := mountEditor(t)
	m := h.model
	// With no pending edits, an external load replaces the editor text.
	initial := "# 保留注释\r\nmode: rule\ntun:\r  enable: false\r\n"
	h.current.Set(initial)
	h.Frame()
	if m.Text() != initial || m.Dirty() || m.state.Buffer.CanUndo() {
		t.Fatal("external load lost mixed line endings or became undoable")
	}
	proposed := strings.Replace(initial, "false", "true", 1)
	m.SetText(proposed)
	h.Frame()
	if !m.Dirty() || m.Text() != proposed {
		t.Fatal("SetText should make an isolated draft")
	}
	h.click(t, "放大编辑器")
	h.click(t, "预览更改")
	h.click(t, "导出 YAML")
	if h.exported != proposed || h.preview != proposed || h.current.Peek() != initial || !m.Dirty() {
		t.Fatal("callbacks applied changes or normalized the source")
	}
	// A successful preview can finish after a new edit. Preserve the edit.
	pending := proposed + "# 更晚的修改\n"
	m.SetText(pending)
	h.current.Set(proposed)
	h.Frame()
	if !m.Dirty() || m.Text() != pending {
		t.Fatal("an older preview clobbered the draft")
	}
	h.click(t, "放弃草稿")
	h.click(t, "取消")
	if !m.Dirty() || m.Text() != pending {
		t.Fatal("cancelling discard lost edits")
	}
	h.click(t, "放弃草稿")
	h.click(t, "确认放弃草稿")
	if m.Text() != proposed || m.Dirty() || m.state.Buffer.CanUndo() || h.discarded != 1 {
		t.Fatal("discard failed to restore the latest accepted baseline")
	}
	m.SetText(pending)
	h.Frame()
	h.current.Set(pending)
	h.Frame()
	if m.Dirty() || !m.state.Buffer.CanUndo() {
		t.Fatal("acknowledging the draft reset its history")
	}
	m.Undo()
	h.Frame()
	if !m.Dirty() || m.Text() != proposed {
		t.Fatal("undo against newly accepted baseline failed")
	}
}

func TestUnappliedOrInvalidDraft(t *testing.T) {
	h := mountEditor(t)
	m := h.model
	m.Locate(5)
	h.Frame()
	m.SetText("mode: rule\nsecret: [not-for-output\n")
	h.Frame()
	if !h.HasText("检查") || h.HasText("not-for-output") || h.HasText("查看 3 条关联连接") {
		t.Fatal("invalid draft exposed a value or a stale association")
	}
	h.click(t, "预览")
	if h.preview != m.Text() || !m.Dirty() || h.current.Peek() != sample {
		t.Fatal("invalid draft must remain available to the host validator")
	}
	m.SetText("proxy-providers:\n  not-for-output:\n    url: https://example.org/not-for-output\n")
	m.Locate(3)
	h.Frame()
	if !h.HasText("节点订阅地址") {
		t.Fatal("provider URL was not identified")
	}
	h.click(t, "查看说明 · 节点订阅地址")
	if h.HasText("not-for-output") {
		t.Fatal("description leaked a provider name or URL")
	}
	h.Key(0, ui.KeyEscape)
	m.Discard()
	h.Frame()
	if m.Text() != sample || m.Dirty() {
		t.Fatal("discard failed")
	}
}

func TestLocatingAReference(t *testing.T) {
	h := mountEditor(t)
	m := h.model
	ref := ReferenceAt(sample, 17, 5)
	newer := strings.Replace(sample, "rules:", "# 另一版\nrules:", 1)
	m.SetText(newer)
	h.Frame()
	if !m.LocateReference(ref) || m.state.CursorPos().Line != 17 {
		t.Fatal("unchanged rule did not move with the document")
	}
	m.SetText(strings.Replace(newer, "example.org", "other.example", 1))
	h.Frame()
	m.Locate(2)
	if m.LocateReference(ref) || m.state.CursorPos().Line != 1 {
		t.Fatal("stale reference moved the cursor")
	}
	m.Locate(-1)
	m.Locate(9999)
	if m.state.CursorPos().Line != 1 {
		t.Fatal("invalid location moved the cursor")
	}
	if ReferenceAt("rules:\n  - MATCH,DIRECT\n  - MATCH,DIRECT", 2, 5) != (Reference{}) {
		t.Fatal("an ambiguous historical source should have no reference")
	}
}

func TestPendingLargeOutlineDoesNotReplaceANewDraft(t *testing.T) {
	h := mountEditor(t)
	m := h.model
	m.SetText(strings.Repeat("# large\n", 5000) + sample)
	h.Frame()
	if m.outline() != nil {
		t.Fatal("a stale outline was passed off as the new document")
	}
	h.Advance(100 * time.Millisecond)
	m.SetText("mode: direct\n")
	h.Frame()
	m.Locate(1)
	h.Advance(300 * time.Millisecond)
	if !h.HasText("分流模式") || len(m.outline().sections) != 1 {
		t.Fatal("a stale parse replaced the latest document")
	}
	m.SetText(strings.Repeat("# large\n", 5000) + sample)
	h.Frame()
	h.visible.Set(false)
	h.Frame()
	h.Advance(time.Second)
	m.Discard()
	h.visible.Set(true)
	h.Frame()
	if m.Text() != sample || m.Dirty() {
		t.Fatal("background work overwrote the restored document")
	}
}

func TestSmallSidebarAndNoCallbacks(t *testing.T) {
	h := mountEditor(t)
	m := h.model
	h.width.Set(220)
	h.height.Set(160)
	m.SetText(strings.Replace(sample, "mode: rule", "mode: direct", 1))
	m.Locate(3)
	h.Frame()
	h.capture(t, "small-draft")
	if r := m.view.Bounds(); r.H < 80 || r.H > 90 || r.W > 220 {
		t.Fatalf("small editor bounds %+v", r)
	}
	h.click(t, "预览")
	if h.preview == "" {
		t.Fatal("small preview button is unreachable")
	}
	h.height.Set(440)
	h.width.Set(300)
	h.Frame()
	if r := m.view.Bounds(); r.H > 175 || r.W < 290 {
		t.Fatalf("large sidebar bounds %+v", r)
	}
}

func TestEditorWithOptionalCallbacksOmitted(t *testing.T) {
	m := New(Options{})
	tt := ui.NewTester(m.Compact, 230, 187)
	defer tt.Close()
	m.SetText("mixed-port: 7890\r\n")
	tt.Frame()
	if !m.Dirty() || m.Text() != "mixed-port: 7890\r\n" {
		t.Fatal("unbound draft not retained")
	}
	m.Export()
	m.Preview()
	m.Discard()
	tt.Frame()
	if m.Dirty() || m.Text() != "" {
		t.Fatal("unbound discard failed")
	}
	assertCleanUI(t, tt)
}

func TestReferenceBeforeMountAndWithHiddenSidebar(t *testing.T) {
	current := ui.NewSignal(sample)
	m := New(Options{Current: current.Get})
	ref := ReferenceAt(sample, 17, 5)
	if !m.LocateReference(ref) || m.state.CursorPos().Line != 16 {
		t.Fatal("could not locate before first mount")
	}
	show := ui.NewSignal(false)
	tt := ui.NewTester(func() { ui.Show(show, m.Compact) }, 235, 190)
	defer tt.Close()
	show.Set(true)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("域名后缀") {
		t.Fatal("initial location missing")
	}
	show.Set(false)
	tt.Frame()
	current.Set("ipv6: true\n" + sample)
	m.Sync()
	if !m.LocateReference(ref) || m.state.CursorPos().Line != 17 {
		t.Fatal("hidden editor used a stale outline")
	}
	show.Set(true)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("域名后缀") {
		t.Fatal("hidden location missing")
	}
	assertCleanUI(t, tt)
}

func TestLargeDocumentPublishesIndexAndChanges(t *testing.T) {
	h := mountEditor(t)
	m := h.model
	prefix := strings.Repeat("# 说明\n", 11000)
	h.current.Set(prefix + sample)
	h.Frame()
	m.SetText(prefix + strings.Replace(sample, "  stack: mixed\n", "", 1))
	h.Frame()
	h.Advance(100 * time.Millisecond)
	// Advance the test clock while the worker reads its immutable snapshot.
	// Limit the wall time only to avoid hanging on a lost result.
	deadline := time.Now().Add(5 * time.Second)
	for (m.outline() == nil || len(m.state.Blocks()) == 0) && time.Now().Before(deadline) {
		runtime.Gosched()
		h.Advance(20 * time.Millisecond)
	}
	if m.outline() == nil || len(m.state.Blocks()) != 1 {
		t.Fatal("large document never finished indexing and diffing")
	}
	m.Locate(11005)
	h.Frame()
	if !h.HasText("启用 TUN") {
		t.Fatal("indexed field missing for a long document")
	}
}
