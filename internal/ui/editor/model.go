// Package editor presents a single in-memory YAML draft in either a sidebar or
// a full-size MyGo view. Validation, approval, persistence and network actions
// belong to the host. All Model methods run on the UI thread.
package editor

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	code "github.com/egoist/mygo/ui/editor"
)

// Options accepts a snapshot function or a reactive getter for Current.
// Only Preview and Export receive raw text, which may contain credentials.
// Related and Reverse use one-based lines in the current, unedited document.
type Options struct {
	// Phone keeps editing actions reachable above the software keyboard.
	// The parent supplies the title, back button and file actions.
	Phone       bool
	Current     func() string
	CoreVersion func() string
	Preview     func(raw string)
	Export      func(raw string)
	Expand      func(bool)
	Related     func(line int) int
	Reverse     func(line int)
	OnDiscard   func()
}

type Model struct {
	opts     Options
	state    *code.State
	base     *ui.Signal[string]
	index    *ui.Signal[indexed]
	view     ui.Element
	expanded bool
}

type indexed struct {
	version uint64
	doc     *outline
}

// New creates the shared editor once. Mount Compact and Expanded in mutually
// exclusive branches. Unmounting both (e.g. a collapsed sidebar) is safe.
func New(opts Options) *Model {
	var raw string
	if opts.Current != nil {
		raw = ui.Untrack(opts.Current)
	}
	buf := code.NewBuffer(raw)
	buf.SetLanguage(code.LanguageFor("config.yaml"))
	m := &Model{
		opts: opts, base: ui.NewSignal(raw), index: ui.NewSignal(indexed{}),
		state: &code.State{
			Buffer: buf, DiffBase: code.NewBuffer(raw), ChangeColumn: true,
			TabSize: 2, Indent: code.IndentSpaces, SoftWrap: true,
			NoScrollPastEnd: true, GutterDigits: 2, GutterPadding: 3,
			Label: "最终配置 YAML，可直接编辑", Placeholder: "输入或粘贴 YAML",
			// Leave global search to the host instead of starting a chord.
			Bindings: []code.Binding{{Mods: ui.Cmd, Key: ui.KeyK, Command: code.NoCommand}},
		},
	}
	return m
}

// Text returns the exact draft, including LF, CRLF or mixed line endings.
// The editor's String method normalizes line breaks for internal byte offsets.
func (m *Model) Text() string {
	var text strings.Builder
	text.Grow(m.state.Buffer.Len())
	_, _ = m.state.Buffer.WriteTo(&text)
	return text.String()
}

// Dirty follows edits and changes to the applied baseline in UI bindings.
func (m *Model) Dirty() bool {
	m.state.Version()
	m.base.Get()
	return m.state.Buffer.Modified()
}

// SetText replaces the draft in one undoable edit. It does not apply it.
// If Current changed, update the comparison base as well.
func (m *Model) SetText(raw string) {
	m.Sync()
	if raw == m.Text() {
		return
	}
	b := m.state.Buffer
	b.EditWithLineEndings(code.Edit{Start: 0, End: b.Len(), Text: raw})
	m.state.Refresh()
}

// Sync follows a changed Current immediately, even with no view mounted.
// A dirty buffer is kept intact, including edits made after opening a preview.
func (m *Model) Sync() {
	if m.opts.Current != nil {
		m.syncBase(ui.Untrack(m.opts.Current))
	}
}

func (m *Model) syncBase(raw string) {
	if raw == m.base.Peek() {
		return
	}
	b := m.state.Buffer
	m.state.DiffBase.Reset(raw)
	if b.Modified() {
		b.MarkSavedAt(m.state.DiffBase.Snapshot())
	} else {
		b.Reset(raw)
	}
	m.base.Set(raw)
	m.state.Refresh()
}

// Discard restores the latest applied document and clears draft undo history.
func (m *Model) Discard() {
	m.Sync()
	if !m.state.Buffer.Modified() {
		return
	}
	m.state.Buffer.Reset(m.base.Peek())
	m.state.Refresh()
	if m.opts.OnDiscard != nil {
		m.opts.OnDiscard()
	}
}

// Preview hands off an uncommitted draft for review. Invalid YAML is allowed
// through for the host's validator, but unfinished IME input is not.
func (m *Model) Preview() {
	if m.opts.Preview != nil && m.state.Buffer.Modified() && !m.state.Composing() {
		m.opts.Preview(m.Text())
	}
}

func (m *Model) Export() {
	if m.opts.Export != nil && !m.state.Composing() {
		m.opts.Export(m.Text())
	}
}

func (m *Model) Undo() { m.state.Run(code.Undo) }
func (m *Model) Redo() { m.state.Run(code.Redo) }

// Find opens MyGo's find bar, expanding the editor if the host supports it.
func (m *Model) Find() {
	if (!m.view.Valid() || !m.expanded) && m.opts.Expand != nil {
		m.opts.Expand(true)
	}
	m.state.Run(code.Find)
}

// Focused reports whether the code editor has keyboard focus.
func (m *Model) Focused() bool { return m.view.Valid() && m.state.Focused() }

// Position returns just the caret position for linking the current field.
// Do not expose buffer contents to a sharing or analytics surface.
func (m *Model) Position() (int, int) {
	b := m.state.Buffer.Snapshot()
	off := m.state.Cursor()
	p := b.Pos(off)
	return p.Line + 1, utf8.RuneCountInString(b.Slice(b.LineStart(p.Line), off)) + 1
}

// Locate reveals a one-based draft line without taking keyboard focus from
// the invoking control. Invalid locations leave the current selection alone.
func (m *Model) Locate(line int) {
	if line < 1 || line > m.state.Buffer.LineCount() {
		return
	}
	s := m.state.Buffer.Line(line - 1)
	m.goTo(line, len(s)-len(strings.TrimLeft(s, " \t")))
}

func (m *Model) goTo(line, colBytes int) {
	m.state.GoTo(code.Pos{Line: line - 1, Col: colBytes})
	if len(m.state.Folded()) != 0 {
		m.state.Run(code.Unfold)
	}
}

// ReferenceAt captures the field under a one-based line and Unicode column
// from an earlier document. Retain the configuration version in the host.
// A zero Reference cannot resolve, including on invalid or ambiguous input.
func ReferenceAt(raw string, line, column int) Reference {
	if line < 1 || column < 1 {
		return Reference{}
	}
	d := indexYAML(raw)
	p, ok := d.at(line, column)
	if !ok {
		return Reference{}
	}
	if _, unique := d.resolve(p.ref); !unique {
		return Reference{}
	}
	return p.ref
}

// LocateReference follows an unchanged, uniquely identifiable setting after
// reordering. A false result leaves the caret unchanged for historical review.
func (m *Model) LocateReference(ref Reference) bool {
	if ref.id == 0 || m.state.Composing() {
		return false
	}
	idx := m.index.Peek()
	if idx.doc == nil || idx.version != m.state.Buffer.Version() {
		// A collapsed sidebar may receive a link before the first mount.
		// Leave large documents to the background indexer.
		if m.state.Buffer.Len() > inlineIndexLimit {
			return false
		}
		idx = indexed{m.state.Buffer.Version(), indexYAML(m.state.Buffer.String())}
		m.index.Set(idx)
	}
	p, ok := idx.doc.resolve(ref)
	if ok {
		m.goToPoint(p)
	}
	return ok
}

func (m *Model) goToPoint(p point) {
	line := m.state.Buffer.Line(p.line - 1)
	col := 0
	for i := 1; i < p.column && col < len(line); i++ {
		_, width := utf8.DecodeRuneInString(line[col:])
		col += width
	}
	m.goTo(p.line, col)
}

const inlineIndexLimit = 32 << 10

// observe runs only while a view is mounted. The editor exposes a tracked
// Version, so moving the caret or repainting does not reparse the document.
func (m *Model) observe() {
	c := ui.Current()
	type source struct {
		version   uint64
		composing bool
		current   string
	}
	ui.Watch(func() source {
		s := source{version: m.state.Version(), composing: m.state.Composing()}
		if m.opts.Current != nil {
			s.current = m.opts.Current()
		}
		return s
	}, func(s, _ source) {
		if s.composing {
			return
		}
		if m.opts.Current != nil {
			m.syncBase(s.current)
		}
		snapshot := m.state.Buffer.Snapshot()
		if old := m.index.Peek(); old.version == snapshot.Version() && old.doc != nil {
			return
		}
		if snapshot.Len() <= inlineIndexLimit {
			m.index.Set(indexed{snapshot.Version(), indexYAML(snapshot.String())})
			return
		}
		// Coalesce bursts of typing. Workers read only immutable snapshots.
		ctx, cancel := context.WithCancel(context.Background())
		ui.OnCleanup(cancel)
		ui.OnCleanup(c.After(75*time.Millisecond, func() {
			go func() {
				d := indexYAML(snapshot.String())
				if ctx.Err() == nil {
					c.Post(func() {
						if ctx.Err() == nil && m.state.Buffer.Version() == snapshot.Version() {
							m.index.Set(indexed{snapshot.Version(), d})
						}
					})
				}
			}()
		}))
	})
}

func (m *Model) outline() *outline {
	idx := m.index.Get()
	if idx.version != m.state.Version() || m.state.Composing() {
		return nil
	}
	return idx.doc
}
