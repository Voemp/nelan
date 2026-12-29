// Package access connects reviewed Mihomo rules to live gateway applications.
// It never owns or persists a VPN session or writes the user's configuration.
package access

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"go4.org/netipx"

	"nelan/internal/app"
	"nelan/internal/network/routing"
)

const (
	ProxyName = "NELAN-ACCESS"
	marker    = "# nelan-access/v1"
)

var (
	ErrUnapproved = errors.New("目标或接入点归属尚未确认，请审阅安全接入规则")
	ErrBlocked    = errors.New("受保护的目标已阻断")
	ErrOverlap    = errors.New("目标由多个接入点提供，请选择并确认归属")
	ErrStale      = errors.New("安全接入范围或规则顺序已变化，请重新生成草稿并确认")
)

// A condition describes one literal CIDR or one domain pattern and preserves
// the exact protocol and port interval. Each is a valid Mihomo predicate.
type condition struct {
	network     string
	domain      string
	prefix      netip.Prefix
	first, last uint16
}

func validDomain(domain string) bool {
	if domain == "*" {
		return true
	}
	host := strings.TrimPrefix(domain, "*.")
	// Gateways can advertise single-label names. Test their label syntax
	// with a temporary suffix, without adding it to the actual rule.
	if !strings.Contains(host, ".") {
		return routing.ValidDomain(host + ".test")
	}
	return routing.ValidDomain(host)
}

func conditions(r routing.Resource) ([]condition, error) {
	// Gateways can also advertise port zero and protocols other than
	// TCP/UDP. These entries match no valid routing.ParseTarget result.
	if r.LastPort == 0 || r.FirstPort > r.LastPort {
		return nil, nil
	}
	c := condition{network: r.Protocol, first: max(1, r.FirstPort), last: r.LastPort}
	if c.network == "all" {
		c.network = "tcp"
	}
	if c.network != "tcp" && c.network != "udp" {
		return nil, nil
	}
	var result []condition
	if r.Domain != "" {
		c.domain = strings.TrimSuffix(strings.ToLower(r.Domain), ".")
		if !validDomain(c.domain) {
			return nil, errors.New("安全接入资源包含无法安全表示的域名")
		}
		result = append(result, c)
	} else {
		ipRange := netipx.IPRangeFrom(r.First.Unmap(), r.Last.Unmap())
		if !ipRange.IsValid() || r.First.Zone() != "" || r.Last.Zone() != "" {
			return nil, errors.New("安全接入资源的地址范围无效")
		}
		for _, p := range ipRange.Prefixes() {
			c.prefix = p
			result = append(result, c)
		}
	}
	if r.Protocol == "all" {
		for _, item := range result {
			item.network = "udp"
			result = append(result, item)
		}
	}
	return result, nil
}

func exact(t routing.Target) (condition, error) {
	c := condition{network: t.Network, first: t.Port, last: t.Port}
	if ip, err := netip.ParseAddr(t.Host); err == nil {
		c.prefix = netip.PrefixFrom(ip, ip.BitLen())
	} else if strings.Contains(t.Host, "*") || !validDomain(t.Host) {
		return condition{}, errors.New("接入点归属中的域名无效")
	} else {
		c.domain = t.Host
	}
	if c.first == 0 || c.network != "tcp" && c.network != "udp" {
		return condition{}, errors.New("接入点归属中的端口或协议无效")
	}
	return c, nil
}

func (c condition) matches(t routing.Target, ip netip.Addr) bool {
	if c.network != t.Network || c.first > t.Port || c.last < t.Port {
		return false
	}
	if ip.IsValid() {
		return c.prefix.Contains(ip)
	}
	if strings.HasPrefix(c.domain, "*.") {
		return strings.HasSuffix(t.Host, c.domain[1:])
	}
	return c.domain == "*" || c.domain == t.Host
}

func (c condition) predicate() string {
	ports := strconv.Itoa(int(c.first))
	if c.first != c.last {
		ports += "-" + strconv.Itoa(int(c.last))
	}
	var host string
	switch {
	case c.prefix.IsValid():
		kind := "IP-CIDR"
		if c.prefix.Addr().Is6() {
			kind = "IP-CIDR6"
		}
		host = kind + "," + c.prefix.String() + ",no-resolve"
	case c.domain == "*":
		// DOMAIN-WILDCARD,* would match empty hosts (IP literals) too.
		host = "DOMAIN-REGEX,^.+$"
	default:
		kind := "DOMAIN"
		if strings.HasPrefix(c.domain, "*.") {
			kind = "DOMAIN-WILDCARD"
		}
		// Mihomo can preserve the terminal dot. The Service strips it.
		match := kind + "," + c.domain
		host = "OR,((" + match + "),(" + match + ".))"
	}
	return "AND,((NETWORK," + strings.ToUpper(c.network) + "),(DST-PORT," + ports + "),(" + host + "))"
}

// A grant binds an application to its entire original range, even if the
// range took multiple CIDRs to express. No profile, account, application or
// session identifiers are copied into the document.
func grant(key [32]byte, r routing.Resource) string {
	r.AppName = ""
	raw, _ := json.Marshal(struct {
		Key  [32]byte
		Rule routing.Resource
	}{key, r})
	hash := sha256.Sum256(raw)
	return hex.EncodeToString(key[:12]) + "." + hex.EncodeToString(hash[:16])
}

type rule struct {
	match  condition
	pin    bool
	grants string // sorted, space-separated opaque application grants
}

func (r rule) value() string {
	if r.grants == "" {
		return r.match.predicate() + ",REJECT"
	}
	return r.match.predicate() + "," + ProxyName
}

func (r rule) comment() string {
	label := "scope"
	if r.pin {
		label = "pin"
	}
	return strings.TrimSpace(marker + " " + label + " " + r.grants)
}

type policy []rule

func (p policy) counts() (forwarded, blocked int) {
	for _, r := range p {
		if r.grants == "" {
			blocked++
		} else {
			forwarded++
		}
	}
	return
}

func (p policy) protects(t routing.Target) bool {
	ip, _ := netip.ParseAddr(t.Host)
	return slices.ContainsFunc(p, func(r rule) bool { return r.match.matches(t, ip) })
}

func (p policy) permits(t routing.Target, route app.AccessRoute) error {
	ip, _ := netip.ParseAddr(t.Host)
	want := grant(route.Key, route.Resource)
	var owner string
	var found, blocked bool
	for _, r := range p {
		if !r.match.matches(t, ip) {
			continue
		}
		if r.pin {
			if r.grants == "" {
				return ErrBlocked
			}
			if !route.Chosen || r.grants != want {
				return ErrUnapproved
			}
			return nil
		}
		if r.grants == "" {
			blocked = true
			continue
		}
		if route.Chosen {
			return ErrUnapproved
		}
		// A disconnected or removed owner must not silently resolve an
		// overlap. Only a reviewed pin can disambiguate it.
		for token := range strings.SplitSeq(r.grants, " ") {
			key, _, _ := strings.Cut(token, ".")
			if owner != "" && owner != key {
				return ErrOverlap
			}
			owner = key
			found = found || token == want
		}
	}
	if found {
		return nil
	}
	if blocked {
		return ErrBlocked
	}
	return ErrUnapproved
}

// compile keeps a guard for every previously protected condition. Forwarding
// comes only from enabled, available applications. A previously reviewed
// grant may remain in the YAML while offline: every dial checks live state.
func compile(scope app.AccessScope, approved policy, uninstall bool) (policy, error) {
	claims := make(map[condition][]string)
	retained := make(map[condition]rule)
	pins := make(map[condition]rule)
	for _, r := range approved {
		claims[r.match] = nil
		retained[r.match] = r
	}
	for _, profile := range scope.Profiles {
		for _, res := range profile.Resources {
			items, err := conditions(res)
			if err != nil {
				if uninstall {
					// A malformed update cannot remove any of the guards
					// seeded above, or prevent revoking the old grants.
					continue
				}
				return nil, err
			}
			if len(items) == 0 {
				continue
			}
			var token string
			if !uninstall && res.Protocol != "udp" && !profile.Disabled[res.AppID] {
				token = grant(profile.Key, res)
			}
			for _, c := range items {
				list := claims[c]
				if token != "" && c.network == "tcp" {
					old := retained[c]
					if profile.Online || (!old.pin && slices.Contains(strings.Fields(old.grants), token)) {
						list = append(list, token)
					}
				}
				claims[c] = list
			}
		}
	}
	for _, choice := range scope.Choices {
		t := choice.Target
		c, err := exact(t)
		if uninstall {
			if err == nil {
				claims[c] = nil
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		if _, exists := pins[c]; exists {
			return nil, errors.New("同一安全接入目标存在多个归属记录")
		}
		pin := rule{match: c, pin: true}
		if t.Network == "tcp" {
			for _, profile := range scope.Profiles {
				if profile.ID != choice.ProfileID {
					continue
				}
				for _, res := range profile.Resources {
					if profile.Disabled[res.AppID] || !res.Matches(t) {
						continue
					}
					token := grant(profile.Key, res)
					if profile.Online || retained[c].pin && retained[c].grants == token {
						pin.grants = token
					}
					break
				}
				break
			}
		}
		pins[c] = pin
	}
	// Keep pins first, then current resources, then retired or unavailable
	// ranges. A newly reviewed narrower range can replace part of an old one.
	var result policy
	for c, tokens := range claims {
		if _, exists := pins[c]; exists {
			continue
		}
		slices.Sort(tokens)
		result = append(result, rule{match: c, grants: strings.Join(slices.Compact(tokens), " ")})
	}
	for _, pin := range pins {
		result = append(result, pin)
	}
	slices.SortFunc(result, func(a, b rule) int {
		if a.pin != b.pin {
			if a.pin {
				return -1
			}
			return 1
		}
		if (a.grants == "") != (b.grants == "") {
			if a.grants != "" {
				return -1
			}
			return 1
		}
		x, y := a.match, b.match
		return cmp.Or(cmp.Compare(x.network, y.network), cmp.Compare(x.domain, y.domain),
			x.prefix.Addr().Compare(y.prefix.Addr()), cmp.Compare(x.prefix.Bits(), y.prefix.Bits()),
			cmp.Compare(x.first, y.first), cmp.Compare(x.last, y.last))
	})
	return result, nil
}

// Decode only our own grammar, and round-trip the exact text before trusting
// it. This avoids treating an arbitrary user rule as a managed permission.
func parseRule(value, comment string) (rule, error) {
	var r rule
	meta, ok := strings.CutPrefix(comment, marker+" ")
	if !ok {
		return rule{}, ErrStale
	}
	kind, grants, _ := strings.Cut(meta, " ")
	r.pin, r.grants = kind == "pin", grants
	tokens := strings.Fields(grants)
	if !slices.IsSorted(tokens) || r.pin && len(tokens) > 1 {
		return rule{}, ErrStale
	}
	for _, token := range tokens {
		k, h, _ := strings.Cut(token, ".")
		if len(k) != 24 || len(h) != 32 {
			return rule{}, ErrStale
		}
		if _, err := hex.DecodeString(k + h); err != nil {
			return rule{}, ErrStale
		}
	}
	s, _ := strings.CutPrefix(value, "AND,((NETWORK,")
	n, s, _ := strings.Cut(s, "),(DST-PORT,")
	r.match.network = strings.ToLower(n)
	ports, s, _ := strings.Cut(s, "),(")
	lo, hi, span := strings.Cut(ports, "-")
	if !span {
		hi = lo
	}
	first, err1 := strconv.ParseUint(lo, 10, 16)
	last, err2 := strconv.ParseUint(hi, 10, 16)
	if err1 != nil || err2 != nil || first == 0 || first > last || (n != "TCP" && n != "UDP") || n == "UDP" && grants != "" {
		return rule{}, ErrStale
	}
	r.match.first, r.match.last = uint16(first), uint16(last)
	switch {
	case strings.HasPrefix(s, "IP-CIDR"):
		_, tail, _ := strings.Cut(s, ",")
		raw, _, _ := strings.Cut(tail, ",")
		prefix, err := netip.ParsePrefix(raw)
		if err != nil || prefix.Masked() != prefix {
			return rule{}, ErrStale
		}
		r.match.prefix = prefix
	case strings.HasPrefix(s, "DOMAIN-REGEX,"):
		r.match.domain = "*"
	case strings.HasPrefix(s, "OR,(("):
		_, tail, _ := strings.Cut(s, "OR,((")
		_, tail, _ = strings.Cut(tail, ",")
		r.match.domain, _, _ = strings.Cut(tail, ")")
		if !validDomain(r.match.domain) {
			return rule{}, ErrStale
		}
	default:
		return rule{}, ErrStale
	}
	if r.pin && (r.match.first != r.match.last || strings.Contains(r.match.domain, "*") ||
		(r.match.prefix.IsValid() && !r.match.prefix.IsSingleIP())) {
		return rule{}, ErrStale
	}
	if r.value() != value || r.comment() != comment {
		return rule{}, fmt.Errorf("%w，请勿手动改写受保护规则", ErrStale)
	}
	return r, nil
}
