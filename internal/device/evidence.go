package device

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"regexp"
	"slices"
	"strconv"
	"sync/atomic"
	"time"

	"nelan/internal/mihomo"
)

// Evidence is scoped to one accepted TCP stream. The host counts bytes read
// from its upstream socket. Only the terminal can confirm a read from the
// tunnel. Neither observation proves delivery to an application or a
// particular route through the public Internet.
type Evidence struct {
	SessionID, HostID, TerminalID string
	Network, Target               string
	AcceptedAt                    time.Time
	Matched                       bool // an actual Mihomo rule, never a prediction
	Outcome                       Outcome
	HostBytes                     int64
	TerminalBytes                 int64   `json:"-"`
	Closed                        bool    `json:"-"`
	Details                       Details `json:",omitzero"`
}

// Outcome describes the host's exit only. Local direct access is a mode
// selected explicitly on B, never inferred from a remote stream.
type Outcome string

const (
	Unknown    Outcome = ""
	HostDirect Outcome = "direct"
	HostProxy  Outcome = "proxy"
	HostReject Outcome = "reject"
	HostSecure Outcome = "secure"
)

// Details is the entire diagnostic projection sent to a terminal. No raw
// rule payload, chain names, process data, logs or configuration cross over.
type Details struct {
	Rule, TrackerID         string
	ExitRef                 string `json:",omitempty"` // per-peer alias of the actual proxy leaf
	SourcePort, InboundPort uint16
}

// Verified reports a rule decision and actual return data on both devices.
func (e Evidence) Verified() bool {
	return e.SessionID != "" && e.HostID != "" && e.TerminalID != "" && e.HostID != e.TerminalID &&
		e.Network == "tcp" && e.Target != "" && e.Matched && (e.Outcome == HostDirect || e.Outcome == HostProxy) &&
		e.HostBytes > 0 && e.TerminalBytes > 0
}

const recentLimit = 32

var (
	sessionID   = regexp.MustCompile(`^[A-Z2-7]{26,40}$`)
	trackerUUID = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)
	exitRef     = regexp.MustCompile(`^[0-9a-f]{16}$`)
)

// A record is owned by exactly one side of a stream. Its metadata is guarded
// by Service.mu. Relay traffic only needs an atomic increment after first read.
type record struct {
	Evidence
	tracker string // local only, pin the first unique match even when details are hidden
	read    atomic.Int64
}

func remember(rows []*record, r *record) []*record {
	if len(rows) == recentLimit {
		rows = rows[:recentLimit-1]
	}
	return slices.Insert(rows, 0, r)
}

func records(rows []*record, host bool) []Evidence {
	var out []Evidence
	for _, r := range rows {
		e := r.Evidence
		if host {
			e.HostBytes = r.read.Load()
		} else {
			e.TerminalBytes = r.read.Load()
		}
		out = append(out, e)
	}
	return out
}

// A status probe with no session IDs is deliberately metadata-free. IDs are
// selectors, never credentials. Both authenticated identities and today's
// grant must still match the stream accepted on this host.
func (s *Service) projectLocked(f *flow, ids []string, secure, details bool) []Evidence {
	var rows []Evidence
	for _, r := range s.hosted {
		if r.TerminalID != f.peer || r.HostID != f.owner || !slices.Contains(ids, r.SessionID) ||
			r.Outcome == HostSecure && !secure {
			continue
		}
		e := r.Evidence
		e.HostBytes = r.read.Load()
		if !details {
			e.Details = Details{}
		}
		rows = append(rows, e)
		f.op, f.details = opInspect, details
		f.secure = f.secure || e.Outcome == HostSecure
	}
	return rows
}

func (s *Service) sessionIDsLocked() []string {
	var ids []string
	for _, r := range s.forwarded {
		ids = append(ids, r.SessionID)
	}
	return ids
}

// Only attach reports to streams this terminal opened in the current
// lifetime. Never merge a stream created while the probe was running.
func (s *Service) mergeLocked(ids []string, rows []Evidence) {
	exit := s.state.Exit
	s.forwarded = slices.DeleteFunc(s.forwarded, func(r *record) bool {
		if r.HostID != exit.ID || r.TerminalID != s.state.Self.ID || !exit.Sessions ||
			r.Outcome == HostSecure && !exit.SecureReady {
			return true
		}
		if !exit.Details {
			r.Details = Details{}
		}
		if !slices.Contains(ids, r.SessionID) {
			return false
		}
		var match *Evidence
		for i := range rows {
			if rows[i].SessionID == r.SessionID {
				if match != nil {
					return true
				}
				match = &rows[i]
			}
		}
		if match == nil || match.HostID != r.HostID || match.TerminalID != r.TerminalID || match.Target != r.Target ||
			match.Network != r.Network || (match.Outcome == HostSecure) != (r.Outcome == HostSecure) || match.HostBytes < 0 {
			return true
		}
		switch match.Outcome {
		case Unknown, HostDirect, HostProxy, HostReject, HostSecure:
		default:
			return true
		}
		d := match.Details
		if !exit.Details || ruleKind(d.Rule) != d.Rule || d.TrackerID != "" && !trackerUUID.MatchString(d.TrackerID) ||
			d.ExitRef != "" && (match.Outcome != HostProxy || !exitRef.MatchString(d.ExitRef)) {
			d = Details{}
		}
		r.Outcome, r.Matched, r.HostBytes = match.Outcome, match.Matched, match.HostBytes
		r.AcceptedAt, r.Details = match.AcceptedAt, d
		return false
	})
}

func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (s *Service) count(live *session, r *record, host bool, n int) {
	if n <= 0 || r.read.Add(int64(n)) != int64(n) {
		return
	}
	if host {
		signal(live.sample)
	} else {
		signal(live.refresh)
	}
	s.mu.Lock()
	s.changedLocked()
	s.mu.Unlock()
}

func (s *Service) acceptLocked(f *flow, address string, target net.Conn) {
	e := Evidence{SessionID: rand.Text(), HostID: f.owner, TerminalID: f.peer,
		Network: "tcp", Target: address, AcceptedAt: time.Now().UTC()}
	if f.secure {
		e.Outcome = HostSecure
	}
	f.record, f.target = &record{Evidence: e}, target
	s.hosted = remember(s.hosted, f.record)
}

// The sampler takes one fresh snapshot for all pending relays. A candidate
// must be live before the read and still be the same authorized stream when
// the result arrives. Never try to rebind a closed or already bound socket.
func (s *Service) observe(live *session) {
	for {
		select {
		case <-live.ctx.Done():
			return
		case <-live.sample:
		}
		s.mu.Lock()
		var pending []*flow
		for f := range s.flows {
			if f.connected && !f.secure && f.record != nil && !f.record.Closed &&
				f.record.tracker == "" && slices.Contains(s.hosted, f.record) {
				pending = append(pending, f)
			}
		}
		s.mu.Unlock()
		if len(pending) == 0 {
			continue
		}
		ctx, cancel := context.WithTimeout(live.ctx, 2*time.Second)
		snapshot, err := s.opts.MihomoSnapshot(ctx)
		ok := err == nil && ctx.Err() == nil
		cancel()
		if !ok {
			continue
		}
		for _, f := range pending {
			c, ok := matchSOCKS(snapshot, f.target, f.record.Target)
			if !ok {
				continue
			}
			s.mu.Lock()
			if s.live == live && !f.record.Closed && s.authorizeLocked(f) == nil && slices.Contains(s.hosted, f.record) &&
				!slices.ContainsFunc(s.hosted, func(r *record) bool { return r.tracker == c.ID }) {
				f.record.tracker = c.ID
				f.record.Outcome = exitOutcome(snapshot, c)
				f.record.Details = diagnosticDetails(c)
				if f.record.Outcome == HostProxy {
					f.record.Details.ExitRef = live.proxyRef(f.owner, f.peer, c.Chains[0])
				}
				f.record.Matched = f.record.Details.Rule != ""
				s.changedLocked()
			}
			s.mu.Unlock()
		}
	}
}

// The leaf name may contain credentials. Use a display-only alias so two
// peers cannot correlate their histories, even when they use the same host.
// The random key is discarded with this mesh session.
func (live *session) proxyRef(owner, peer, leaf string) string {
	mac := hmac.New(sha256.New, live.exitKey[:])
	mac.Write([]byte(owner + "\x00" + peer + "\x00" + leaf))
	return hex.EncodeToString(mac.Sum(nil)[:8])
}

func diagnosticDetails(c mihomo.Connection) Details {
	d := Details{}
	if trackerUUID.MatchString(c.ID) {
		d.TrackerID = c.ID
	}
	src, _ := strconv.ParseUint(c.Metadata.SourcePort, 10, 16)
	in, _ := strconv.ParseUint(c.Metadata.InboundPort, 10, 16)
	d.SourcePort, d.InboundPort = uint16(src), uint16(in)
	d.Rule = ruleKind(c.Rule)
	return d
}

func ruleKind(rule string) string {
	switch rule {
	case "Domain", "DomainSuffix", "DomainKeyword", "DomainRegex", "DomainWildcard",
		"GeoSite", "GeoIP", "SrcGeoIP", "IPASN", "SrcIPASN", "IPCIDR", "SrcIPCIDR",
		"IPSuffix", "SrcIPSuffix", "SrcPort", "DstPort", "InPort", "InUser", "InName",
		"InType", "ProcessName", "ProcessPath", "ProcessNameRegex", "ProcessPathRegex",
		"ProcessNameWildcard", "ProcessPathWildcard", "RematchName", "Match", "RuleSet",
		"Network", "DSCP", "Uid", "SubRules", "AND", "OR", "NOT":
		return rule
	}
	return ""
}

func exitOutcome(s mihomo.Snapshot, c mihomo.Connection) Outcome {
	if len(c.Chains) == 0 {
		return Unknown
	}
	// The first entry is the actual leaf. The rest may be selectors whose
	// current choices have changed since the connection was established.
	leaf := c.Chains[0]
	switch leaf {
	case "DIRECT":
		return HostDirect
	case "REJECT", "REJECT-DROP":
		return HostReject
	}
	switch s.Proxies[leaf].Type {
	case "Direct":
		return HostDirect
	case "Reject", "RejectDrop":
		return HostReject
	case "Shadowsocks", "ShadowsocksR", "Snell", "Socks5", "Http", "Vmess", "Vless", "Trojan",
		"Hysteria", "Hysteria2", "WireGuard", "Tuic", "Ssh", "Mieru", "AnyTLS", "Sudoku",
		"Masque", "TrustTunnel", "Naive", "ShadowQuic", "OpenVPN", "Tailscale", "ZeroTier",
		"EasyTier", "GostRelay", "Relay":
		return HostProxy
	default:
		return Unknown
	}
}
