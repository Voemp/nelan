package inspector

import (
	"cmp"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"nelan/internal/diagnosis"
	"nelan/internal/policy"
	"nelan/internal/profile"
	"nelan/internal/traffic"
)

// Preserve known conditions without resolving a host or inventing the
// process, protocol or inbound type for an incomplete observation.
func recordQuery(r traffic.Record) (policy.Query, error) {
	network := strings.ToUpper(r.Network)
	if network != "TCP" && network != "UDP" {
		network = ""
	}
	q, err := policy.NewQuery(r.Target(), network)
	if err != nil {
		return policy.Query{}, err
	}
	if addr, err := netip.ParseAddr(r.IP); err == nil && q.Host != "" {
		q.IP = addr.WithZone("").String()
	}
	if addr, err := netip.ParseAddr(r.SourceIP); err == nil {
		q.SourceIP = addr.WithZone("").String()
	}
	if port, err := strconv.ParseUint(r.SourcePort, 10, 16); err == nil {
		q.SourcePort = uint16(port)
	}
	q.Process = r.App
	switch strings.ToUpper(r.Entry) {
	case "TUN", "HTTP", "HTTPS", "SOCKS4", "SOCKS5", "MIXED", "REDIR", "TPROXY":
		q.InType = strings.ToUpper(r.Entry)
	}
	return q, nil
}

func reportFor(r traffic.Record, expected string) diagnosis.Report {
	// A failed warning may name a dial policy without any observed node.
	// Keep it visible as an attempt, separate from the observed chain.
	r.DialPolicy = ""
	return diagnosis.Analyze(r, expected)
}

func ruleKind(kind string) string {
	kind = strings.ToUpper(strings.ReplaceAll(kind, "-", ""))
	switch kind {
	case "FINAL":
		return "MATCH"
	case "IPCIDR6":
		return "IPCIDR"
	}
	return kind
}

type ruleRef struct {
	version, kind, payload, target string
}

func reference(version, kind, payload, target string) ruleRef {
	kind = ruleKind(kind)
	switch kind {
	case "DOMAIN", "DOMAINSUFFIX", "DOMAINKEYWORD", "NETWORK":
		payload = strings.ToLower(payload)
	}
	return ruleRef{version, kind, payload, target}
}

func observed(r traffic.Record) ruleRef {
	return reference(r.Version, r.Rule, r.Payload, cmp.Or(r.Group(), r.Node(), r.DialPolicy))
}

// Record metadata does not contain a YAML ordinal. A historical match can
// be located only when it identifies one rule in its own document version.
func (ref ruleRef) index(d *profile.Document) int {
	if d == nil || ref.version == "" || d.Version != ref.version || ref.kind == "" {
		return -1
	}
	found := -1
	for i, rule := range d.Rules {
		if ref.target != "" && ref.target != rule.Target {
			continue
		}
		if reference(d.Version, rule.Type, rule.Payload, ref.target) != ref {
			continue
		}
		if found != -1 {
			return -1
		}
		found = i
	}
	return found
}

func (ref ruleRef) line(d *profile.Document) int {
	if i := ref.index(d); i >= 0 {
		return d.Rules[i].Line
	}
	return 0
}

func nodeFor(d *profile.Document, r traffic.Record) profile.Proxy {
	if d != nil && r.Version != "" && d.Version == r.Version && r.Node() != "" {
		for _, p := range d.Proxies {
			if p.Name == r.Node() {
				return p
			}
		}
	}
	return profile.Proxy{}
}

func clock(t time.Time) string {
	if t.IsZero() {
		return "未记录"
	}
	return t.Local().Format("01-02 15:04:05.000")
}

func shortVersion(version string) string {
	if version == "" {
		return "版本未知"
	}
	if len(version) > 12 {
		runes := []rune(version)
		return string(runes[:min(len(runes), 12)])
	}
	return version
}

func amount(bytes int64) string {
	if bytes < 0 {
		return "未知"
	}
	if bytes < 1024 {
		return fmt.Sprintf("%d B", bytes)
	}
	n := float64(bytes)
	for _, unit := range []string{"KB", "MB", "GB", "TB", "PB", "EB"} {
		n /= 1024
		if n < 1024 {
			return fmt.Sprintf("%.1f %s", n, unit)
		}
	}
	return "未知"
}
