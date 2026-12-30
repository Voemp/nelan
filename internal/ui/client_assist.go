package workspace

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"nelan/internal/assist"
	"nelan/internal/client"
	"nelan/internal/diagnosis"
	"nelan/internal/fields"
	"nelan/internal/policy"
	"nelan/internal/profile"
)

// selectedEvidence projects only explicit UI selections into the sharing
// module. assist.Prepare applies a second, independent vocabulary filter and
// fresh aliases. A call can neither start a probe nor read the editor buffer.
func (v *clientView) selectedEvidence() assist.Selection {
	s := v.state.Peek()
	mesh := v.mesh.Peek()
	n := &assist.NetworkStatus{Role: "local", Scope: "off", Kernel: "stopped", KernelVersion: s.Process.Version, ConfigVersion: client.Version(s.Document)}
	switch {
	case s.Terminal && mesh.Sharing:
		n.Role = "both"
	case s.Terminal:
		n.Role = "client"
	case mesh.Sharing:
		n.Role = "exit"
	}
	switch {
	case s.NetworkRecovery != 0 || s.TerminalRecovery != 0:
		n.Scope = "unknown"
	case s.Proxy:
		n.Scope = "system-proxy"
	case s.Tun:
		n.Scope = "tun"
	case v.w.socksEnabled.Peek():
		n.Scope = "socks5"
	}
	if s.Running {
		n.Kernel = "running"
	} else if s.Problem != "" {
		n.Kernel = "error"
	}
	out := assist.Selection{Status: n}
	if s.Document != nil {
		line, col := ui.Untrack(func() int { l, _ := v.editor.Position(); return l }), ui.Untrack(func() int { _, c := v.editor.Position(); return c })
		if ui.Untrack(v.editor.Dirty) {
			line, col = v.field.Peek(), 0
		}
		loc, ok := s.Document.At(line, col)
		if !ok {
			loc, ok = s.Document.At(line, 0)
		}
		if ok {
			key, value := shareableField(s.Document, loc.Path)
			if key != "" {
				info := fields.Explain(key, s.Process.Version)
				f := &assist.Field{Name: key, Value: value, Line: loc.Line, Source: "yaml", KernelVersion: s.Process.Version, ConfigVersion: n.ConfigVersion}
				if info.Known && info.VersionKnown {
					supported := true
					f.Supported = &supported
					f.Default = info.Default
				}
				out.Field = f
			}
		}
	}
	if r := v.review.Peek(); r != nil && r.Before != nil && r.Before.Version == n.ConfigVersion {
		out.Change = projectChange(r)
	}
	record, ok := s.Traffic.Find(v.chosen.Peek())
	if !ok {
		return out
	}
	out.Connection = &record
	report := diagnosis.Analyze(record, ui.Untrack(func() string { return v.expected(record) }))
	codes := report.Codes
	out.Diagnosis = &assist.Diagnosis{Facts: codes.Facts, Hypotheses: codes.Hypotheses, Unknowns: codes.Unknowns, Next: codes.Next}
	route := &assist.Route{CurrentVersion: n.ConfigVersion}
	if index := v.index(record.Version); index != nil {
		if matched, ok := index.Match(record); ok {
			route.HistoricalLine = matched.Line
			route.HistoricalSource = "yaml"
			if i, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(matched.Path, "rules["), "]")); err == nil {
				route.HistoricalOrder = i + 1
			}
		}
	}
	if p := v.policy.Peek(); p != nil {
		result := p.MatchWith(recordQuery(record), v.choices.Peek())
		for _, step := range result.Trace {
			r := p.Rules[step.Index]
			row := assist.Rule{Kind: r.Type, Value: r.Payload, Outbound: r.Target, Source: "yaml", Order: r.Index + 1, Line: r.Line}
			match := step.Status == policy.Hit
			switch step.Status {
			case policy.Hit, policy.Miss, policy.Skipped:
				row.Matched = &match
			case policy.Unknown, policy.Possible:
				row.Unmet = []string{"missing"}
			case policy.Shadowed:
				row.Unmet = []string{"shadowed"}
			case policy.Unreached:
				row.Unmet = []string{"order"}
			}
			route.Current = append(route.Current, row)
			if len(route.Current) >= 65 {
				break
			}
		}
	}
	out.Route = route
	last := v.verification.Peek()
	if last.id == record.ID && !last.result.At.IsZero() {
		check := &assist.Verification{At: last.result.At, Device: record.Device, ConfigVersion: last.version, Target: record.Target()}
		if verdict := last.result.Route.Verdict; verdict == diagnosis.RouteMatches || verdict == diagnosis.RouteDiffers {
			hit := verdict == diagnosis.RouteMatches
			check.RuleMatched = &hit
		}
		if last.result.Reachability == diagnosis.Responded {
			yes := true
			check.Reachable = &yes
		}
		out.Verification = check
	}
	return out
}

func shareableField(d *profile.Document, path string) (string, string) {
	switch path {
	case "mixed-port":
		return path, strconv.Itoa(d.MixedPort)
	case "tun.enable":
		return path, strconv.FormatBool(d.Tun)
	case "port", "socks-port", "mode", "allow-lan", "tun.stack", "dns.enable", "dns.enhanced-mode":
		return path, d.PublicSetting(path)
	}
	if strings.HasPrefix(path, "rules[") {
		return "rules", ""
	}
	for _, p := range d.Proxies {
		switch path {
		case p.Path + ".port":
			return "proxies[].port", strconv.Itoa(p.Port)
		case p.Path + ".type":
			return "proxies[].type", p.Type
		}
	}
	return "", ""
}
func projectChange(r *client.Review) *assist.Change {
	b, a := r.Before, r.Next
	if b == nil || a == nil {
		return nil
	}
	for _, path := range []string{"tun.enable", "mixed-port", "mode", "allow-lan", "port", "socks-port", "tun.stack", "dns.enable", "dns.enhanced-mode"} {
		_, old := shareableField(b, path)
		_, next := shareableField(a, path)
		if old != next {
			loc, _ := a.Locate(path)
			return &assist.Change{BaseVersion: b.Version, Field: path, Before: old, After: next, Line: loc.Line}
		}
	}
	for i, rule := range b.Rules {
		if i >= len(a.Rules) || rule.Raw != a.Rules[i].Raw {
			if rule.Ambiguous {
				continue
			}
			if loc, ok := a.Resolve(rule.Location); ok {
				for j, other := range a.Rules {
					if loc.Path == other.Path && i != j {
						return &assist.Change{BaseVersion: b.Version, Field: "rules", From: i + 1, To: j + 1, Line: loc.Line}
					}
				}
			}
		}
	}
	return nil
}
