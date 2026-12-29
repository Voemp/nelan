package device

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nelan/internal/mihomo"
)

func waitEvidence(t *testing.T, service *Service, want func(Snapshot) bool) Snapshot {
	t.Helper()
	events, stop := service.Subscribe()
	defer stop()
	timer := time.NewTimer(4 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-events:
			if st := service.Snapshot(); want(st) {
				return st
			}
		case <-timer.C:
			t.Fatalf("missing stream evidence: %+v", service.Snapshot())
		}
	}
}

func TestRealMihomoEndToEndSessionEvidence(t *testing.T) {
	opts, target := localCore(t)
	n := newLoopNet()
	a := n.start(t, "A", opts)
	b := n.start(t, "B", Options{})
	c := n.start(t, "C", Options{})
	must(t, a.SetSharing(true))
	for _, terminal := range []*Service{b, c} {
		must(t, a.SetPermissions(terminal.Snapshot().Self.ID, Permissions{Exit: true, Diagnostics: true}))
		must(t, terminal.UseRemote(t.Context(), "A", acceptSwitch))
	}
	// Arrive through B's own real SOCKS5 listener, then pass through A's
	// separate real Mihomo SOCKS5 listener, against a temporary local echo.
	inbound, err := b.ListenSOCKS("127.0.0.1:0")
	must(t, err)
	defer inbound.Close()
	first, err := socksDialer(t, inbound.Addr().String())(t.Context(), "tcp", target)
	must(t, err)
	defer first.Close()
	second, err := c.DialContext(t.Context(), "tcp", target)
	must(t, err)
	defer second.Close()
	transferred(t, first)
	transferred(t, second)
	transferred(t, second)
	aState := waitEvidence(t, a, func(st Snapshot) bool {
		return len(st.Hosted) == 2 && st.Hosted[0].Matched && st.Hosted[1].Matched
	})
	firstRow, secondRow := aState.Hosted[1], aState.Hosted[0]
	if firstRow.TerminalID != "B" || secondRow.TerminalID != "C" || firstRow.HostID != "A" ||
		firstRow.SessionID == secondRow.SessionID || firstRow.Details.TrackerID == secondRow.Details.TrackerID ||
		firstRow.Details.SourcePort == secondRow.Details.SourcePort || firstRow.Details.InboundPort != secondRow.Details.InboundPort ||
		firstRow.TerminalBytes != 0 || secondRow.TerminalBytes != 0 {
		t.Fatalf("mixed two simultaneous requests: %+v", aState.Hosted)
	}
	const size = int64(len("bytes travel both ways\x00"))
	for i, terminal := range []*Service{b, c} {
		must(t, terminal.Check(t.Context()))
		st := terminal.Snapshot()
		if len(st.Forwarded) != 1 || len(st.Hosted) != 0 || !st.Exit.Details {
			t.Fatalf("unexpected terminal history: %+v", st)
		}
		got := st.Forwarded[0]
		want := []Evidence{firstRow, secondRow}[i]
		if !got.Verified() || got.Outcome != HostDirect || got.HostID != "A" || got.TerminalID != st.Self.ID ||
			got.SessionID != want.SessionID || got.Network != "tcp" || got.Target != target ||
			got.Details != want.Details || got.Details.Rule != "Domain" || got.Details.TrackerID == "" ||
			got.HostBytes != int64(i+1)*size || got.TerminalBytes != got.HostBytes || got.AcceptedAt.IsZero() {
			t.Fatalf("wrong peer, rule, or independently observed return: %+v", got)
		}
		// Possession of the other terminal's session ID does not authorize it.
		_, rows, err := terminal.probe(t.Context(), "A", []string{firstRow.SessionID, secondRow.SessionID, rand.Text()})
		must(t, err)
		if len(rows) != 1 || rows[0].SessionID != got.SessionID || rows[0].TerminalBytes != 0 {
			t.Fatalf("cross-peer or self-reported receipt: %+v", rows)
		}
	}
	must(t, first.Close())
	waitEvidence(t, a, func(st Snapshot) bool { return len(st.Hosted) == 2 && st.Hosted[1].Closed })
	must(t, b.Check(t.Context()))
	if rows := b.Snapshot().Forwarded; len(rows) != 1 || !rows[0].Closed || !rows[0].Verified() {
		t.Fatalf("lost the completed stream's proof: %+v", rows)
	}
	must(t, b.ConfirmDirect(t.Context(), acceptSwitch))
	if st := b.Snapshot(); st.Mode != Direct || len(st.Forwarded) != 0 {
		t.Fatal("local direct mode retained remote proof")
	}
}

// capturedPolicy records the endpoints of the actual loopback SOCKS5 sockets
// and injects controller metadata only. The relay and mesh remain real TCP.
type capturedPolicy struct {
	mu   sync.Mutex
	rows []mihomo.Connection
}

func (p *capturedPolicy) options(t *testing.T) Options {
	t.Helper()
	opts := newEcho(t).Options
	dial := loopbackPolicy(t, opts.DialContext)
	opts.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		c, err := dial(ctx, network, address)
		if err != nil {
			return nil, err
		}
		row := tracker(c, address, rand.Text())
		row.Rule, row.RulePayload = "DomainSuffix", "private-credential"
		row.Chains = []string{"user:private-credential@node", "rules: private-credential"}
		row.Metadata.Process = "private-process"
		p.mu.Lock()
		p.rows = append(p.rows, row)
		p.mu.Unlock()
		return c, nil
	}
	opts.MihomoSnapshot = p.snapshot
	return opts
}

func (p *capturedPolicy) snapshot(context.Context) (mihomo.Snapshot, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return mihomo.Snapshot{
		Connections: slices.Clone(p.rows),
		Proxies:     map[string]mihomo.Proxy{"user:private-credential@node": {Type: "Trojan"}},
		Failures:    []mihomo.Failure{{ID: "private-failure"}},
	}, nil
}

func startPair(t *testing.T, opts Options, grant Permissions) (*Service, *Service) {
	t.Helper()
	n := newLoopNet()
	a, b := n.start(t, "A", opts), n.start(t, "B", Options{})
	must(t, a.SetSharing(true))
	must(t, a.SetPermissions("B", grant))
	must(t, b.UseRemote(t.Context(), "A", acceptSwitch))
	return a, b
}

func TestEvidencePrivacyAndIndependentReturn(t *testing.T) {
	var p capturedPolicy
	opts := p.options(t)
	opts.Config = func(context.Context) ([]byte, error) {
		t.Error("evidence requested YAML")
		return nil, ErrUnavailable
	}
	opts.Diagnostics = func(context.Context) ([]byte, error) {
		t.Error("evidence requested unrestricted host diagnostics")
		return nil, ErrUnavailable
	}
	a, b := startPair(t, opts, Permissions{Exit: true, Config: true})
	c, err := b.DialContext(t.Context(), "tcp", "Original.Test.:443")
	must(t, err)
	defer c.Close()
	must(t, c.SetDeadline(time.Now().Add(5*time.Second)))
	const body = "application payload"
	_, err = io.WriteString(c, body)
	must(t, err)
	st := waitEvidence(t, a, func(st Snapshot) bool {
		return len(st.Hosted) == 1 && st.Hosted[0].Matched && st.Hosted[0].HostBytes == int64(len(body))
	})
	id := st.Hosted[0].SessionID
	must(t, b.Check(t.Context()))
	r := b.Snapshot().Forwarded[0]
	if r.Details != (Details{}) || !r.Matched || r.Outcome != HostProxy || r.HostBytes != int64(len(body)) ||
		r.Target != "original.test:443" || r.TerminalBytes != 0 || r.Verified() {
		t.Fatalf("false receipt, exposed details or wrong canonical target: %+v", r)
	}
	data := make([]byte, len(body))
	_, err = io.ReadFull(c, data)
	must(t, err)
	if !b.Snapshot().Forwarded[0].Verified() {
		t.Fatal("terminal read did not complete return evidence")
	}
	must(t, a.SetPermissions("B", Permissions{Exit: true, Diagnostics: true}))
	must(t, b.Check(t.Context()))
	r = b.Snapshot().Forwarded[0]
	if r.Details.Rule != "DomainSuffix" || r.Details.InboundPort == 0 || r.Details.SourcePort == 0 ||
		r.Details.TrackerID != "" || !exitRef.MatchString(r.Details.ExitRef) {
		t.Fatalf("bad diagnostic projection: %+v", r)
	}
	res, err := b.exchange(t.Context(), "A", opInspect, "", id)
	must(t, err)
	if len(res.data) == 0 || bytes.Contains(res.data, []byte("private-")) || bytes.Contains(res.data, []byte("rules:")) ||
		bytes.Contains(res.data, []byte(body)) || bytes.Contains(res.data, []byte("TerminalBytes")) {
		t.Fatalf("sensitive endpoint data crossed the wire: %s", res.data)
	}
	must(t, a.SetPermissions("B", Permissions{Exit: true}))
	must(t, b.Check(t.Context()))
	if got := b.Snapshot().Forwarded[0]; got.Details != (Details{}) || !got.Verified() {
		t.Fatalf("diagnostic revocation did not preserve only the summary: %+v", got)
	}
	transferred(t, c)
	must(t, a.SetPermissions("B", Permissions{Diagnostics: true}))
	expectClosed(t, c)
	if err := b.Check(t.Context()); !errors.Is(err, ErrDenied) {
		t.Fatal("diagnostics alone authorized the exit", err)
	}
	if st := b.Snapshot(); !st.Blocked || len(st.Forwarded) != 0 || len(a.Snapshot().Hosted) != 0 {
		t.Fatalf("revocation kept stale evidence or released capture: %+v", st)
	}
	if _, err := b.DialContext(t.Context(), "tcp", "original.test:443"); !errors.Is(err, ErrBlocked) {
		t.Fatal("release after revocation", err)
	}
	must(t, a.SetPermissions("B", Permissions{Exit: true, Diagnostics: true}))
	_, rows, err := b.probe(t.Context(), "A", []string{id})
	must(t, err)
	if len(rows) != 0 {
		t.Fatal("restored access resurrected a revoked session")
	}
	for _, svc := range []*Service{a, b} {
		if _, err := os.Stat(filepath.Join(svc.opts.Dir, "config.json")); !os.IsNotExist(err) {
			t.Fatal("device state entered ordinary configuration")
		}
	}
}

func TestNoMihomoMatchForProtectedOrMissingObservations(t *testing.T) {
	var p capturedPolicy
	opts := p.options(t)
	var calls atomic.Int32
	opts.MihomoSnapshot = func(context.Context) (mihomo.Snapshot, error) {
		calls.Add(1)
		return mihomo.Snapshot{}, errors.New("not available")
	}
	a, b := startPair(t, opts, Permissions{Exit: true, Secure: true, Diagnostics: true})
	protected, err := b.DialContext(t.Context(), "tcp", "protected.test:443")
	must(t, err)
	defer protected.Close()
	transferred(t, protected)
	must(t, b.Check(t.Context()))
	if got := b.Snapshot().Forwarded[0]; got.Outcome != HostSecure || got.Matched || got.Verified() || calls.Load() != 0 {
		t.Fatalf("protected access treated as Mihomo proof: %+v", got)
	}
	ordinary, err := b.DialContext(t.Context(), "tcp", "public.test:443")
	must(t, err)
	defer ordinary.Close()
	transferred(t, ordinary)
	must(t, a.SetPermissions("B", Permissions{Exit: true, Diagnostics: true}))
	expectClosed(t, protected)
	must(t, b.Check(t.Context()))
	st := b.Snapshot()
	if st.Blocked || len(st.Forwarded) != 1 || len(a.Snapshot().Hosted) != 1 {
		t.Fatalf("secure revocation disturbed ordinary streams: %+v", st)
	}
	if got := st.Forwarded[0]; got.Matched || got.Outcome != Unknown || got.Verified() ||
		got.HostBytes == 0 || got.TerminalBytes == 0 || got.Details != (Details{}) {
		t.Fatalf("return bytes alone became route evidence: %+v", got)
	}
	transferred(t, ordinary)
}

func TestDelayedControllerCannotRebindClosedOrRevokedStreams(t *testing.T) {
	for _, test := range []string{"closed", "revoked"} {
		t.Run(test, func(t *testing.T) {
			var p capturedPolicy
			opts := p.options(t)
			entered, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			opts.MihomoSnapshot = func(ctx context.Context) (mihomo.Snapshot, error) {
				snapshot, err := p.snapshot(ctx)
				once.Do(func() {
					close(entered)
					select {
					case <-release:
					case <-ctx.Done():
					}
				})
				return snapshot, err
			}
			a, b := startPair(t, opts, Permissions{Exit: true, Diagnostics: true})
			c, err := b.DialContext(t.Context(), "tcp", "shared.test:443")
			must(t, err)
			defer c.Close()
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				t.Fatal("no initial observation")
			}
			transferred(t, c) // a slow controller must not stall forwarding
			first := b.Snapshot().Forwarded[0].SessionID
			if test == "closed" {
				must(t, c.Close())
				waitEvidence(t, a, func(st Snapshot) bool { return len(st.Hosted) == 1 && st.Hosted[0].Closed })
			} else {
				must(t, a.SetPermissions("B", Permissions{}))
				expectClosed(t, c)
				must(t, a.SetPermissions("B", Permissions{Exit: true, Diagnostics: true}))
			}
			must(t, b.Check(t.Context()))
			next, err := b.DialContext(t.Context(), "tcp", "shared.test:443")
			must(t, err)
			defer next.Close()
			transferred(t, next)
			close(release)
			st := waitEvidence(t, a, func(st Snapshot) bool { return len(st.Hosted) > 0 && st.Hosted[0].Matched })
			if st.Hosted[0].SessionID == first {
				t.Fatal("reused session ID")
			}
			must(t, b.Check(t.Context()))
			for _, r := range b.Snapshot().Forwarded {
				if r.SessionID == first && (test == "revoked" || r.Matched || r.Outcome != Unknown || r.Details != (Details{})) {
					t.Fatalf("late result resurrected stale evidence: %+v", r)
				}
			}
		})
	}
}

func TestEvidenceBindingRejectsForeignOrAmbiguousReports(t *testing.T) {
	id := rand.Text()
	request := Evidence{SessionID: id, HostID: "A", TerminalID: "B", Target: "one.test:443", Network: "tcp"}
	reply := request
	reply.Outcome, reply.Matched, reply.HostBytes = HostDirect, true, 42
	for name, change := range map[string]func(*Evidence){
		"other session":  func(e *Evidence) { e.SessionID = rand.Text() },
		"other host":     func(e *Evidence) { e.HostID = "C" },
		"other terminal": func(e *Evidence) { e.TerminalID = "C" },
		"other target":   func(e *Evidence) { e.Target = "two.test:443" },
		"other network":  func(e *Evidence) { e.Network = "udp" },
		"protected":      func(e *Evidence) { e.Outcome = HostSecure },
		"unknown result": func(e *Evidence) { e.Outcome = "private result" },
		"negative bytes": func(e *Evidence) { e.HostBytes = -1 },
		"ambiguous":      func(*Evidence) {},
	} {
		t.Run(name, func(t *testing.T) {
			s := &Service{state: Snapshot{Self: Node{ID: "B"}, Exit: Exit{Node: Node{ID: "A"}, Sessions: true, Details: true}},
				forwarded: []*record{{Evidence: request}}}
			bad := reply
			change(&bad)
			rows := []Evidence{bad}
			if name == "ambiguous" {
				rows = append(rows, reply)
			}
			s.mergeLocked([]string{id}, rows)
			if len(s.forwarded) != 0 {
				t.Fatalf("retained a report that did not match this stream: %+v", s.forwarded[0])
			}
		})
	}
}

func TestBoundedSessionHistoryAndDetachedSnapshots(t *testing.T) {
	var s Service
	for range recentLimit + 1 {
		s.forwarded = remember(s.forwarded, &record{Evidence: Evidence{SessionID: rand.Text()}})
	}
	st := s.Snapshot()
	if len(st.Forwarded) != recentLimit {
		t.Fatal("unbounded session history")
	}
	latest := st.Forwarded[0].SessionID
	st.Forwarded[0].SessionID = "changed"
	if s.Snapshot().Forwarded[0].SessionID != latest {
		t.Fatal("snapshot aliases service records")
	}
	var buf bytes.Buffer
	must(t, writeFrame(&buf, request{Version: protocolVersion, Op: opInspect, Sessions: s.sessionIDsLocked()}))
}

func TestLegacyConnectKeepsRawTCPAndNeedsNoSessionFields(t *testing.T) {
	a, b := startPair(t, newEcho(t).Options, Permissions{Exit: true, Diagnostics: true})
	status, err := b.exchange(t.Context(), "A", opStatus, "")
	must(t, err)
	if !status.Ready || status.Details || status.Size != 0 || status.SessionID != "" || status.Secure {
		t.Fatal("legacy probe received session fields")
	}
	legacy, err := b.exchange(t.Context(), "A", opConnect, "legacy.test:443")
	must(t, err)
	defer legacy.conn.Close()
	transferred(t, legacy.conn)
	if legacy.SessionID != "" || len(a.Snapshot().Hosted) != 0 {
		t.Fatal("legacy CONNECT was reported as an identified session")
	}
}

func TestSessionExportRechecksAccessWhenReadinessReturns(t *testing.T) {
	var p capturedPolicy
	opts := p.options(t)
	var hold atomic.Bool
	entered, resume := make(chan struct{}, 1), make(chan struct{})
	opts.Ready = func(ctx context.Context) bool {
		if hold.Load() {
			signal(entered)
			select {
			case <-ctx.Done():
				return false
			case <-resume:
			}
		}
		return true
	}
	a, b := startPair(t, opts, Permissions{Exit: true, Diagnostics: true})
	c, err := b.DialContext(t.Context(), "tcp", "one.test:443")
	must(t, err)
	defer c.Close()
	transferred(t, c)
	st := waitEvidence(t, a, func(st Snapshot) bool { return len(st.Hosted) != 0 && st.Hosted[0].Matched })
	hold.Store(true)
	out := make(chan response, 1)
	go func() {
		res, _ := b.exchange(t.Context(), "A", opInspect, "", st.Hosted[0].SessionID)
		out <- res
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("export did not check the live service")
	}
	must(t, a.SetPermissions("B", Permissions{Exit: true}))
	hold.Store(false)
	close(resume)
	res := <-out
	if !res.Ready || res.Details || len(res.data) == 0 || bytes.Contains(res.data, []byte("DomainSuffix")) ||
		bytes.Contains(res.data, []byte("SourcePort")) {
		t.Fatalf("export crossed a revoked diagnostic grant: %s", res.data)
	}
}

func TestAutomaticRefreshAndScopedExitLabels(t *testing.T) {
	var p capturedPolicy
	n := newLoopNet()
	a := n.start(t, "A", p.options(t))
	must(t, a.SetSharing(true))
	b, c := n.start(t, "B", Options{}), n.start(t, "C", Options{})
	for _, terminal := range []*Service{b, c} {
		must(t, a.SetPermissions(terminal.Snapshot().Self.ID, Permissions{Exit: true, Diagnostics: true}))
		must(t, terminal.UseRemote(t.Context(), "A", acceptSwitch))
	}
	for _, terminal := range []*Service{b, b, c} {
		conn, err := terminal.DialContext(t.Context(), "tcp", "same.test:443")
		must(t, err)
		defer conn.Close()
		transferred(t, conn)
	}
	// Nothing on B or C explicitly requests a refresh after the dials.
	bRows := waitEvidence(t, b, func(st Snapshot) bool {
		return len(st.Forwarded) == 2 && st.Forwarded[0].Verified() && st.Forwarded[1].Verified()
	}).Forwarded
	cRows := waitEvidence(t, c, func(st Snapshot) bool {
		return len(st.Forwarded) == 1 && st.Forwarded[0].Verified()
	}).Forwarded
	ref := bRows[0].Details.ExitRef
	if !exitRef.MatchString(ref) || ref != bRows[1].Details.ExitRef || ref == cRows[0].Details.ExitRef ||
		ref == a.live.proxyRef("A", "B", "different proxy") {
		t.Fatal("proxy leaf labels did not respect the authenticated device boundary")
	}
	must(t, a.SetEnabled(false))
	must(t, a.SetEnabled(true))
	must(t, a.Check(t.Context()))
	if ref == a.live.proxyRef("A", "B", "user:private-credential@node") {
		t.Fatal("a proxy label survived the host's mesh lifetime")
	}
}

func TestRealMihomoShortSessionKeepsIndependentBytes(t *testing.T) {
	opts, target := localCore(t)
	a, b := startPair(t, opts, Permissions{Exit: true, Diagnostics: true})
	long, err := b.DialContext(t.Context(), "tcp", target)
	must(t, err)
	defer long.Close()
	transferred(t, long)
	held := waitEvidence(t, a, func(st Snapshot) bool {
		return len(st.Hosted) == 1 && st.Hosted[0].Matched
	}).Hosted[0]
	short, err := b.DialContext(t.Context(), "tcp", target)
	must(t, err)
	transferred(t, short)
	must(t, short.Close())
	rows := waitEvidence(t, b, func(st Snapshot) bool {
		return len(st.Forwarded) == 2 && st.Forwarded[0].Closed && st.Forwarded[0].HostBytes > 0
	}).Forwarded
	got := rows[0]
	if got.SessionID == held.SessionID || got.Details.TrackerID == held.Details.TrackerID ||
		got.TerminalBytes != got.HostBytes || got.HostBytes != int64(len("bytes travel both ways\x00")) {
		t.Fatalf("short stream inherited its longer neighbour's proof: %+v", got)
	}
	// A live snapshot may legitimately miss a very short tracker.
	if got.Matched {
		if !got.Verified() || got.Details.TrackerID == "" || got.Details.Rule != "Domain" {
			t.Fatalf("incomplete short stream match: %+v", got)
		}
	} else if got.Verified() || got.Outcome != Unknown || got.Details != (Details{}) {
		t.Fatalf("claimed a route with no tracker: %+v", got)
	}
}

func TestRealMihomoReturnsOnlyTheProxyOutcomeAndAlias(t *testing.T) {
	opts, target := coreWithExit(t, true)
	_, b := startPair(t, opts, Permissions{Exit: true, Diagnostics: true})
	conn, err := b.DialContext(t.Context(), "tcp", target)
	must(t, err)
	defer conn.Close()
	transferred(t, conn)
	got := waitEvidence(t, b, func(st Snapshot) bool {
		return len(st.Forwarded) == 1 && st.Forwarded[0].Matched
	}).Forwarded[0]
	if !got.Verified() || got.Outcome != HostProxy || !exitRef.MatchString(got.Details.ExitRef) || got.Details.Rule != "Domain" {
		t.Fatalf("did not identify the actual SOCKS5 proxy exit: %+v", got)
	}
	res, err := b.exchange(t.Context(), "A", opInspect, "", got.SessionID)
	must(t, err)
	if !bytes.Contains(res.data, []byte(got.Details.ExitRef)) || bytes.Contains(res.data, []byte("private-")) {
		t.Fatalf("leaked a raw chain name or lost the scoped alias: %s", res.data)
	}
}
