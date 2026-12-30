package proxies

import (
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func (w *workspace) report(group, now string) {
	w.t.Helper()
	next := maps.Clone(w.live.Peek())
	g := next[group]
	g.Now = now
	next[group] = g
	w.live.Set(next)
	w.Advance(40 * time.Millisecond)
}

func TestSwitchUndoOnlyAfterConfirmedTransitionAndKeepsOrder(t *testing.T) {
	d := document(t, fixture)
	w := mount(t, d, snapshot(), nil)
	w.click("Work · B")
	w.click("查看Work策略")
	if !w.HasText("等待内核确认") || w.HasText("观察到切换") || w.HasText("撤销切换") {
		t.Fatal(w.Texts())
	}
	w.ClickAt(w.box("Work · A").Center())
	w.Advance(time.Second)
	if len(w.selected) != 1 {
		t.Fatal("overlapping selection requests", w.selected)
	}
	w.mounted.Set(false)
	w.Advance(time.Second)
	w.report("Work", "B")
	w.mounted.Set(true)
	w.Advance(time.Second)
	if !w.HasText("Auto → B · 手动选择") || !w.Checked("Work · B") {
		t.Fatal(w.Texts())
	}
	w.busy.Set(true)
	w.Advance(time.Second)
	w.ClickAt(w.box("撤销Work切换").Center())
	w.busy.Set(false)
	w.Advance(time.Second)
	if len(w.selected) != 1 {
		t.Fatal("undo while busy")
	}
	w.click("撤销切换")
	if !slices.Equal(w.selected, []string{"Work/B", "Work/Auto"}) || w.location != d.Groups[0].Members[1].Location ||
		!w.Checked("Work · B") || !w.HasText("等待内核确认") {
		t.Fatal(w.selected, w.location, w.Texts())
	}
	w.report("Work", "Auto")
	if _, ok := w.Find("撤销Work切换"); ok || !w.HasText("B → Auto · 撤销切换") || !w.Checked("Work · Auto") {
		t.Fatal(w.Texts())
	}
	if string(d.Raw) != fixture || !(w.box("Work · B").X < w.box("Work · Auto").X && w.box("Work · Auto").X < w.box("Work · A").X) {
		t.Fatal("switch reordered the file or display")
	}
}

func TestGroupUndoRequiresExactRemainingWorkspaceRevision(t *testing.T) {
	var revision *ui.Signal[uint64]
	var sent []Choice
	w := mount(t, document(t, fixture), snapshot(), func(o *Options) {
		revision = ui.NewSignal(uint64(41))
		o.UndoRevision = func(group, from, to string) uint64 {
			if group == "Work" && from == "Auto" && to == "B" {
				return revision.Get()
			}
			return 0
		}
		o.Select = func(r Choice) { sent = append(sent, r) }
	})
	w.click("Work · B")
	w.report("Work", "B")
	w.box("撤销Work切换")
	revision.Set(42)
	w.Advance(time.Second)
	if _, ok := w.Find("撤销Work切换"); ok || len(sent) != 1 {
		t.Fatal("undo survived a different workspace action", sent)
	}
}

func TestHostRejectionClearsOnlyMatchingChoice(t *testing.T) {
	var sent []Choice
	w := mount(t, document(t, fixture), snapshot(), func(o *Options) {
		o.Select = func(r Choice) { sent = append(sent, r) }
	})
	w.click("Work · B")
	sent[0].Rejected()
	w.Advance(time.Second)
	w.click("Work · A")
	sent[0].Rejected()
	w.Advance(time.Second)
	if w.model.pending.Peek() == nil {
		t.Fatal("old failure canceled a later choice")
	}
	sent[1].Rejected()
	w.report("Work", "A")
	if _, ok := w.Find("撤销Work切换"); ok || w.model.pending.Peek() != nil {
		t.Fatal("attributed late result to rejected choice")
	}
}

func TestSwitchUndoRevokedOnStaleOrUnconfirmedRequest(t *testing.T) {
	for _, action := range []string{"timeout", "unexpected", "membership", "version", "offline", "current", "group"} {
		t.Run(action, func(t *testing.T) {
			w := mount(t, document(t, fixture), snapshot(), nil)
			w.click("Work · B")
			w.click("查看Work策略")
			switch action {
			case "timeout":
				w.Advance(30 * time.Second)
				w.report("Work", "B")
				if !w.HasText("Auto → B · 原因未报告") {
					t.Fatal("credited a late observation", w.Texts())
				}
			case "unexpected":
				w.report("Work", "A")
				w.report("Work", "B")
			default:
				w.report("Work", "B")
				w.box("撤销Work切换")
				switch action {
				case "version":
					w.doc.Set(document(t, fixture+"# changed\n"))
				case "offline":
					w.running.Set(false)
				case "current":
					w.report("Work", "A")
				case "membership", "group":
					next := maps.Clone(w.live.Peek())
					g := next["Work"]
					if action == "group" {
						g.Type = "URLTest"
					} else {
						g.All = []string{"B", "Auto", "A"}
					}
					next["Work"] = g
					w.live.Set(next)
				}
			}
			w.Advance(time.Second)
			if _, ok := w.Find("撤销Work切换"); ok || w.model.pending.Peek() != nil || len(w.selected) != 1 {
				t.Fatal("retained stale undo", w.Texts())
			}
		})
	}
}
