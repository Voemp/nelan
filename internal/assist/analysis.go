package assist

import (
	"slices"
	"strings"

	"nelan/internal/traffic"
)

// All strings originating in subscriptions, rule comments, configuration,
// and log entries are untrusted. Only these codes may become explanations.
func failure(v string) string {
	return word(v, "timeout", "dns", "refused", "reset", "tls", "unreachable", "rejected", "canceled")
}

func codes(vs []string, allowed ...string) []string {
	out := []string{}
	for _, v := range vs[:min(len(vs), 32)] {
		if code := word(v, allowed...); code != "unknown" && !slices.Contains(out, code) {
			out = append(out, code)
		}
	}
	return out
}

func (a *aliases) diagnose(r traffic.Record, d *Diagnosis) object {
	if d == nil {
		d = &Diagnosis{}
	}
	facts := codes(d.Facts, "request_observed", "entry_observed", "dns_failed", "exit_selected", "route_mismatch",
		"response_observed", "delivery_confirmed", "loop_observed", "system_rejected", "session_expired")
	hypotheses := codes(d.Hypotheses, "bypass", "reuse", "forwarding", "dns", "exit", "target", "return_path", "delivery")
	unknowns := codes(d.Unknowns, "entry", "dns", "route", "expectation", "exit", "target", "return_path", "delivery", "cause")
	next := codes(d.Next, "check_scope", "check_dns", "check_exit", "compare_rules", "check_delivery", "check_authorization", "ask_user_to_retest")
	if r.State == traffic.Failed {
		facts = append(facts, "failure_recorded")
		if f := failure(r.Reason); f != "unknown" {
			facts = append(facts, f)
		}
	}
	if !r.FirstReturn.IsZero() || r.Down > 0 {
		facts = append(facts, "return_bytes_sampled")
	}
	if r.Rule != "" {
		facts = append(facts, "rule_reported")
	}
	if len(unknowns) == 0 && r.State == traffic.Failed {
		unknowns = append(unknowns, "cause")
	}
	if len(next) == 0 {
		next = append(next, "check_scope")
	}
	return object{
		"connection_id": a.id("connection", r.ID), "config_version": a.id("version", r.Version),
		"source": "existing_evidence", "facts": facts, "hypotheses": hypotheses,
		"unknowns": unknowns, "suggestions_only": next,
	}
}

type definition struct {
	meaning, protocol, impact, values string
}

// These are field semantics, not guesses about a particular core's defaults.
// Only recognized scalar values can cross the boundary.
var fields = map[string]definition{
	"mixed-port":                 {"本机混合代理监听端口", "HTTP / SOCKS", "使用旧端口的应用需要调整代理地址", "port"},
	"port":                       {"本机 HTTP 代理监听端口", "HTTP", "影响使用此 HTTP 入口的应用", "port"},
	"socks-port":                 {"本机 SOCKS 监听端口", "SOCKS", "影响使用此 SOCKS 入口的应用", "port"},
	"allow-lan":                  {"允许本机以外的设备连接代理入口", "入站", "可能扩大监听范围，需另查绑定地址和防火墙", "true|false"},
	"mode":                       {"选择内核处理流量的方式", "分流", "改变新连接是否按规则选择出口", "rule|global|direct"},
	"rules":                      {"按顺序判断匹配条件", "分流", "移动规则可能改变后续目标命中的出口", "ordered_list"},
	"tun.enable":                 {"启用内核虚拟网卡入口", "TUN", "影响接管范围，系统权限与路由需另行确认", "true|false"},
	"tun.stack":                  {"选择虚拟网卡协议栈", "TUN", "影响虚拟网卡的协议处理路径", "system|gvisor|mixed"},
	"dns.enable":                 {"启用内核 DNS 处理", "DNS", "影响经内核解析的查询", "true|false"},
	"dns.enhanced-mode":          {"选择 DNS 增强模式", "DNS", "影响域名与目标地址的映射", "fake-ip|redir-host"},
	"proxies[].port":             {"代理服务器端口", "代理出站", "改变连接代理服务器所用端口，目标服务端口不变", "port"},
	"proxies[].type":             {"代理节点使用的传输协议", "代理出站", "协议需要与服务端及认证参数匹配", "trojan|socks5|http|ss|vmess|vless|hysteria2|tuic"},
	"proxies[].tls":              {"为代理连接启用 TLS", "TLS", "改变与代理服务器的握手要求", "true|false"},
	"proxies[].skip-cert-verify": {"跳过代理服务器证书校验", "TLS", "启用后无法可靠验证代理服务器身份", "true|false"},
}

func scalar(d definition, v string) string {
	switch d.values {
	case "port":
		if v == "0" {
			return "0"
		}
		return port(v)
	case "", "ordered_list":
		return "withheld"
	default:
		return word(v, strings.Split(d.values, "|")...)
	}
}

func (a *aliases) field(f Field) object {
	d, ok := fields[f.Name]
	name := f.Name
	if !ok {
		name = a.id("field", name)
		d.meaning = "缺少此字段的本地解释"
	}
	version := kernelVersion(f.KernelVersion)
	support, fallback := "unverified", "unknown"
	if ok && version != "unknown" && f.Supported != nil {
		support = "unsupported"
		if *f.Supported {
			support = "supported"
			if f.Default != "" {
				fallback = scalar(d, f.Default)
			}
		}
	}
	return object{
		"field": name, "source": a.source(f.Source), "line": f.Line, "config_version": a.id("version", f.ConfigVersion),
		"kernel_version": version, "meaning": d.meaning,
		"effective": scalar(d, f.Value), "value_kind": d.values, "protocol": d.protocol, "impact": d.impact,
		"default": fallback, "version_support": support,
	}
}

func (a *aliases) candidate(c Change) object {
	d, known := fields[c.Field]
	if !known {
		return nil
	}
	diff := object{"field": c.Field, "line": c.Line}
	if c.Field == "rules" {
		if c.From < 1 || c.To < 1 || c.From == c.To {
			return nil
		}
		diff["from_order"], diff["to_order"] = c.From, c.To
	} else {
		before, after := scalar(d, c.Before), scalar(d, c.After)
		if before == after || before == "unknown" || after == "unknown" {
			return nil
		}
		diff["before"], diff["after"] = before, after
	}
	impacts := []object{}
	for _, i := range c.Impacts[:min(len(c.Impacts), 32)] {
		impacts = append(impacts, object{"target": a.host(i.Target),
			"before": a.outbound(i.Before), "after": a.outbound(i.After)})
	}
	return object{
		"base_version": a.id("version", c.BaseVersion), "state": "candidate", "applied": false,
		"requires_review": true, "diff": diff, "impact": d.impact, "predictions": impacts,
		"truncated": len(c.Impacts) > len(impacts),
	}
}
