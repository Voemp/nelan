package profile

import (
	"fmt"
	"net/url"
	"strings"

	"gopkg.in/yaml.v3"
)

func (b *dependencyBuilder) dns() {
	if absent(b.doc.node("dns")) {
		return
	}
	state := map[string]string{"true": "已启用", "false": "已停用"}[b.doc.PublicSetting("dns.enable")]
	root := b.add("dns", "DNS", state, b.loc("dns"))
	respect, _ := readBool(b.doc.node("dns.respect-rules"), "dns.respect-rules")
	if respect {
		b.mainRules(root, "respect-rules", b.loc("dns.respect-rules"))
	}
	proxyNS, _ := b.doc.collection("dns.proxy-server-nameserver", yaml.SequenceNode)
	if len(proxyNS) == 0 {
		if respect {
			b.link(root, -1, "proxy-server-nameserver", b.loc("dns.respect-rules"), 0).Problem = "缺少节点域名解析器"
		}
		if policy, _ := b.doc.collection("dns.proxy-server-nameserver-policy", yaml.MappingNode); len(policy) > 0 {
			b.link(root, -1, "proxy-server-nameserver", b.loc("dns.proxy-server-nameserver-policy"), 0).Problem = "缺少节点域名解析器"
		}
	}
	for _, field := range []string{"nameserver", "fallback", "default-nameserver", "proxy-server-nameserver", "direct-nameserver"} {
		b.resolvers(root, field, "dns."+field)
	}
	for _, field := range []string{"nameserver-policy", "proxy-server-nameserver-policy"} {
		path := "dns." + field
		policies, _ := b.doc.collection(path, yaml.MappingNode)
		for i := 0; i < len(policies); i += 2 {
			key := policies[i].Value
			p := child(path, key)
			pos := i/2 + 1
			id := b.add("dns", fmt.Sprintf("%s %d", field, pos), "", b.loc(p))
			b.link(root, id, field, b.loc(p), pos)
			prefix, names, _ := strings.Cut(key, ":")
			if strings.EqualFold(prefix, "rule-set") {
				for j, name := range strings.Split(names, ",") {
					b.ref(id, "RULE-SET", ruleSet, strings.TrimSpace(name), b.loc(p), j+1)
				}
			}
			// One policy can have many rulesets and many resolvers. Connect
			// each once to the policy, never materialize their product.
			if v := policies[i+1]; v.Kind == yaml.ScalarNode {
				b.dnsRoute(id, v, b.loc(p))
			} else {
				b.resolvers(id, "nameserver", p)
			}
		}
	}
	if value(b.doc.node("dns.fake-ip-filter-mode")) == "rule" {
		filters, _ := b.doc.collection("dns.fake-ip-filter", yaml.SequenceNode)
		for i, filter := range filters {
			p := strings.SplitN(value(filter), ",", 3)
			if len(p) == 3 && strings.EqualFold(strings.TrimSpace(p[0]), "RULE-SET") {
				b.ref(root, "fake-ip-filter", ruleSet, strings.TrimSpace(p[1]), b.loc(item("dns.fake-ip-filter", i)), i+1)
			}
		}
	}
}

func (b *dependencyBuilder) mainRules(id int, field string, loc Location) {
	main, ok := b.named["rules"]
	if !ok {
		if absent(b.doc.node("rules")) {
			b.link(id, -1, field, loc, 0).Problem = "本文件未声明主规则"
			return
		}
		main = b.add("rules", "主规则", "", b.loc("rules"))
		b.named["rules"] = main
	}
	b.link(id, main, field, loc, 0)
}

func (b *dependencyBuilder) resolvers(parent int, field, path string) {
	n := b.doc.node(path)
	if absent(n) {
		return
	}
	if n.Kind == yaml.ScalarNode {
		b.resolver(parent, field, n, b.loc(path), 1)
	} else if n.Kind == yaml.SequenceNode {
		for i, v := range n.Content {
			b.resolver(parent, field, v, b.loc(item(path, i)), i+1)
		}
	}
}

func (b *dependencyBuilder) resolver(parent int, field string, n *yaml.Node, loc Location, pos int) {
	name := fmt.Sprintf("%s %d", field, pos)
	if b.Nodes[parent].Path != "dns" {
		name = fmt.Sprintf("%s · 上游 %d", b.Nodes[parent].Name, pos)
	}
	id := b.add("dns", name, "", loc)
	b.link(parent, id, field, loc, pos)
	b.dnsRoute(id, n, loc)
}

func (b *dependencyBuilder) dnsRoute(id int, n *yaml.Node, loc Location) {
	if n.Kind != yaml.ScalarNode || value(n) == "" {
		b.link(id, -1, "nameserver", loc, 0).Problem = "解析器声明无法识别"
		return
	}
	if scheme, _, explicit := strings.Cut(n.Value, "://"); explicit {
		switch strings.ToLower(scheme) {
		case "system", "dhcp", "rcode":
			// These resolvers don't use the DNS dialer.
			return
		case "ts", "tailscale", "et", "easytier":
			// Overlay resolvers name the providing node in the host, not
			// in the fragment. Never project an unrecognized host as a label.
			u, err := url.Parse(n.Value)
			if err != nil || u.Host == "" {
				b.link(id, -1, "nameserver", loc, 0).Problem = "解析器节点无法识别"
				return
			}
			b.ref(id, strings.ToLower(scheme), outbound, u.Host, loc, 0)
			return
		case "udp", "tcp", "tls", "https", "http", "quic":
		default:
			// An unknown extension may use # for something else entirely.
			return
		}
	}
	// Mihomo treats the last bare fragment component as a proxy or interface.
	// key=value options, the endpoint and unknown interface names stay private.
	_, fragment, ok := strings.Cut(n.Value, "#")
	if !ok {
		return
	}
	fragment, err := url.PathUnescape(fragment)
	if err != nil {
		b.link(id, -1, "#proxy", loc, 0).Problem = "解析器参数无法识别"
		return
	}
	var via string
	for part := range strings.SplitSeq(fragment, "&") {
		if !strings.Contains(part, "=") {
			via = part
		}
	}
	if via == "RULES" {
		b.mainRules(id, "#RULES", loc)
	} else if via != "" {
		r := b.ref(id, "#proxy", outbound, via, loc, 0)
		if r.To < 0 {
			r.Problem = "未匹配出口，可能指定了网卡"
		}
	}
}
