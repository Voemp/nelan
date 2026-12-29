package profile

import (
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

func absent(n *yaml.Node) bool { return n == nil || n.Tag == "!!null" }

func (d *Document) collection(path string, kind yaml.Kind) ([]*yaml.Node, error) {
	n := d.node(path)
	if absent(n) {
		return nil, nil
	}
	if n.Kind != kind {
		if kind == yaml.MappingNode {
			return nil, invalid(n, path, "必须是映射")
		}
		return nil, invalid(n, path, "必须是列表")
	}
	return n.Content, nil
}

func readPort(n *yaml.Node, path string) (int, error) {
	if absent(n) {
		return 0, nil
	}
	var port int
	if n.Kind != yaml.ScalarNode || n.Tag != "!!int" || n.Decode(&port) != nil || port < 0 || port > 65535 {
		return 0, invalid(n, path, "端口必须是 0 到 65535 的整数")
	}
	return port, nil
}

func readBool(n *yaml.Node, path string) (bool, error) {
	if absent(n) {
		return false, nil
	}
	var flag bool
	if n.Kind != yaml.ScalarNode || n.Decode(&flag) != nil {
		return false, invalid(n, path, "必须是布尔值")
	}
	return flag, nil
}

// Separate namespaces prevent a rule provider from satisfying a missing proxy
// with the same name. An empty source denotes a non-recursive reference.
const (
	outbound = "out:"
	provider = "provider:"
	ruleSet  = "ruleset:"
	subRule  = "sub:"
)

type edge struct{ to, path string }
type graph map[string][]edge

func (g graph) link(from, to, path string) {
	g[from] = append(g[from], edge{to, path})
}

func (g graph) check(d *Document) error {
	state := make(map[string]byte)
	var visit func(string) error
	visit = func(name string) error {
		state[name] = 1
		for _, e := range g[name] {
			if _, ok := g[e.to]; !ok {
				return invalid(d.node(e.path), e.path, "引用的对象不存在")
			}
			switch state[e.to] {
			case 1:
				return invalid(d.node(e.path), e.path, "存在循环引用")
			case 0:
				if err := visit(e.to); err != nil {
					return err
				}
			}
		}
		state[name] = 2
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(g)) {
		if state[name] == 0 {
			if err := visit(name); err != nil {
				return err
			}
		}
	}
	return nil
}

func (d *Document) validate() error {
	var err error
	for _, path := range []string{"mixed-port", "port", "socks-port", "redir-port", "tproxy-port"} {
		port, err := readPort(d.node(path), path)
		if err != nil {
			return err
		}
		if path == "mixed-port" {
			d.MixedPort = port
		}
	}
	for _, key := range []string{"tun", "dns"} {
		if _, err := d.collection(key, yaml.MappingNode); err != nil {
			return err
		}
	}
	if d.Tun, err = readBool(d.node("tun.enable"), "tun.enable"); err != nil {
		return err
	}
	for _, path := range []string{"dns.enable", "allow-lan", "ipv6"} {
		if _, err := readBool(d.node(path), path); err != nil {
			return err
		}
	}
	g := make(graph)
	for _, name := range []string{"DIRECT", "REJECT", "REJECT-DROP", "PASS", "PASS-RULE", "COMPATIBLE"} {
		g[outbound+name] = nil
	}
	for _, section := range []string{"proxies", "proxy-groups"} {
		nodes, err := d.collection(section, yaml.SequenceNode)
		if err != nil {
			return err
		}
		for i, n := range nodes {
			path := item(section, i)
			if n.Kind != yaml.MappingNode {
				return invalid(n, path, "必须是映射")
			}
			name, kind := value(lookup(n, "name")), value(lookup(n, "type"))
			if strings.TrimSpace(name) == "" || strings.TrimSpace(kind) == "" {
				return invalid(n, path, "缺少名称或类型")
			}
			key := outbound + name
			if _, exists := g[key]; exists {
				return invalid(lookup(n, "name"), path+".name", "节点或组重名")
			}
			g[key] = nil
			if dialer := lookup(n, "dialer-proxy"); !absent(dialer) && dialer.Kind != yaml.ScalarNode {
				return invalid(dialer, path+".dialer-proxy", "拨号代理必须是名称")
			}
			if via := value(lookup(n, "dialer-proxy")); via != "" {
				g.link(key, outbound+via, path+".dialer-proxy")
			}
			loc, _ := d.Locate(path)
			if section == "proxies" {
				if server := lookup(n, "server"); !absent(server) && server.Kind != yaml.ScalarNode {
					return invalid(server, path+".server", "服务器地址必须是标量")
				}
				var port int
				if v := lookup(n, "port"); !absent(v) {
					// Proxy decoders commonly accept quoted decimal ports.
					if v.Tag == "!!str" {
						port, err = strconv.Atoi(v.Value)
					} else {
						port, err = readPort(v, path+".port")
					}
					if err != nil || port < 0 || port > 65535 {
						return invalid(v, path+".port", "节点端口无效")
					}
				}
				d.Proxies = append(d.Proxies, Proxy{Location: loc, Name: name, Type: kind,
					Server: value(lookup(n, "server")), Port: port, DialerProxy: value(lookup(n, "dialer-proxy"))})
				continue
			}
			group := Group{Location: loc, Name: name, Type: kind}
			group.Members, err = d.members(path+".proxies", key, outbound, g)
			if err != nil {
				return err
			}
			group.Use, err = d.members(path+".use", key, provider, g)
			if err != nil {
				return err
			}
			for _, option := range []struct {
				key  string
				flag *bool
			}{
				{"include-all", &group.IncludeAll},
				{"include-all-proxies", &group.IncludeAllProxies},
				{"include-all-providers", &group.IncludeAllProviders},
			} {
				*option.flag, err = readBool(lookup(n, option.key), path+"."+option.key)
				if err != nil {
					return err
				}
			}
			if fallback := value(lookup(n, "empty-fallback")); fallback != "" {
				g.link(key, outbound+fallback, path+".empty-fallback")
			}
			d.Groups = append(d.Groups, group)
		}
	}
	// GLOBAL is built in but can be explicitly customized.
	if _, ok := g[outbound+"GLOBAL"]; !ok {
		g[outbound+"GLOBAL"] = nil
	}
	for _, section := range []string{"proxy-providers", "rule-providers", "sub-rules"} {
		nodes, err := d.collection(section, yaml.MappingNode)
		if err != nil {
			return err
		}
		for i := 0; i < len(nodes); i += 2 {
			name, n := nodes[i].Value, nodes[i+1]
			path := child(section, name)
			if section == "sub-rules" {
				key := subRule + name
				g[key] = nil
				if _, err := d.rules(path, key, g); err != nil {
					return err
				}
				continue
			}
			if n.Kind != yaml.MappingNode {
				return invalid(n, section, "提供方必须是映射")
			}
			key := provider + name
			if section == "rule-providers" {
				key = ruleSet + name
			}
			g[key] = nil
			if via := value(d.node(path + ".proxy")); via != "" {
				g.link("", outbound+via, path+".proxy")
			}
			if via := value(d.node(path + ".override.dialer-proxy")); via != "" {
				g.link(key, outbound+via, path+".override.dialer-proxy")
			}
		}
	}
	if d.Rules, err = d.rules("rules", "", g); err != nil {
		return err
	}
	if err = d.inboundReferences(g); err != nil {
		return err
	}
	return g.check(d)
}

func (d *Document) inboundReferences(g graph) error {
	listeners, err := d.collection("listeners", yaml.SequenceNode)
	if err != nil {
		return err
	}
	for i, n := range listeners {
		path := item("listeners", i)
		if n.Kind != yaml.MappingNode {
			return invalid(n, path, "监听器必须是映射")
		}
		if via := value(lookup(n, "proxy")); via != "" {
			g.link("", outbound+via, path+".proxy")
		}
		// A missing listener.rule intentionally falls back to the main rules.
	}
	for _, path := range []string{"dns.nameserver-policy", "dns.proxy-server-nameserver-policy"} {
		policy, err := d.collection(path, yaml.MappingNode)
		if err != nil {
			return err
		}
		for i := 0; i < len(policy); i += 2 {
			key, names, ok := strings.Cut(policy[i].Value, ":")
			if !ok || !strings.EqualFold(key, "rule-set") {
				continue
			}
			for _, name := range strings.Split(names, ",") {
				g.link("", ruleSet+strings.TrimSpace(name), child(path, policy[i].Value))
			}
		}
	}
	if value(d.node("dns.fake-ip-filter-mode")) == "rule" {
		filters, err := d.collection("dns.fake-ip-filter", yaml.SequenceNode)
		if err != nil {
			return err
		}
		for i, n := range filters {
			parts := strings.SplitN(value(n), ",", 3)
			if len(parts) == 3 && strings.EqualFold(strings.TrimSpace(parts[0]), "rule-set") {
				g.link("", ruleSet+strings.TrimSpace(parts[1]), item("dns.fake-ip-filter", i))
			}
		}
	}
	return nil
}

func (d *Document) members(path, source, prefix string, g graph) ([]Member, error) {
	nodes, err := d.collection(path, yaml.SequenceNode)
	if err != nil {
		return nil, err
	}
	var result []Member
	for i, n := range nodes {
		p := item(path, i)
		if n.Kind != yaml.ScalarNode || strings.TrimSpace(value(n)) == "" {
			return nil, invalid(n, p, "成员名不能为空")
		}
		loc, _ := d.Locate(p)
		result = append(result, Member{Location: loc, Name: n.Value})
		g.link(source, prefix+n.Value, p)
	}
	return result, nil
}

var nestedRuleSet = regexp.MustCompile(`(?i)\(\s*RULE-SET\s*,\s*([^,)]+)`)

// Parse just the envelope of a rule. Parenthesized conditions and regexps
// may contain commas. The core remains responsible for the matcher grammar.
func (d *Document) rules(path, source string, g graph) ([]Rule, error) {
	nodes, err := d.collection(path, yaml.SequenceNode)
	if err != nil {
		return nil, err
	}
	var result []Rule
	for i, n := range nodes {
		p := item(path, i)
		loc, _ := d.Locate(p)
		r := Rule{Location: loc, Raw: n.Value}
		parts := strings.Split(n.Value, ",")
		for i, s := range parts {
			parts[i] = strings.TrimSpace(s)
		}
		r.Type = strings.ToUpper(parts[0])
		idx := len(parts) - 1
		for idx > 2 && (parts[idx] == "no-resolve" || parts[idx] == "src") {
			idx--
		}
		catchAll := r.Type == "MATCH" || r.Type == "FINAL"
		if n.Kind != yaml.ScalarNode || r.Type == "" || idx < 1 || !catchAll && idx < 2 || parts[idx] == "" {
			return nil, invalid(n, p, "规则格式无效或缺少目标")
		}
		r.Payload = strings.Join(parts[1:idx], ",")
		if !catchAll && r.Payload == "" {
			return nil, invalid(n, p, "规则条件不能为空")
		}
		r.Target = parts[idx]
		r.Params = parts[idx+1:]
		if r.Type == "SUB-RULE" {
			g.link(source, subRule+r.Target, p)
		} else {
			g.link(source, outbound+r.Target, p)
		}
		switch r.Type {
		case "RULE-SET":
			g.link(source, ruleSet+r.Payload, p)
		case "AND", "OR", "NOT", "SUB-RULE":
			for _, m := range nestedRuleSet.FindAllStringSubmatch(r.Payload, -1) {
				g.link(source, ruleSet+strings.TrimSpace(m[1]), p)
			}
		}
		result = append(result, r)
	}
	return result, nil
}
