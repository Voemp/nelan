// Package inspector displays mobile traffic evidence and offline rule forecasts.
// It does not own a controller, open connections or apply configurations.
package inspector

import (
	"slices"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"

	"nelan/internal/diagnosis"
	"nelan/internal/policy"
	"nelan/internal/profile"
	"nelan/internal/traffic"
)

// Options supplies immutable snapshots. Getters may read reactive state and
// are only called on the UI thread. Hits and Locate use one-based YAML lines.
// Preview receives a complete candidate and never implies approval.
type Options struct {
	Dir      string
	Current  func() *profile.Document
	Records  func() []traffic.Record
	Choices  func() map[string]string
	Hits     func() map[int]uint64
	Scope    func() string
	Preview  func(source string, raw []byte)
	Locate   func(line int)
	Navigate func(page string)
}

// Model is kept by the host across page changes. Only mount one page at a
// time, in a bounded flex parent. Lists and detail scroll areas are siblings.
type Model struct {
	opts                Options
	selected            *ui.Signal[string]
	connections         connectionState
	manual              *ui.Signal[bool]
	symptom             *ui.Signal[string]
	query               *ui.Signal[policy.Query]
	historyID, expected *ui.Signal[string]
	rules               ruleState
	memory              *ui.Signal[[]policy.Favorite]
	favoriteIO          sync.Mutex
}

func New(o Options) *Model {
	if o.Current == nil {
		o.Current = func() *profile.Document { return nil }
	}
	if o.Records == nil {
		o.Records = func() []traffic.Record { return nil }
	}
	if o.Choices == nil {
		o.Choices = func() map[string]string { return nil }
	}
	if o.Hits == nil {
		o.Hits = func() map[int]uint64 { return nil }
	}
	if o.Scope == nil {
		o.Scope = func() string { return "" }
	}
	return &Model{
		opts: o, selected: ui.NewSignal(""), connections: newConnectionState(),
		manual: ui.NewSignal(false), symptom: ui.NewSignal(diagnosis.Missing),
		query: ui.NewSignal(policy.Query{}), historyID: ui.NewSignal(""), expected: ui.NewSignal(""),
		rules: newRuleState(), memory: ui.NewSignalFunc([]policy.Favorite(nil), slices.Equal[[]policy.Favorite]),
	}
}

func (m *Model) navigate(page string) {
	if m.opts.Navigate != nil {
		m.opts.Navigate(page)
	}
}

// Inspect opens the exact ID, even when it is outside the current filter.
// A discarded ID must not silently select another connection to the same host.
func (m *Model) Inspect(id string) {
	m.selectRecord(id)
	m.navigate("connections")
}

func (m *Model) selectRecord(id string) {
	if id != m.selected.Peek() {
		m.connections.tab.Set("路径")
	}
	m.selected.Set(id)
	m.manual.Set(false)
	m.connections.detail.Set(id != "")
}

func (m *Model) record(id string) traffic.Record {
	if id == "" {
		return traffic.Record{}
	}
	r, _ := (traffic.Snapshot{Records: m.opts.Records()}).Find(id)
	return r
}

func (m *Model) explain(r traffic.Record, expected string) {
	q, err := recordQuery(r)
	if r.ID == "" || err != nil {
		return
	}
	m.useQuery(q, r.ID, strings.TrimSpace(expected))
	m.navigate("rules")
}

func (m *Model) locate(version string, line int) {
	if m.opts.Locate == nil || version == "" || line < 1 {
		return
	}
	if d := ui.Untrack(m.opts.Current); d != nil && d.Version == version {
		m.opts.Locate(line)
	}
}
