//go:build linux && !android

package tunguard

import (
	"errors"
	"net/netip"
	"slices"
	"testing"

	"golang.org/x/sys/unix"

	"nelan/internal/platform/ruleowner"
)

func TestPolicyWatchRejectsReplacement(t *testing.T) {
	own := testRule(t, ruleowner.Protocol(), unix.FR_ACT_TO_TBL, 0, nil)
	other := testRule(t, unix.RTPROT_BOOT, unix.FR_ACT_TO_TBL, 0, nil)
	w := &policyWatch{fd: -1, pending: map[Rule][]byte{own.Rule: nil}}
	if err := w.observe(unix.RTM_NEWRULE, other.body); err != nil || w.pending[own.Rule] != nil {
		t.Fatal("foreign notification counted", err)
	}
	if err := w.observe(unix.RTM_NEWRULE, own.body); err != nil || !slices.Equal(w.pending[own.Rule], own.body) {
		t.Fatal("missed matching kernel event", err)
	}
	for _, action := range []uint16{unix.RTM_DELRULE, unix.RTM_NEWRULE, unix.NLMSG_OVERRUN} {
		if err := w.observe(action, own.body); err == nil {
			t.Fatal("accepted replacement or lost events", action)
		}
	}
	w.pending = map[Rule][]byte{other.Rule: nil}
	if err := w.observe(unix.RTM_NEWRULE, other.body); !errors.Is(err, ErrConflict) {
		t.Fatal("accepted another protocol", err)
	}
	if err := w.drain(); err == nil {
		t.Fatal("forgot lost continuity")
	}
}

func TestPolicyWatchRequiresIntactGroupAndOriginalNetwork(t *testing.T) {
	s := original("linux")
	p, err := mustPlan(t, "tun: {enable: true}").resolve(s)
	if err != nil {
		t.Fatal(err)
	}
	one := testRule(t, ruleowner.Protocol(), unix.FR_ACT_TO_TBL, 0, nil)
	two := testRule(t, ruleowner.Protocol(), unix.FR_ACT_NOP, 0, nil)
	s.Rules = append(s.Rules, one.Rule, two.Rule)
	j := record{Plan: p, Before: []Route{s.Routes[0]}, Observed: &Evidence{Device: p.Device, Index: 33, Rules: []Rule{one.Rule, two.Rule}}}
	w := &policyWatch{fd: -1, pending: map[Rule][]byte{one.Rule: one.body, two.Rule: two.body}}
	if err := w.check(j, s); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*Snapshot){
		"reused index":    func(s *Snapshot) { s.Interfaces[1].Index = 33 },
		"reused name":     func(s *Snapshot) { s.Interfaces[1].Name = p.Device },
		"missing":         func(s *Snapshot) { s.Rules = s.Rules[:len(s.Rules)-1] },
		"duplicate":       func(s *Snapshot) { s.Rules = append(s.Rules, one.Rule) },
		"changed":         func(s *Snapshot) { s.Rules[len(s.Rules)-1].Signature = "different" },
		"new jump":        func(s *Snapshot) { s.Rules = append(s.Rules, Rule{Priority: 12, Goto: p.IPRoute2RuleIndex}) },
		"new gateway":     func(s *Snapshot) { s.Routes[0].Gateway = netip.MustParseAddr("192.0.2.3") },
		"occupied table":  func(s *Snapshot) { s.Routes[1].Table = p.IPRoute2TableIndex },
		"lost permission": func(s *Snapshot) { s.CanConfigure = false },
	} {
		t.Run(name, func(t *testing.T) {
			test := s
			test.Routes = slices.Clone(s.Routes)
			test.Interfaces = slices.Clone(s.Interfaces)
			test.Rules = slices.Clone(s.Rules)
			mutate(&test)
			if err := w.check(j, test); err == nil {
				t.Fatal("accepted ambiguous cleanup")
			}
		})
	}
	delete(w.pending, two.Rule)
	s.Rules = s.Rules[:len(s.Rules)-1]
	if err := w.check(j, s); err != nil {
		t.Fatal("rejected acknowledged partial progress", err)
	}
}
