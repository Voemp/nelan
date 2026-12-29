package policy

import (
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

func builtin(name string) bool {
	switch name {
	case "DIRECT", "REJECT", "REJECT-DROP", "PASS", "PASS-RULE", "GLOBAL", "COMPATIBLE":
		return true
	}
	return false
}

// Targets is for editing rule destinations in original group and proxy order.
func (p *Policy) Targets() []string {
	out := []string{"DIRECT", "REJECT", "REJECT-DROP", "PASS"}
	for _, g := range p.Groups {
		out = append(out, g.Name)
	}
	for _, n := range p.Proxies {
		out = append(out, n.Name)
	}
	return out
}

func proxyUDP(tp string, m map[string]*yaml.Node) (bool, bool) {
	switch tp {
	case "tuic", "hysteria", "hysteria2", "direct", "reject", "dns":
		return true, true
	case "http":
		return false, true
	case "ss", "ssr", "socks5", "vmess", "vless", "trojan", "wireguard":
		switch strings.ToLower(value(m["udp"])) {
		case "true":
			return true, true
		case "false", "":
			return false, true
		}
	}
	return false, false
}

// A group can be selected with certainty when every possible choice accepts
// the request. A mixed UDP group, PASS member or missing choice stays unknown.
type resolver struct {
	p       *Policy
	network string
	choices map[string]string
	cache   map[string]verdict
}

func newResolver(p *Policy, network string, choices map[string]string) resolver {
	return resolver{p: p, network: network, choices: choices, cache: make(map[string]verdict)}
}

func (a *resolver) check(name string) verdict {
	switch name {
	case "PASS":
		return exclude("PASS 继续匹配")
	case "DIRECT", "REJECT", "REJECT-DROP":
		return verdict{yes, ""}
	}
	if v, ok := a.cache[name]; ok {
		return v
	}
	a.cache[name] = undecided("策略组存在循环引用")
	v := a.resolve(name)
	a.cache[name] = v
	return v
}

func (a *resolver) resolve(name string) verdict {
	d := a.p.definitions[name]
	if n := d.proxy; n != nil {
		if n.Type == "pass" {
			return exclude("节点要求继续匹配")
		}
		if n.Type == "rematch" {
			return undecided("需要内核重新匹配")
		}
		if a.network == "TCP" {
			return verdict{yes, ""}
		}
		if !n.udpKnown {
			return undecided("无法确认节点的 UDP 能力")
		}
		if !n.UDP {
			if a.network == "" {
				return undecided("需要协议判断节点是否适用")
			}
			return exclude("节点不支持 UDP")
		}
		return verdict{yes, ""}
	}
	g := d.group
	if g == nil {
		if builtin(name) {
			return undecided("需要内核运行时策略")
		}
		return undecided("找不到策略定义 " + name)
	}
	if g.DisableUDP {
		if a.network == "UDP" {
			return exclude("策略组已禁用 UDP")
		}
		if a.network == "" {
			return undecided("需要协议判断策略组是否适用")
		}
	}
	// load-balance advertises UDP at group level. Still inspect its
	// members for PASS, missing references and nested choices.
	if g.Type == "load-balance" && a.network != "TCP" {
		tcp := newResolver(a.p, "TCP", a.choices)
		return tcp.check(name)
	}
	if choice := a.choices[name]; choice != "" {
		if !slices.Contains(g.Members, choice) && !g.External {
			return undecided("运行时成员不在当前组内")
		}
		return a.check(choice)
	}
	if g.External || len(g.Members) == 0 {
		return undecided("缺少策略组的运行时成员")
	}
	first := a.check(g.Members[0])
	for _, m := range g.Members[1:] {
		if a.check(m).value != first.value {
			return undecided("需确认策略组 " + name + " 当前选中的节点")
		}
	}
	return first
}

func (p *Policy) path(name string, choices map[string]string) []string {
	path := []string{name}
	for len(path) <= len(p.Groups) {
		g := p.definitions[name].group
		if g == nil {
			break
		}
		choice := choices[name]
		if choice == "" && !g.External && len(g.Members) == 1 {
			choice = g.Members[0]
		}
		if choice == "" || !g.External && !slices.Contains(g.Members, choice) {
			break
		}
		path = append(path, choice)
		name = choice
	}
	return path
}
