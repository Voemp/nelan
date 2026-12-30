package proxies

import (
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
)

const undoReason = "撤销切换"

// Choice is captured at the time of approval. Rejected must be called on the
// UI thread when the host could not confirm the request, before publishing a
// later observation that might coincidentally match.
type Choice struct {
	Version, Group, From, To, Reason string
	Members                          []string
	UndoRevision                     uint64
	Rejected                         func()
}

// Select has no success return. Associate a request with a later observation
// only while the same document, group, roster and expected transition match.
type switchRequest struct {
	version, group, from, to, reason string
	members                          []string
}

type switchRecord struct {
	at       time.Time
	to, text string
	request  *switchRequest
	revision uint64
}

func (r *switchRequest) matches(c *catalog, expected string) bool {
	g := c.live[r.group]
	return r.version == c.version() && c.selectionProblem(r.group) == "" &&
		g.Now == expected && slices.Equal(r.members, g.All)
}

func (m *Model) stopPendingTimer() {
	if m.cancelPending != nil {
		m.cancelPending()
		m.cancelPending = nil
	}
}

func (m *Model) clearPending() {
	m.stopPendingTimer()
	m.pending.Set(nil)
}

func (m *Model) switchBusy() bool { return m.Busy() || m.pending.Get() != nil }

// This is the only write to the runtime. Keep sensing actual changes after a
// page is unmounted, but never attribute a much later switch to an old click.
func (p *page) requestSwitch(id item, reason string) *switchRequest {
	c := p.data.Peek()
	if p.Select == nil || ui.Untrack(p.switchBusy) || !c.selectable(id) {
		return nil
	}
	g := c.live[id.group]
	r := &switchRequest{version: c.version(), group: id.group, from: g.Now, to: id.name,
		reason: reason, members: slices.Clone(g.All)}
	choice := Choice{Version: r.version, Group: r.group, From: r.from, To: r.to, Reason: r.reason, Members: r.members,
		Rejected: func() {
			if p.pending.Peek() == r {
				p.clearPending()
			}
		},
	}
	if reason == undoReason {
		choice.UndoRevision = p.latest.Peek()[id.group].revision
		if choice.UndoRevision == 0 {
			return nil
		}
	}
	p.pending.Set(r)
	p.cancelPending = ui.Current().After(20*time.Second, p.clearPending)
	p.Select(choice)
	if c.version() == p.data.Peek().version() {
		p.locate(c.reference(id))
	}
	return r
}

func (p *page) undoable(group string) *switchRequest {
	rec := p.latest.Get()[group]
	r := rec.request
	if r == nil || r.reason == undoReason || !r.matches(p.data.Get(), r.to) {
		return nil
	}
	if rec.revision == 0 || p.UndoRevision == nil || rec.revision != p.UndoRevision(group, r.from, r.to) {
		return nil
	}
	return r
}

func (p *page) undoAction(group string, header bool) {
	if group == "" || p.Select == nil {
		return
	}
	ui.DynamicOn(func() *switchRequest { return p.undoable(group) }, func(r *switchRequest) {
		if r == nil {
			return
		}
		label, title := "撤销切换", "撤销切换"
		if header {
			label, title = "撤销"+group+"切换", "撤销"
		}
		small(title, func() {
			if ui.Untrack(func() *switchRequest { return p.undoable(group) }) != r {
				return
			}
			if id, ok := p.data.Peek().find(group, r.from); ok {
				p.requestSwitch(id, undoReason)
			}
		}).Label(label).Disabled(p.switchBusy).Tooltip("恢复 " + group + " 的上一次选择 " + r.from + "，仅影响新连接")
	})
}
