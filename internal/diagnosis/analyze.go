// Package diagnosis interprets one selected piece of evidence at a time.
// Analysis and verification do no I/O. The local observer is separately gated
// by an explicit, expiring grant and never starts from a report.
package diagnosis

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"nelan/internal/traffic"
)

// Source describes the evidence behind a report. An absent field is unknown.
// At is a controller sample time if the start time is unavailable.
type Source struct {
	Kind, Device, ID, Version string
	At                        time.Time
}

type Route struct {
	Rule, Group, Node, Expected string
	// Path lists the reported chain in traversal order, including nested groups.
	Path    string
	Verdict string
}

const (
	NoExpectation = "未设预期"
	RouteUnknown  = "命中证据不足"
	RouteMatches  = "符合预期"
	RouteDiffers  = "与预期不同"

	ResponseUnknown = "目标响应未证实"
	ReturnObserved  = "内核记录到回传，原应用接收情况未知"
	ConnectedOnly   = "已建连，目标响应未证实"
	Responded       = "已收到目标响应"
)

// Report separates observed facts from possible explanations. Text generated
// here contains no interpolated log data. Source and Route are local metadata
// which callers must redact separately before sharing.
type Report struct {
	Source                                    Source
	Route                                     Route
	Reachability, LastConfirmed, FirstFailure string
	Facts, Hypotheses, Unknowns, Next         []string
	Experiment                                string
	Codes                                     Codes
}

// Codes is the fixed vocabulary for a separately reviewed, redacted tool
// result. Only codes derived from this record are included, never free text.
type Codes struct {
	Facts, Hypotheses, Unknowns, Next []string
}

func source(r traffic.Record) Source {
	return Source{Kind: "内核连接记录", Device: r.Device, ID: r.ID, Version: r.Version, At: r.Time()}
}

func route(r traffic.Record, expected string) Route {
	v := Route{Group: r.Group(), Node: r.Node(), Expected: strings.TrimSpace(expected)}
	if len(r.Chain) > 0 {
		chain := slices.Clone(r.Chain)
		slices.Reverse(chain)
		for i, name := range chain {
			chain[i] = cmp.Or(name, "未知")
		}
		v.Path = strings.Join(chain, "  →  ")
	}
	if r.Rule != "" {
		v.Rule = r.Match()
	}
	switch {
	case v.Expected == "":
		v.Verdict = NoExpectation
	case r.Touches(v.Expected):
		v.Verdict = RouteMatches
	case v.Node == "" || slices.Contains(r.Chain, ""):
		v.Verdict = RouteUnknown
	default:
		v.Verdict = RouteDiffers
	}
	return v
}

// Analyze reads historical controller evidence only. In particular it never
// substitutes the current config for a missing historical version or a policy
// forecast for the actual chain.
func Analyze(r traffic.Record, expected string) Report {
	p := Report{
		Source: source(r), Route: route(r, expected), Reachability: ResponseUnknown,
		Experiment: "保持原应用、设备、目标和业务阶段不变，仅对照一项差异，再重试原操作一次。",
	}
	if r.ID == "" {
		p.Route = route(traffic.Record{}, expected)
		p.Codes.Unknowns = []string{"entry", "route", "target"}
		p.Codes.Next = []string{"check_scope"}
		p.Unknowns = []string{"未取得所选连接，无法确认入口、分流和响应。"}
		p.Next = []string{"从连接列表重新选择记录，或选择正在运行的本机应用。"}
		return p
	}
	p.LastConfirmed = "内核已记录这次连接或尝试"
	p.Codes.Facts = []string{"request_observed"}
	p.Codes.Unknowns = []string{"delivery"}
	p.Facts = append(p.Facts, p.LastConfirmed)
	if r.Entry != "" {
		p.LastConfirmed = "内核已记录入口"
		p.Codes.Facts = append(p.Codes.Facts, "entry_observed")
	} else {
		p.Codes.Unknowns = append(p.Codes.Unknowns, "entry")
		p.Unknowns = append(p.Unknowns, "入口未记录，无法确认应用使用的接管方式。")
	}
	if r.Version == "" {
		p.Unknowns = append(p.Unknowns, "生效版本未知，不能按当前配置还原历史规则顺序。")
	}
	if r.Device == "" {
		p.Unknowns = append(p.Unknowns, "执行设备未记录。")
	}
	p.Unknowns = append(p.Unknowns, "仅凭这一端的记录无法确认另一台设备的收发或原应用已收到响应。")
	if p.Route.Rule != "" {
		p.LastConfirmed = "内核已记录命中规则"
	} else {
		p.Codes.Unknowns = append(p.Codes.Unknowns, "route")
		p.Unknowns = append(p.Unknowns, "缺少实际命中规则。")
	}
	if p.Route.Node != "" {
		p.LastConfirmed = "内核已选择出口"
		p.Codes.Facts = append(p.Codes.Facts, "exit_selected")
		p.Facts = append(p.Facts, "已记录出口选择，选中出口本身不能证明目标可达。")
	} else {
		p.Codes.Unknowns = append(p.Codes.Unknowns, "exit")
		p.Unknowns = append(p.Unknowns, "缺少实际出口链。")
	}
	switch p.Route.Verdict {
	case NoExpectation:
		p.Codes.Unknowns = append(p.Codes.Unknowns, "expectation")
		p.Unknowns = append(p.Unknowns, "尚未表达预期，不能判定分流有误。")
	case RouteDiffers:
		p.Codes.Facts = append(p.Codes.Facts, "route_mismatch")
		p.Codes.Next = append(p.Codes.Next, "compare_rules")
		p.Facts = append(p.Facts, "实际出口链未包含预期项。")
		p.Hypotheses = append(p.Hypotheses, "可能有更靠前的规则命中，或预期条件未满足。")
		p.Next = append(p.Next, "核对当时版本的规则顺序和适用条件，预览同一目标的前后命中。")
		p.Experiment = "只比较一项规则调整的影响，保持应用、目标和其他策略不变。确认后用新连接分别验证命中与响应。"
	case RouteMatches:
		p.Facts = append(p.Facts, "实际出口链包含预期项。")
	}
	if r.Up > 0 {
		p.LastConfirmed = "内核记录到上行流量"
		p.Facts = append(p.Facts, "上行计数不证明目标已收到。")
	}
	if r.Down > 0 || !r.FirstReturn.IsZero() {
		p.LastConfirmed = "内核记录到回传"
		p.Reachability = ReturnObserved
		p.Facts = append(p.Facts, "有回传记录，尚不能确认业务成功。")
	} else {
		p.Codes.Unknowns = append(p.Codes.Unknowns, "target", "return_path")
		p.Unknowns = append(p.Unknowns, "无回传证据，可能仍在等待、采样遗漏或请求失败。")
	}
	if r.State == traffic.Failed {
		p.failure(r.Reason)
	} else if len(p.Next) == 0 {
		p.Codes.Next = append(p.Codes.Next, "check_delivery")
		p.Next = append(p.Next, "核对原应用同一操作的结果、返回记录和设备交付情况。")
	}
	return p
}

// Reasons can contain hostnames, application text and credentials. Only
// classify known error signatures and never echo arbitrary text into advice.
func (p *Report) failure(reason string) {
	s := strings.ToLower(strings.TrimSpace(reason))
	timeout := s == "timeout" || strings.HasSuffix(s, "i/o timeout") || strings.HasSuffix(s, "timed out") ||
		strings.HasSuffix(s, "deadline exceeded") || strings.HasSuffix(s, "超时")
	dnsTimeout := s == "dns timeout" || strings.HasSuffix(s, "解析超时") ||
		timeout && (strings.HasPrefix(s, "lookup ") || strings.Contains(s, ": lookup "))
	switch {
	case dnsTimeout, s == "dns", s == "nxdomain", strings.HasSuffix(s, "no such host"),
		strings.HasSuffix(s, "dns resolve failed"), strings.HasSuffix(s, "解析失败"):
		p.FirstFailure = "域名解析失败"
		if dnsTimeout {
			p.FirstFailure = "域名解析超时"
		}
		p.Codes.Facts = append(p.Codes.Facts, "dns_failed")
		p.Codes.Unknowns = append(p.Codes.Unknowns, "dns")
		p.Codes.Next = append(p.Codes.Next, "check_dns")
		p.Unknowns = append(p.Unknowns, "解析器、查询对象和缓存来源需另行核实。")
		p.Next = append(p.Next, "在执行设备核对同一目标的解析来源、缓存和 DNS 策略。")
	case timeout:
		p.FirstFailure = "超时"
		p.Codes.Unknowns = append(p.Codes.Unknowns, "cause")
		p.Codes.Hypotheses = append(p.Codes.Hypotheses, "dns", "exit", "target")
		p.Codes.Next = append(p.Codes.Next, "ask_user_to_retest")
		if strings.HasPrefix(s, "dial tcp ") || s == "连接超时" || s == "建连超时" {
			p.FirstFailure = "建连超时"
		} else {
			p.Unknowns = append(p.Unknowns, "超时发生在哪一段尚未确认。")
		}
		p.Hypotheses = append(p.Hypotheses, "解析、出口链路或目标响应都可能影响耗时，无法据此认定服务器宕机。")
		p.Next = append(p.Next, "先核对最后一处记录，再确认是否对同一目标复测一次。节点测速无法验证原目标。")
	case s == "refused", strings.HasSuffix(s, "connection refused"), strings.HasSuffix(s, "连接被拒绝"):
		p.FirstFailure = "连接被拒绝"
		p.Codes.Unknowns = append(p.Codes.Unknowns, "cause")
		p.Codes.Next = append(p.Codes.Next, "check_scope")
		p.Unknowns = append(p.Unknowns, "拒绝发生的位置和执行者未知。")
		p.Next = append(p.Next, "核对目标端口、监听地址族和同一次连接的系统拒绝事件。")
	case s == "安全接入会话失效" || s == "access session expired":
		p.FirstFailure = "安全接入会话失效"
		p.Codes.Facts = append(p.Codes.Facts, "session_expired")
		p.Codes.Next = []string{"check_authorization"}
		p.Next = []string{"在原设备重新认证，保留受保护目标的限制，禁止回落到普通出口。"}
		p.Experiment = "只恢复原会话后验证原操作。资源未变化时无需修改 YAML。"
	default:
		switch s {
		case "unreachable", "目标不可达":
			p.FirstFailure = "内核报告目标不可达"
		case "reset", "连接被重置":
			p.FirstFailure = "连接被重置"
		case "dial", "拨号失败":
			p.FirstFailure = "拨号失败"
		default:
			p.FirstFailure = "内核报告连接失败"
		}
		p.Codes.Unknowns = append(p.Codes.Unknowns, "cause")
		p.Codes.Next = append(p.Codes.Next, "check_exit")
		p.Unknowns = append(p.Unknowns, "没有足以定位故障原因的关联证据。")
		p.Next = append(p.Next, "查看同一连接的时序和原应用报错，先确认最早出现错误的位置。")
	}
	p.Facts = append(p.Facts, p.FirstFailure)
}

// CheckResult is evidence returned by the caller's explicitly approved check.
// Only supply Record for a newly correlated connection. A TCP connect (or a
// proxy's success reply) is not an application-level target response.
type CheckResult struct {
	Record               traffic.Record
	Connected, Responded bool
}

// Verification refers to the new check, never the historical connection.
type Verification struct {
	Source       Source
	Route        Route
	Reachability string
	From         string
	At           time.Time
}

// Verify deliberately accepts no list to search by host, process or time.
// A missing, old or unrelated record cannot prove which rule the check hit.
func Verify(original traffic.Record, expected string, result CheckResult) Verification {
	r := result.Record
	v := Verification{Route: route(traffic.Record{}, expected), Reachability: ResponseUnknown}
	target := cmp.Or(original.Host, original.IP)
	if r.ID != "" && r.ID != original.ID && target != "" && original.Port != "" &&
		strings.EqualFold(target, cmp.Or(r.Host, r.IP)) && r.Port == original.Port &&
		original.Network != "" && strings.EqualFold(r.Network, original.Network) &&
		(original.Time().IsZero() || r.Time().After(original.Time())) {
		v.Source, v.Route = source(r), route(r, expected)
	}
	switch {
	case result.Responded:
		v.Reachability = Responded
	case result.Connected:
		v.Reachability = ConnectedOnly
	}
	return v
}
