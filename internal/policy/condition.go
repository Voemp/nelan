package policy

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

// A rule contains one predicate. A logical predicate contains predicates, never
// another policy target. Keep commas in regexes, including {m,n} quantifiers.
func parseRule(raw string) (Rule, condition, error) {
	r := Rule{Raw: raw}
	first, rest, ok := strings.Cut(raw, ",")
	r.Type = strings.ToUpper(strings.TrimSpace(first))
	if !ok || r.Type == "" {
		return r, condition{}, errors.New("缺少规则类型或策略")
	}
	switch {
	case r.Type == "MATCH":
		r.Target = strings.TrimSpace(rest)
		if strings.Contains(r.Target, ",") {
			return r, condition{}, errors.New("MATCH 只需要一个策略")
		}
	case compoundPayload(r.Type):
		if i := strings.LastIndexByte(rest, ','); i >= 0 {
			r.Payload = strings.TrimSpace(rest[:i])
			r.Target = strings.TrimSpace(rest[i+1:])
		}
	default:
		test, tail, _ := strings.Cut(rest, ",")
		target, params, extra := strings.Cut(tail, ",")
		r.Payload, r.Target = strings.TrimSpace(test), strings.TrimSpace(target)
		if extra {
			r.Params = splitTrim(params, ",")
		}
	}
	if r.Target == "" || r.Type != "MATCH" && r.Payload == "" {
		return r, condition{}, errors.New("需要匹配条件和策略名称")
	}
	c, err := compile(r.Type, r.Payload, r.Params, 0)
	return r, c, err
}

func compoundPayload(kind string) bool {
	switch kind {
	case "AND", "OR", "NOT", "SUB-RULE", "DOMAIN-REGEX", "PROCESS-NAME-REGEX", "PROCESS-PATH-REGEX":
		return true
	}
	return false
}

func splitTrim(v, sep string) []string {
	parts := strings.Split(v, sep)
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

type condition struct {
	kind, value    string
	src, noResolve bool
	prefix         netip.Prefix
	expr           *regexp.Regexp
	ranges         [][2]uint32
	names          []string
	children       []condition
	unsupported    string
}

func compile(kind, payload string, params []string, depth int) (condition, error) {
	c := condition{kind: kind, value: payload, src: strings.HasPrefix(kind, "SRC-")}
	if depth > 32 {
		return c, errors.New("逻辑条件嵌套超过 32 层")
	}
	for _, param := range params {
		switch param {
		case "src":
			c.src = true
		case "no-resolve":
			c.noResolve = true
		default:
			c.unsupported = "存在未识别的规则参数"
		}
	}
	switch kind {
	case "DOMAIN", "DOMAIN-SUFFIX", "DOMAIN-KEYWORD", "DOMAIN-WILDCARD":
		c.value = strings.ToLower(payload)
	case "DOMAIN-REGEX", "PROCESS-NAME-REGEX", "PROCESS-PATH-REGEX":
		// Mihomo also accepts expressions outside Go's RE2 subset. Those
		// require the actual core, not an approximation or a failed match.
		re, err := regexp.Compile("(?i)" + payload)
		if err != nil {
			c.unsupported = "正则表达式需要内核验证"
		}
		c.expr = re
	case "IP-CIDR", "IP-CIDR6", "SRC-IP-CIDR", "IP-SUFFIX", "SRC-IP-SUFFIX":
		ip, err := netip.ParsePrefix(payload)
		if err != nil {
			return c, errors.New("无效的 IP 前缀")
		}
		c.prefix = ip
	case "IN-PORT", "SRC-PORT", "DST-PORT", "UID", "DSCP":
		limit := uint64(65535)
		if kind == "UID" {
			limit = 1<<32 - 1
		}
		if kind == "DSCP" {
			limit = 63
		}
		for _, s := range splitTrim(payload, "/") {
			from, to, hasRange := strings.Cut(s, "-")
			if !hasRange {
				to = from
			}
			a, e1 := strconv.ParseUint(strings.Trim(from, "[] "), 10, 32)
			b, e2 := strconv.ParseUint(strings.Trim(to, "[] "), 10, 32)
			if e1 != nil || e2 != nil || a > limit || b > limit || len(c.ranges) >= 28 {
				return c, fmt.Errorf("%s 的数值范围无效", kind)
			}
			c.ranges = append(c.ranges, [2]uint32{uint32(min(a, b)), uint32(max(a, b))})
		}
	case "NETWORK":
		c.value = strings.ToUpper(payload)
		if c.value != "TCP" && c.value != "UDP" {
			return c, errors.New("NETWORK 只接受 TCP 或 UDP")
		}
	case "IN-TYPE", "IN-NAME", "IN-USER":
		c.names = splitTrim(payload, "/")
	case "AND", "OR", "NOT", "SUB-RULE":
		if kind == "SUB-RULE" {
			payload = "(" + payload + ")"
		}
		items, err := logicItems(payload)
		if err != nil || (kind == "NOT" || kind == "SUB-RULE") && len(items) != 1 {
			return c, errors.New("逻辑条件的括号或子项有误")
		}
		for _, item := range items {
			k, test, _ := strings.Cut(item, ",")
			k = strings.ToUpper(strings.TrimSpace(k))
			var flags []string
			if !compoundPayload(k) {
				var rest string
				var extra bool
				test, rest, extra = strings.Cut(test, ",")
				if extra {
					flags = splitTrim(rest, ",")
				}
			}
			test = strings.TrimSpace(test)
			if k == "" || k == "MATCH" || k == "SUB-RULE" || test == "" {
				return c, errors.New("无效的逻辑子项")
			}
			child, err := compile(k, test, flags, depth+1)
			if err != nil {
				return c, err
			}
			c.children = append(c.children, child)
		}
	}
	return c, nil
}

func logicItems(v string) ([]string, error) {
	invalid := errors.New("逻辑分组有误")
	if len(v) < 4 || v[0] != '(' || v[len(v)-1] != ')' {
		return nil, invalid
	}
	s := strings.TrimSpace(v[1 : len(v)-1])
	var items []string
	for {
		if !strings.HasPrefix(s, "(") {
			return nil, invalid
		}
		level, end := 0, -1
		for i, ch := range s {
			switch ch {
			case '(':
				level++
			case ')':
				level--
			}
			if level == 0 {
				end = i
				break
			}
		}
		if end < 2 {
			return nil, invalid
		}
		items = append(items, s[1:end])
		s = strings.TrimSpace(s[end+1:])
		if s == "" {
			return items, nil
		}
		if s[0] != ',' {
			return nil, invalid
		}
		s = strings.TrimSpace(s[1:])
	}
}

// verdict distinguishes missing evidence from a negative. The two are
// different under NOT, under an earlier rule, and when diagnosing a shadow.
type verdict struct {
	value  truth
	reason string
}

type truth int

const (
	unknown truth = iota
	yes
	no
)

func undecided(reason string) verdict { return verdict{unknown, reason} }
func exclude(reason string) verdict   { return verdict{no, reason} }
func check(ok bool, why string) verdict {
	if ok {
		return verdict{yes, "条件符合"}
	}
	return exclude(why)
}

func (c *condition) evaluate(e *evaluation) verdict {
	if c.unsupported != "" {
		return undecided(c.unsupported)
	}
	q := e.q
	switch c.kind {
	case "MATCH":
		return verdict{yes, "其余流量"}
	case "AND", "OR", "NOT", "SUB-RULE":
		return c.logic(e)
	case "DOMAIN", "DOMAIN-SUFFIX", "DOMAIN-KEYWORD", "DOMAIN-WILDCARD", "DOMAIN-REGEX":
		if q.Host == "" {
			return exclude("目标没有域名")
		}
		return check(c.text(q.Host), "域名不符合")
	case "PROCESS-NAME", "PROCESS-NAME-REGEX", "PROCESS-NAME-WILDCARD":
		if q.Process == "" {
			return undecided("缺少进程名")
		}
		return check(c.text(q.Process), "进程名不符合")
	case "PROCESS-PATH", "PROCESS-PATH-REGEX", "PROCESS-PATH-WILDCARD":
		if q.ProcessPath == "" {
			return undecided("缺少进程路径")
		}
		return check(c.text(q.ProcessPath), "进程路径不符合")
	case "NETWORK":
		if q.Network == "" {
			return undecided("缺少 TCP 或 UDP 信息")
		}
		return check(q.Network == c.value, "传输协议不符合")
	case "SRC-PORT":
		return c.number(uint32(q.SourcePort), "源端口")
	case "DST-PORT":
		return c.number(uint32(q.Port), "目标端口")
	case "IN-PORT":
		return c.number(uint32(q.InPort), "入站端口")
	case "UID":
		return c.number(q.UID, "进程 UID")
	case "DSCP":
		if !q.HasDSCP {
			return undecided("缺少 DSCP")
		}
		return c.number(uint32(q.DSCP), "DSCP")
	case "IN-TYPE", "IN-NAME", "IN-USER":
		s := q.InName
		if c.kind == "IN-TYPE" {
			s = strings.ToUpper(q.InType)
		}
		if c.kind == "IN-USER" {
			s = q.InUser
		}
		if s == "" {
			return undecided("缺少 " + c.kind + " 入站信息")
		}
		for _, name := range c.names {
			if c.kind == "IN-TYPE" {
				name = strings.ToUpper(name)
				if name == "SOCKS" && (s == "SOCKS4" || s == "SOCKS5") {
					return verdict{yes, "入站类型符合"}
				}
			}
			if s == name {
				return verdict{yes, "入站信息符合"}
			}
		}
		return exclude("入站信息不符合")
	case "IP-CIDR", "IP-CIDR6", "SRC-IP-CIDR", "IP-SUFFIX", "SRC-IP-SUFFIX", "GEOIP", "SRC-GEOIP", "IP-ASN", "SRC-IP-ASN":
		return c.ip(e)
	case "RULE-SET":
		if !c.src && !c.noResolve {
			e.mayHaveResolved = true
		}
		return undecided("缺少规则集 " + c.value + " 的运行时内容")
	case "GEOSITE":
		return undecided("缺少 GEOSITE 数据库")
	default:
		return undecided("需要内核判断 " + c.kind + " 条件")
	}
}

func (c *condition) logic(e *evaluation) verdict {
	var pending verdict
	for i := range c.children {
		v := c.children[i].evaluate(e)
		switch c.kind {
		case "SUB-RULE":
			if v.value == yes {
				return undecided("需要内核继续判断子规则")
			}
			return v
		case "NOT":
			if v.value == unknown {
				return v
			}
			return check(v.value == no, "被排除条件命中")
		case "AND":
			if v.value == no {
				return v
			}
		case "OR":
			if v.value == yes {
				return v
			}
		}
		if v.value == unknown && pending.reason == "" {
			pending = v
		}
	}
	if pending.reason != "" {
		return pending
	}
	return check(c.kind == "AND", "所有备选条件均不符合")
}

func (c *condition) ip(e *evaluation) verdict {
	ip := e.dst
	if c.src {
		ip = e.src
		if !ip.IsValid() {
			return undecided("缺少源 IP")
		}
	} else if !ip.IsValid() {
		if c.noResolve && !e.mayHaveResolved {
			return exclude("无目标 IP，no-resolve 跳过解析")
		}
		e.mayHaveResolved = true
		return undecided("需要目标 IP 或 DNS 结果")
	}
	switch c.kind {
	case "IP-CIDR", "IP-CIDR6", "SRC-IP-CIDR":
		return check(c.prefix.Contains(ip), "IP 不在该网段")
	case "IP-SUFFIX", "SRC-IP-SUFFIX":
		return check(ipSuffix(ip, c.prefix), "IP 后缀不符合")
	case "GEOIP", "SRC-GEOIP":
		if strings.EqualFold(c.value, "lan") {
			return check(ip.IsPrivate() || ip.IsUnspecified() || ip.IsLoopback() || ip.IsMulticast() || ip.IsLinkLocalUnicast(), "IP 不属于局域网")
		}
	}
	return undecided("缺少 " + c.kind + " 数据库")
}

func ipSuffix(ip netip.Addr, prefix netip.Prefix) bool {
	if ip.BitLen() != prefix.Addr().BitLen() {
		return false
	}
	a, b := ip.As16(), prefix.Addr().As16()
	for bits, i := prefix.Bits(), 15; bits > 0; bits, i = bits-8, i-1 {
		if (a[i]^b[i])<<max(0, 8-bits) != 0 {
			return false
		}
	}
	return true
}

func (c *condition) number(n uint32, label string) verdict {
	if n == 0 && c.kind != "DSCP" {
		return undecided("缺少" + label)
	}
	for _, r := range c.ranges {
		if n >= r[0] && n <= r[1] {
			return verdict{yes, "数值在范围内"}
		}
	}
	return exclude(label + "不符合")
}

func (c *condition) text(s string) bool {
	switch c.kind {
	case "DOMAIN-SUFFIX":
		return s == c.value || strings.HasSuffix(s, "."+c.value)
	case "DOMAIN-KEYWORD":
		return strings.Contains(s, c.value)
	case "DOMAIN-WILDCARD", "PROCESS-NAME-WILDCARD", "PROCESS-PATH-WILDCARD":
		return wildcard(strings.ToLower(c.value), strings.ToLower(s))
	case "DOMAIN-REGEX", "PROCESS-NAME-REGEX", "PROCESS-PATH-REGEX":
		return c.expr.MatchString(s)
	default:
		return strings.EqualFold(s, c.value)
	}
}

// Mihomo rule wildcards operate on bytes and can cross dots and separators.
func wildcard(pattern, s string) bool {
	i, j, star, retry := 0, 0, -1, 0
	for j < len(s) {
		switch {
		case i < len(pattern) && pattern[i] == '*':
			star, retry = i, j
			i++
		case i < len(pattern) && (pattern[i] == '?' || pattern[i] == s[j]):
			i++
			j++
		case star >= 0:
			retry++
			i, j = star+1, retry
		default:
			return false
		}
	}
	return strings.Trim(pattern[i:], "*") == ""
}
