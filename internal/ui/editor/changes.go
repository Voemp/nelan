package editor

import (
	"fmt"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	code "github.com/egoist/mygo/ui/editor"

	"nelan/internal/ui/kit"
)

// The editor paints its native gutter from DiffBase. The matching editable
// diff adds row tints and deletion separators without inserting text or
// disturbing the active selection. MyGo computes large diffs asynchronously.
func (m *Model) watchChanges() {
	c, st := ui.Current(), m.state
	diff := &code.DiffState{Old: st.DiffBase, New: st.Buffer, Editable: true}
	ui.Watch(func() [2]uint64 {
		m.base.Get()
		return [2]uint64{st.DiffBase.Version(), st.Version()}
	}, func(_, _ [2]uint64) {
		if !st.Buffer.Modified() {
			if len(st.LineBackgrounds) > 0 || len(st.Blocks()) > 0 {
				st.LineBackgrounds = nil
				st.SetBlocks(nil)
			}
			return
		}
		var cancel func()
		var update func()
		update = func() {
			if diff.Comparing() {
				// An unmounted DiffState has no view to publish completion.
				cancel = c.After(50*time.Millisecond, update)
				return
			}
			m.markChanges(diff.Hunks())
		}
		update()
		ui.OnCleanup(func() {
			if cancel != nil {
				cancel()
			}
		})
	})
}

func (m *Model) markChanges(hunks []code.DiffHunk) {
	var rows []code.LineBackground
	var lines []code.Block
	count := m.state.Buffer.LineCount()
	for _, h := range hunks {
		before, after := h.OldEnd-h.OldStart, h.NewEnd-h.NewStart
		paired := min(before, after)
		if paired > 0 {
			rows = append(rows, code.LineBackground{First: h.NewStart, Last: h.NewStart + paired - 1, Color: kit.Tokens.WarningSoft})
		}
		if after > paired {
			rows = append(rows, code.LineBackground{First: h.NewStart + paired, Last: h.NewEnd - 1, Color: kit.Tokens.SuccessSoft})
		}
		if before > paired {
			lines = append(lines, code.Block{
				Key: h.OldStart, Line: min(count-1, h.NewEnd), Above: h.NewEnd < count, Height: 2,
				Label: fmt.Sprintf("删除 %d 行", before-paired), Content: deletionMarker,
			})
		}
	}
	m.state.LineBackgrounds = rows
	m.state.SetBlocks(lines)
}

func deletionMarker(el ui.Element, _ code.Block) {
	el.Style(s.Height(2)).Draw(func(p *ui.Painter, r ui.Rect) {
		for x := r.X; x < r.X+r.W; x += 7 {
			p.Fill(ui.Rect{X: x, Y: r.Y, W: min(4, r.X+r.W-x), H: 1}, kit.Tokens.Danger, 0)
		}
	})
}
