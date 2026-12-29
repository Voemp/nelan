package policy

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// Query is explicit connection metadata, not an instruction to contact a host.
// Host and IP may both be supplied. Empty fields and port zero mean unknown.
type Query struct {
	Host        string
	IP          string
	Port        uint16
	Network     string
	Process     string
	ProcessPath string
	SourceIP    string
	SourcePort  uint16
	InPort      uint16
	InName      string
	InType      string
	InUser      string
	UID         uint32
	DSCP        uint8
	HasDSCP     bool
}

// NewQuery accepts host, host:port, an IPv4/IPv6 address or an HTTP(S) URL.
// It discards URL paths and parameters, and never retains URL credentials.
func NewQuery(target, network string) (Query, error) {
	q := Query{Network: strings.ToUpper(strings.TrimSpace(network))}
	target = strings.TrimSpace(target)
	if strings.Contains(target, "://") {
		u, err := url.Parse(target)
		if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
			return Query{}, errors.New("请输入域名、IP 或 HTTP(S) 地址")
		}
		target = u.Host
		q.Port = 80
		if u.Scheme == "https" {
			q.Port = 443
		}
	}
	if ip, err := netip.ParseAddr(target); err == nil {
		q.IP = ip.String()
	} else if strings.HasPrefix(target, "[") && strings.HasSuffix(target, "]") {
		q.IP = target[1 : len(target)-1]
	} else if strings.Contains(target, ":") {
		host, port, err := net.SplitHostPort(target)
		n, e := strconv.ParseUint(port, 10, 16)
		if err != nil || e != nil || n == 0 {
			return Query{}, errors.New("目标端口应为 1 至 65535，IPv6 加端口时需要方括号")
		}
		q.Host, q.Port = host, uint16(n)
	} else {
		q.Host = target
	}
	return normalize(q)
}

func normalize(q Query) (Query, error) {
	q.Network = strings.ToUpper(strings.TrimSpace(q.Network))
	if q.Network != "" && q.Network != "TCP" && q.Network != "UDP" {
		return Query{}, errors.New("仅支持 TCP 或 UDP")
	}
	q.Host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(q.Host), "."))
	if ip, err := netip.ParseAddr(q.Host); err == nil {
		if q.IP != "" && q.IP != ip.String() {
			return Query{}, errors.New("目标 IP 不一致")
		}
		q.Host, q.IP = "", ip.String()
	}
	if q.Host == "" && q.IP == "" || len(q.Host) > 253 || strings.ContainsAny(q.Host, " \t\r\n/?#@,:[]\\") || strings.Contains(q.Host, "..") || strings.HasPrefix(q.Host, ".") {
		return Query{}, errors.New("请输入有效域名或 IP")
	}
	for _, v := range []*string{&q.IP, &q.SourceIP} {
		if *v == "" {
			continue
		}
		ip, err := netip.ParseAddr(*v)
		if err != nil {
			return Query{}, errors.New("IP 地址格式无效")
		}
		*v = ip.WithZone("").String()
	}
	if q.HasDSCP && q.DSCP > 63 {
		return Query{}, errors.New("DSCP 不能大于 63")
	}
	return q, nil
}

func (q Query) Address() string {
	host := q.Host
	if host == "" {
		host = q.IP
	}
	if q.Port == 0 {
		return host
	}
	return net.JoinHostPort(host, strconv.Itoa(int(q.Port)))
}

type Status string

const (
	Miss      Status = "miss"
	Skipped   Status = "skipped"
	Unknown   Status = "unknown"
	Hit       Status = "hit"
	Possible  Status = "possible"
	Shadowed  Status = "shadowed"
	Unreached Status = "unreached"
)

// Step refers to the entry at Rules[Index]. Entries after the first successful
// predicate are evaluated solely to explain potential overlaps.
type Step struct {
	Index, Line int
	Status      Status
	Reason      string
}

// Result separates a confirmed rule selection from a conditional candidate.
// Target and Rule are never filled from a candidate. Certain without Matched
// indicates a mode override or implicit fallback rather than an explicit rule.
// Path can stop at a group: a group name is not evidence of an active member.
type Result struct {
	Certain   bool
	Matched   bool
	Target    string
	Rule      Rule
	Candidate *Rule
	Reason    string
	Path      []string
	Trace     []Step
}

type evaluation struct {
	q               Query
	dst, src        netip.Addr
	mayHaveResolved bool
}

// Match predicts the routing decision with no runtime group selections.
func (p *Policy) Match(q Query) Result { return p.MatchWith(q, nil) }

// MatchWith accepts an optional snapshot of known current group choices.
// Choices are never inferred from the first member or persisted by this API.
func (p *Policy) MatchWith(q Query, choices map[string]string) Result {
	return p.evaluate(q, choices, true)
}

func (p *Policy) evaluate(q Query, choices map[string]string, trace bool) Result {
	q, err := normalize(q)
	if err != nil {
		return Result{Reason: err.Error()}
	}
	switch p.Mode {
	case "direct":
		return Result{Certain: true, Target: "DIRECT", Path: []string{"DIRECT"}, Reason: "直连模式跳过规则"}
	case "global":
		return Result{Certain: true, Target: "GLOBAL", Path: p.path("GLOBAL", choices), Reason: "全局模式跳过规则，节点以运行时选择为准"}
	case "rule":
	default:
		return Result{Reason: "无法确认当前分流模式"}
	}
	e := evaluation{q: q}
	e.dst, _ = netip.ParseAddr(q.IP)
	e.src, _ = netip.ParseAddr(q.SourceIP)
	res := Result{}
	if trace {
		res.Trace = make([]Step, 0, len(p.Rules))
	}
	adapters := newResolver(p, q.Network, choices)
	for i, r := range p.Rules {
		v := p.conditions[i].evaluate(&e)
		status := Miss
		// A known-ineligible adapter cannot capture this request, even
		// if determining the predicate itself requires a missing resource.
		if v.value != no && r.Type != "SUB-RULE" {
			a := adapters.check(r.Target)
			if a.value == no {
				v, status = a, Skipped
			} else if v.value == yes && a.value == unknown {
				v = a
			}
		}
		done := res.Matched || res.Candidate != nil
		switch v.value {
		case unknown:
			status = Unknown
			if done {
				status = Unreached
			} else if res.Reason == "" {
				res.Reason = fmt.Sprintf("第 %d 条待验证，%s", i+1, v.reason)
			}
		case yes:
			switch {
			case done:
				status = Shadowed
				v.reason = "条件符合，已有更早的匹配"
			case res.Reason != "":
				status = Possible
				candidate := r
				res.Candidate = &candidate
				v.reason = "仅当前置待验证项均未命中时生效"
			default:
				status = Hit
				res.Certain, res.Matched, res.Rule, res.Target = true, true, r, r.Target
				res.Reason = fmt.Sprintf("第 %d 条最先符合，选择 %s", i+1, r.Target)
				res.Path = p.path(r.Target, choices)
			}
		}
		if trace {
			res.Trace = append(res.Trace, Step{Index: i, Line: r.Line, Status: status, Reason: v.reason})
		} else if res.Matched || res.Candidate != nil {
			break
		}
	}
	if res.Reason == "" {
		res.Certain, res.Target, res.Reason = true, "DIRECT", "无规则命中，按默认行为直连"
		res.Path = []string{"DIRECT"}
	}
	return res
}
