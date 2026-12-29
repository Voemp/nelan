// Package client joins the desktop controller, versioned configuration and
// observed connections. It is independent of the window and its lifecycle.
package client

import (
	"cmp"
	"fmt"
	"net"
	"strconv"
	"strings"

	"nelan/internal/mihomo"
	"nelan/internal/profile"
	"nelan/internal/traffic"
)

func Frame(s mihomo.Snapshot) traffic.Frame {
	f := traffic.Frame{Run: fmt.Sprintf("%d-%d", s.PID, s.StartedAt.UnixNano()), At: s.At, Up: s.UploadTotal, Down: s.DownloadTotal}
	for _, c := range s.Connections {
		m := c.Metadata
		f.Live = append(f.Live, traffic.Record{
			CoreID: c.ID, Started: c.Start, Device: "本机", Entry: cmp.Or(m.InboundName, m.Type), App: m.Process, Network: m.Network,
			SourceIP: m.SourceIP, SourcePort: m.SourcePort, Host: m.Host, IP: m.DestinationIP, Port: m.DestinationPort,
			Rule: c.Rule, Payload: c.RulePayload, Chain: c.Chains, Up: c.Upload, Down: c.Download,
		})
	}
	for _, e := range s.Failures {
		r := traffic.Record{CoreID: e.ID, Started: e.At, Device: "本机", Network: e.Network, SourceIP: e.SourceIP, SourcePort: e.SourcePort,
			Host: e.Host, Port: e.Port, Rule: e.Rule, Payload: e.RulePayload, DialPolicy: e.Proxy, Reason: e.Reason}
		if net.ParseIP(r.Host) != nil {
			r.IP, r.Host = r.Host, ""
		}
		switch e.Proxy {
		case "DIRECT", "REJECT", "REJECT-DROP":
			r.Chain = []string{e.Proxy}
		}
		f.Errors = append(f.Errors, r)
	}
	return f
}

func shortRule(name string) string {
	name = strings.ToUpper(strings.ReplaceAll(name, "-", ""))
	switch name {
	case "FINAL":
		return "MATCH"
	case "IPCIDR6":
		return "IPCIDR"
	}
	return name
}

// Index retains only the fields needed to interpret an observed route. A
// historical lookup must never fill gaps with today's choice of proxy.
type Index struct {
	Version string
	Groups  map[string]profile.Group
	Nodes   map[string]profile.Proxy
	Rules   map[string][]profile.Rule
}

func NewIndex(d *profile.Document) *Index {
	x := &Index{Groups: make(map[string]profile.Group), Nodes: make(map[string]profile.Proxy), Rules: make(map[string][]profile.Rule)}
	if d == nil {
		return x
	}
	x.Version = d.Version
	for _, g := range d.Groups {
		x.Groups[g.Name] = g
	}
	for _, p := range d.Proxies {
		x.Nodes[p.Name] = p
	}
	for _, r := range d.Rules {
		k := key(r.Type, r.Payload)
		x.Rules[k] = append(x.Rules[k], r)
	}
	return x
}

func key(kind, payload string) string {
	kind = shortRule(kind)
	switch kind {
	case "DOMAIN", "DOMAINSUFFIX", "DOMAINKEYWORD", "NETWORK":
		payload = strings.ToLower(payload)
	}
	return kind + "\x00" + payload
}

func (x *Index) Match(r traffic.Record) (profile.Rule, bool) {
	if x == nil || x.Version == "" || x.Version != r.Version || r.Rule == "" {
		return profile.Rule{}, false
	}
	candidates := x.Rules[key(r.Rule, r.Payload)]
	var found profile.Rule
	for _, c := range candidates {
		if len(r.Chain) > 0 || r.DialPolicy != "" {
			if !r.Touches(c.Target) {
				continue
			}
		}
		if found.Line != 0 {
			return profile.Rule{}, false
		}
		found = c
	}
	return found, found.Line != 0
}

// Location returns a path into the original document. Resolve the returned
// location against the editor's document before highlighting it.
func (x *Index) Location(d *profile.Document, r traffic.Record, field string) (profile.Location, bool) {
	if d == nil || x == nil || d.Version != x.Version || d.Version != r.Version {
		return profile.Location{}, false
	}
	switch field {
	case "node", "server", "port", "type":
		p, ok := x.Nodes[r.Node()]
		if !ok {
			return profile.Location{}, false
		}
		if field == "node" {
			return p.Location, true
		}
		return d.Locate(p.Path + "." + field)
	case "group", "alternative":
		group, ok := x.Groups[cmp.Or(r.Group(), r.DialPolicy)]
		return group.Location, ok
	case "rule", "target":
		rule, ok := x.Match(r)
		return rule.Location, ok
	case "dns", "resolver":
		return d.Locate("dns")
	case "entry":
		switch strings.ToLower(r.Entry) {
		case "tun":
			return d.Locate("tun.enable")
		case "socks5", "socks4", "socks", "http", "https", "mixed":
			// Inbound type alone is insufficient when multiple listeners exist.
			if _, ok := d.Locate("port"); ok {
				return profile.Location{}, false
			}
			if _, ok := d.Locate("socks-port"); ok {
				return profile.Location{}, false
			}
			return d.Locate("mixed-port")
		}
	}
	return profile.Location{}, false
}

// Related returns only observations that can be tied to this specific version
// of a rule or to a node on the reported chain, even when targets overlap.
func (x *Index) Related(r traffic.Record, location profile.Location) bool {
	if x == nil || r.Version == "" || x.Version != r.Version || location.Version != r.Version {
		return false
	}
	if rule, ok := x.Match(r); ok && rule.Path == location.Path {
		return true
	}
	path := location.Path
	for _, name := range appendIfMissing(r.Chain, r.DialPolicy) {
		if n, ok := x.Nodes[name]; ok && within(path, n.Path) {
			return true
		}
		if g, ok := x.Groups[name]; ok && within(path, g.Path) {
			if strings.HasPrefix(path, g.Path+".proxies[") {
				for _, m := range g.Members {
					if m.Path == path {
						return r.Touches(m.Name)
					}
				}
				return false
			}
			return true
		}
	}
	if path == "tun.enable" {
		return strings.EqualFold(r.Entry, "tun")
	}
	if path == "mixed-port" {
		return strings.EqualFold(r.Entry, "mixed")
	}
	return false
}
func within(path, root string) bool { return path == root || strings.HasPrefix(path, root+".") }
func appendIfMissing(names []string, policy string) []string {
	if len(names) > 0 || policy == "" {
		return names
	}
	return []string{policy}
}

func Loopback(port int) string {
	if port <= 0 || port > 65535 {
		return ""
	}
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
}
