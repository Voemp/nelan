package mobile

import (
	"testing"
	"time"

	"nelan/internal/traffic"
)

type recordingPeer struct {
	peerController
	paused bool
	count  int
}

func (*recordingPeer) Remote() bool  { return true }
func (p *recordingPeer) Background() { p.paused = true }
func (p *recordingPeer) Foreground() { p.paused = false; p.count++ }

func TestPeerResumeRequiresObservationFromCurrentForeground(t *testing.T) {
	m, f, _ := phone(t, "android")
	a := newApp(m, t.TempDir(), documents{})
	p := new(recordingPeer)
	a.mesh = p
	a.background()
	ctx := t.Context()
	if a.observe(ctx) || !p.paused {
		t.Fatal("queried or resumed while suspended")
	}
	a.foreground()
	m.mu.Lock()
	skipped := !a.observe(ctx)
	m.mu.Unlock()
	if !skipped || !p.paused || p.count != 0 {
		t.Fatal("authorization in progress was mistaken for a valid observation")
	}
	entered, release := make(chan struct{}), make(chan struct{})
	f.hook = func(q request) { close(entered); <-release }
	result := make(chan bool, 1)
	go func() { result <- a.observe(ctx) }()
	<-entered
	a.background()
	a.foreground()
	close(release)
	if <-result || !p.paused || p.count != 0 {
		t.Fatal("stale reply resumed the peer")
	}
	f.hook = nil
	f.lose = "snapshot"
	if !a.observe(ctx) || !p.paused || p.count != 0 {
		t.Fatal("missed snapshot resumed the peer")
	}
	f.lose = ""
	f.state.CleanupPending = true
	if !a.observe(ctx) || !p.paused || p.count != 0 {
		t.Fatal("unresolved cleanup resumed the peer")
	}
	f.state.CleanupPending = false
	if !a.observe(ctx) || p.paused || p.count != 1 {
		t.Fatal("fresh idle observation did not allow revalidation")
	}
	f.lose = "snapshot"
	if !a.observe(ctx) || !p.paused {
		t.Fatal("lost service visibility left the peer active")
	}
}

func TestMissedPollWithdrawsLiveEvidenceWithoutInventingStreamEnd(t *testing.T) {
	m, f, _ := phone(t, "android")
	ctx := t.Context()
	p := review(t, m, sampleYAML)
	if err := m.commit(ctx, p, connect, scope{Mode: "vpn"}); err != nil {
		t.Fatal(err)
	}
	start := time.Now().Add(-time.Minute)
	f.state.Connections = []connection{
		{ID: "kept", Start: start, Revision: p.Next.Version, Host: "app.test", DestinationPort: 443},
		{ID: "ended", Start: start, Revision: p.Next.Version, Host: "other.test", DestinationPort: 443},
	}
	if err := m.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	f.state.Connections = f.state.Connections[:1]
	if err := m.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	live := m.snapshot()
	f.lose = "snapshot"
	if err := m.refresh(ctx); err == nil {
		t.Fatal("missing response accepted")
	}
	s := m.snapshot()
	if s.Known || len(s.Choices)+len(s.Hits) != 0 || len(s.Records) != 1 || s.Records[0].CoreID != "ended" || s.Records[0].State != traffic.Ended {
		t.Fatal("stale observations exposed as current or history lost")
	}
	if len(live.Records) != 2 || len(live.Choices) != 1 || live.Hits[9] != 7 {
		t.Fatal("modified published state")
	}
	f.lose = ""
	if err := m.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	s = m.snapshot()
	if len(s.Records) != 2 || s.Choices["线路"] != "DIRECT" || s.Hits[9] != 7 {
		t.Fatal("failed to reconcile active records after a gap")
	}
	for _, r := range s.Records {
		if r.CoreID == "kept" && (r.State != traffic.Active || !r.Ended.IsZero()) {
			t.Fatal("a missing sample incorrectly ended the stream")
		}
	}
}
