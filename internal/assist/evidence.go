// Package assist shares a frozen, user-reviewed subset of desktop evidence.
// Only this package converts local values into MCP results. No tool has a
// reference to the desktop model, configuration, or a network dialer.
package assist

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"nelan/internal/traffic"
)

// Selection belongs to the desktop. Populate only the items the user picked.
// A route and a diagnosis always refer to Connection. Do not supply free-form
// commentary, YAML, or logs. Unknown codes are dropped or marked unknown.
type Selection struct {
	Status       *NetworkStatus
	Connection   *traffic.Record
	Route        *Route
	Field        *Field
	Diagnosis    *Diagnosis
	Change       *Change
	Verification *Verification
}

type NetworkStatus struct {
	Role, Scope, Kernel, KernelVersion, ConfigVersion string
}

// Historical annotations refer to the recorded match, never to today's file.
// Current contains ordered evaluations from a local, offline simulation.
type Route struct {
	HistoricalSource                string
	HistoricalOrder, HistoricalLine int
	CurrentVersion                  string
	Current                         []Rule
}

type Rule struct {
	Kind, Value, Outbound, Source string
	Order, Line                   int
	Matched                       *bool
	Unmet                         []string
}

// Field takes the canonical field name and scalar effective value. Explanation,
// legal values and impact come from a fixed vocabulary, never file comments.
type Field struct {
	Name, Value, Source, KernelVersion, ConfigVersion string
	Line                                              int
	// Supply only when the local field catalog verifies this kernel version.
	Supported *bool
	Default   string
}

// Diagnosis accepts the evidence codes documented in docs/mcp.md.
type Diagnosis struct {
	Facts, Hypotheses, Unknowns, Next []string
}

// Change is a local candidate bound to a specific configuration. Use From
// and To (one-based positions) for a rule move, Before and After for a scalar.
type Change struct {
	BaseVersion, Field, Before, After string
	Line, From, To                    int
	Impacts                           []Impact
}

type Impact struct {
	Target, Before, After string
}

// Verification is an already permitted result. Nil is unknown, distinct from
// an observed failure. Never infer Reachable from a successful rule match.
type Verification struct {
	ConfigVersion, Device, Target string
	At                            time.Time
	RuleMatched, Reachable        *bool
}

// Section is a copy of exactly what one tool can return, without a credential.
type Section struct {
	Name, Title, JSON string
}

// Description is the same scope statement used in the MCP tool catalog.
func (s Section) Description() string {
	t, _ := findTool(s.Name)
	return t.description
}

// Preview holds only serialized, sanitized data. Nothing in Selection is retained.
type Preview struct {
	results map[string]string
}

func (p Preview) Sections() []Section {
	var sections []Section
	for _, t := range catalog {
		if data, ok := p.results[t.name]; ok {
			sections = append(sections, Section{t.name, t.title, data})
		}
	}
	return sections
}

type object = map[string]any

// Prepare freezes the local selection. A fresh key prevents linking previews
// across grants while keeping aliases stable in every result of this review.
func Prepare(s Selection) Preview {
	var a aliases
	rand.Read(a[:])
	p := Preview{results: make(map[string]string)}
	put := func(name string, value object) {
		// Values are primitives and bounded collections constructed below.
		if data, err := json.Marshal(value); err == nil && len(data) <= maxResultBytes {
			p.results[name] = string(data)
		}
	}
	if n := s.Status; n != nil {
		put(GetNetworkStatus, object{
			"role":           word(n.Role, "local", "client", "exit", "both"),
			"scope":          word(n.Scope, "off", "system-proxy", "tun", "socks", "socks5", "partial"),
			"kernel":         word(n.Kernel, "running", "stopped", "starting", "error", "unavailable"),
			"kernel_version": kernelVersion(n.KernelVersion),
			"config_version": a.id("version", n.ConfigVersion),
		})
	}
	if r := s.Connection; r != nil && r.ID != "" {
		put(InspectConnection, a.inspect(*r))
		put(ExplainRoute, a.route(*r, s.Route))
		put(DiagnoseConnection, a.diagnose(*r, s.Diagnosis))
	}
	if f := s.Field; f != nil && f.Name != "" {
		put(ExplainField, a.field(*f))
	}
	if c := s.Change; c != nil && c.BaseVersion != "" {
		if candidate := a.candidate(*c); candidate != nil {
			put(PreviewConfigChange, candidate)
		}
	}
	if v := s.Verification; v != nil {
		put(VerifyChange, object{
			"source": "recorded_verification", "at": observed(v.At),
			"config_version": a.id("version", v.ConfigVersion),
			"device":         a.id("device", v.Device), "target": a.host(v.Target),
			"rule_matched": v.RuleMatched, "reachable": v.Reachable,
		})
	}
	return p
}

const maxResultBytes = 64 << 10

type aliases [32]byte

func (a *aliases) id(kind, v string) string {
	if v == "" {
		return ""
	}
	h := hmac.New(sha256.New, a[:])
	h.Write([]byte(kind + "\x00" + v))
	return kind + "-" + hex.EncodeToString(h.Sum(nil)[:10])
}

func (a *aliases) host(v string) string {
	return a.id("target", strings.ToLower(strings.TrimSuffix(v, ".")))
}

func (a *aliases) outbound(v string) string {
	switch v {
	case "DIRECT", "REJECT", "REJECT-DROP", "PASS":
		return v
	}
	return a.id("outbound", v)
}

// Return only the fixed spelling from the allowlist, never the input.
func word(v string, allowed ...string) string {
	for _, w := range allowed {
		if strings.EqualFold(v, w) {
			return w
		}
	}
	return "unknown"
}

var semver = regexp.MustCompile(`^v?[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,5}$`)

func kernelVersion(s string) string {
	if semver.MatchString(s) {
		return s
	}
	return "unknown"
}

func observed(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func port(v string) string {
	if n, err := strconv.ParseUint(v, 10, 16); err == nil && n > 0 {
		return strconv.FormatUint(n, 10)
	}
	return "unknown"
}

func (a *aliases) inspect(r traffic.Record) object {
	timeline := []object{}
	gaps := []string{"remote_hops", "remote_processing", "client_delivery"}
	type event struct {
		event string
		at    time.Time
	}
	events := []event{
		{"reported_start", r.Started}, {"first_sample", r.Seen},
		{"first_return_sample", r.FirstReturn}, {"last_sample", r.Last}, {"end", r.Ended},
	}
	slices.SortStableFunc(events, func(x, y event) int {
		return x.at.Compare(y.at)
	})
	for _, e := range events {
		if e.at.IsZero() {
			gaps = append(gaps, e.event)
		} else {
			timeline = append(timeline, object{"event": e.event, "at": observed(e.at)})
		}
	}
	if r.Version == "" {
		gaps = append(gaps, "config_version")
	}
	if r.Device == "" {
		gaps = append(gaps, "device")
	}
	chain := []string{}
	for _, n := range r.Chain[:min(len(r.Chain), 24)] {
		chain = append(chain, a.outbound(n))
	}
	if len(r.Chain) > len(chain) {
		gaps = append(gaps, "chain_truncated")
	}
	return object{
		"connection_id": a.id("connection", r.ID), "source": "controller",
		"device": a.id("device", r.Device), "process": a.id("process", r.App),
		"config_version": a.id("version", r.Version),
		"state":          word(string(r.State), string(traffic.Active), string(traffic.Ended), string(traffic.Failed)),
		"entry":          word(r.Entry, "socks", "socks5", "http", "https", "mixed", "tun", "redir", "tproxy"),
		"network":        word(r.Network, "tcp", "udp"), "host": a.host(r.Host), "ip": a.host(r.IP),
		"source_ip": a.host(r.SourceIP), "port": port(r.Port),
		"upload_bytes": r.Up, "download_bytes": r.Down, "timeline": timeline,
		"missing": gaps, "chain_node_first": chain, "rule": a.rule(r.Rule, r.Payload),
		"failure": failure(r.Reason),
	}
}

func (a *aliases) rule(kind, value string) object {
	kind = word(strings.ReplaceAll(kind, "-", ""), "Domain", "DomainSuffix", "DomainKeyword",
		"DomainRegex", "IPCIDR", "IPCIDR6", "GeoIP", "GeoSite", "ProcessName", "ProcessPath",
		"SrcIPCIDR", "DstPort", "SrcPort", "Network", "RuleSet", "Match", "AND", "OR", "NOT")
	ref := a.id("condition", value)
	switch kind {
	case "Domain", "DomainSuffix", "IPCIDR", "IPCIDR6":
		ref = a.host(value)
	case "ProcessName", "ProcessPath":
		ref = a.id("process", value)
	}
	return object{"kind": kind, "condition": ref}
}

func (a *aliases) source(s string) string {
	if src := word(s, "controller", "yaml", "provider", "subscription", "default", "runtime", "local"); src != "unknown" {
		return src
	}
	return a.id("source", s)
}

func (a *aliases) route(r traffic.Record, route *Route) object {
	history := a.rule(r.Rule, r.Payload)
	history["source"] = "controller"
	history["config_version"] = a.id("version", r.Version)
	history["node"] = a.outbound(r.Node())
	history["group"] = a.outbound(r.Group())
	out := object{"connection_id": a.id("connection", r.ID), "historical": history, "simulation": nil}
	if route == nil {
		return out
	}
	if r.Version != "" {
		history["order"] = route.HistoricalOrder
		history["line"] = route.HistoricalLine
		history["rule_source"] = a.source(route.HistoricalSource)
	}
	if route.CurrentVersion == "" || len(route.Current) == 0 {
		return out
	}
	rules := []object{}
	for _, current := range route.Current[:min(len(route.Current), 64)] {
		rule := a.rule(current.Kind, current.Value)
		rule["order"], rule["line"], rule["source"] = current.Order, current.Line, a.source(current.Source)
		rule["outbound"], rule["matched"] = a.outbound(current.Outbound), current.Matched
		unmet := []string{}
		for _, condition := range current.Unmet[:min(len(current.Unmet), 16)] {
			unmet = append(unmet, word(condition, "domain", "ip", "process", "network", "port", "source",
				"protocol", "inbound", "rule-set", "dns", "order", "shadowed", "missing", "unsupported"))
		}
		rule["unmet"] = unmet
		rules = append(rules, rule)
	}
	out["simulation"] = object{"config_version": a.id("version", route.CurrentVersion),
		"rules": rules, "truncated": len(route.Current) > len(rules)}
	return out
}
