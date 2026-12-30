package client

import (
	"context"
	"errors"
	"slices"
	"testing"

	"nelan/internal/mihomo"
)

type selectorCore struct {
	*fakeCore
	roster              []string
	kind                string
	ignore, unconfirmed bool
	writes              int
	failNext            bool
}

func (e *selectorCore) Select(ctx context.Context, group, name string) error {
	e.writes++
	e.failNext = e.unconfirmed
	if e.ignore {
		return nil
	}
	return e.fakeCore.Select(ctx, group, name)
}

func (e *selectorCore) Snapshot(ctx context.Context) (mihomo.Snapshot, error) {
	if e.failNext {
		e.failNext = false
		return mihomo.Snapshot{}, mihomo.ErrController
	}
	s, err := e.fakeCore.Snapshot(ctx)
	g := s.Proxies["Test"]
	g.Type, g.All = e.kind, slices.Clone(e.roster)
	s.Proxies["Test"] = g
	return s, err
}

func selectorFixture(t *testing.T) (*Manager, *selectorCore, SelectionRequest) {
	t.Helper()
	m, f, _, _, raw := setup(t)
	core := &selectorCore{fakeCore: f, roster: []string{"DIRECT", "REJECT"}, kind: "Selector"}
	m.core = core
	if err := apply(t, m, raw); err != nil {
		t.Fatal(err)
	}
	return m, core, SelectionRequest{Version: m.doc.Version, Group: "Test", Previous: "DIRECT", Next: "REJECT", Members: slices.Clone(core.roster), Reason: "自动选择 · 实测"}
}

func TestSelectionRechecksApprovalAndObservesResult(t *testing.T) {
	for _, stage := range []string{"order", "changed", "missing", "group", "canceled", "ignored", "no-confirmation"} {
		t.Run(stage, func(t *testing.T) {
			m, core, r := selectorFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			writes := 0
			switch stage {
			case "order":
				slices.Reverse(core.roster)
			case "changed":
				core.name = r.Next
			case "missing":
				core.roster = core.roster[:1]
			case "group":
				core.kind = "Fallback"
			case "canceled":
				cancel()
			case "ignored":
				core.ignore, writes = true, 1
			case "no-confirmation":
				core.unconfirmed, writes = true, 1
			}
			if err := m.SelectFrom(ctx, r); err == nil || core.writes != writes || m.State().Change.Revision != 0 {
				t.Fatal("unverified choice", err, core.writes, m.State().Change)
			}
			if err := m.Poll(t.Context()); err != nil {
				t.Fatal(err)
			}
			for _, observed := range m.State().Selections {
				if observed.Reason == r.Reason {
					t.Fatal("late change attributed to failed selection")
				}
			}
		})
	}
}

func TestSelectionUndoUsesOneConfirmedTransition(t *testing.T) {
	for _, stage := range []string{"ok", "order", "group", "changed-back", "ignored", "no-confirmation"} {
		t.Run(stage, func(t *testing.T) {
			m, core, r := selectorFixture(t)
			ctx := t.Context()
			if err := m.SelectFrom(ctx, r); err != nil {
				t.Fatal(err)
			}
			s := m.State()
			if len(s.Selections) != 1 || s.Selections[0].Reason != r.Reason || s.Change.Revision == 0 {
				t.Fatal(s.Selections, s.Change)
			}
			writes := 1
			switch stage {
			case "ok":
				writes++
			case "order":
				slices.Reverse(core.roster)
			case "group":
				core.kind = "URLTest"
			case "changed-back":
				core.name = r.Previous
				if err := m.Poll(ctx); err != nil {
					t.Fatal(err)
				}
				core.name = r.Next
				if err := m.Poll(ctx); err != nil {
					t.Fatal(err)
				}
			case "ignored":
				core.ignore = true
				writes++
			case "no-confirmation":
				core.unconfirmed = true
				writes++
			}
			_, err := m.Undo(ctx, s.Change.Revision, nil)
			if (err == nil) != (stage == "ok") || core.writes != writes || m.State().Change.Revision != 0 {
				t.Fatal("unexpected undo", err, core.writes, m.State().Change)
			}
			if _, err := m.Undo(ctx, s.Change.Revision, nil); !errors.Is(err, ErrUndo) || core.writes != writes {
				t.Fatal("duplicate undo", err)
			}
			if err := m.Poll(ctx); err != nil {
				t.Fatal(err)
			}
			rows := m.State().Selections
			if stage == "ok" {
				if len(rows) != 2 || rows[1].Reason != "撤销切换" || rows[1].Next != r.Previous {
					t.Fatal(rows)
				}
			} else {
				for _, row := range rows[1:] {
					if row.Reason == "撤销切换" || row.Reason == r.Reason {
						t.Fatal("misattributed delayed transition", rows)
					}
				}
			}
		})
	}
}
