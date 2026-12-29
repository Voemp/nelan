package configsync

import (
	"fmt"
	"net"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Environment contains only facts already available to the receiver. A nil
// inventory means unknown. No remote path is opened, URL fetched, interface
// changed, listener bound, plugin loaded or script executed during inspection.
type Environment struct {
	Paths, Interfaces, Plugins  map[string]bool
	BusyPorts                   map[int]bool
	KernelVersion, SourceKernel string
	Samples                     []string
}

type Finding struct {
	Category, Detail string
	Line             int
	Blocking         bool
}

type Preview struct {
	Raw      []byte
	Findings []Finding
	Impacts  []Impact
}

func (v *Preview) Blocked() bool {
	for _, f := range v.Findings {
		if f.Blocking {
			return true
		}
	}
	return false
}

// Preview recomputes dependencies against the selected result, not just the
// unfiltered upstream. It is a read-only input to the common review workflow.
func (p *Plan) Preview(current []byte, ids []int, env Environment) (*Preview, error) {
	raw, err := p.Candidate(current, ids)
	if err != nil {
		return nil, err
	}
	n, err := parse(raw)
	if err != nil {
		return nil, err
	}
	return &Preview{Raw: raw, Findings: inspect(n, env), Impacts: p.impacts(n, ids, env.Samples)}, nil
}

func Preflight(raw []byte, env Environment) ([]Finding, error) {
	root, err := parse(raw)
	if err != nil {
		return nil, err
	}
	return inspect(root, env), nil
}

type checks struct {
	env      Environment
	findings []Finding
	ports    map[int]int
}

func (c *checks) add(category, detail string, line int, blocking bool) {
	c.findings = append(c.findings, Finding{category, detail, line, blocking})
}

func inspect(root *yaml.Node, env Environment) []Finding {
	c := checks{env: env, ports: map[int]int{}}
	version := env.SourceKernel
	if version == "" {
		version = value(root, "kernel-version")
	}
	switch {
	case env.KernelVersion == "":
		c.add("内核版本", "本机版本未知，交由接收端内核校验", 0, false)
	case version == "":
		c.add("内核版本", "本机 "+displayName(env.KernelVersion)+"，上游版本未知", 0, false)
	case env.KernelVersion != version:
		c.add("内核版本", "上游 "+displayName(version)+"，本机 "+displayName(env.KernelVersion)+"，需核对字段支持", 0, false)
	}
	c.walk(root, "")
	c.dependencies(root)
	return c.findings
}

func (c *checks) inventory(category, kind string, n *yaml.Node, available map[string]bool) {
	if n.Value == "" {
		return
	}
	if available == nil {
		c.add(category, "请核对接收端的"+kind, n.Line, false)
	} else if !available[n.Value] {
		c.add(category, "接收端缺少"+kind, n.Line, true)
	}
}

func (c *checks) port(n *yaml.Node) {
	if n.Kind != yaml.ScalarNode {
		c.add("监听端口", "端口格式需手动核对", n.Line, true)
		return
	}
	v := n.Value
	if _, port, err := net.SplitHostPort(v); err == nil {
		v = port
	}
	p, err := strconv.Atoi(v)
	if err != nil || p < 0 || p > 65535 {
		c.add("监听端口", "监听地址或端口无效", n.Line, true)
		return
	}
	if p == 0 {
		return
	}
	switch {
	case c.env.BusyPorts[p]:
		c.add("监听端口", fmt.Sprintf("接收端端口 %d 已被占用", p), n.Line, true)
	case c.ports[p] != 0:
		c.add("监听端口", fmt.Sprintf("端口 %d 也出现在第 %d 行，请核对地址和协议", p, c.ports[p]), n.Line, false)
	case c.env.BusyPorts == nil:
		c.add("监听端口", fmt.Sprintf("需核对本机端口 %d 是否可用", p), n.Line, false)
	}
	c.ports[p] = n.Line
}

func (c *checks) walk(n *yaml.Node, parent string) {
	if n.Kind == yaml.SequenceNode {
		for _, child := range n.Content {
			c.walk(child, parent)
		}
		return
	}
	if n.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i < len(n.Content); i += 2 {
		k, v := n.Content[i].Value, n.Content[i+1]
		switch {
		case (parent == "" && (k == "port" || k == "mixed-port" || k == "socks-port" || k == "redir-port" || k == "tproxy-port" || k == "external-controller" || k == "external-controller-tls")) ||
			parent == "listeners" && k == "port" || parent == "dns" && k == "listen":
			c.port(v)
		case k == "interface-name" || (parent == "tun" && k == "device"):
			c.inventory("网卡", "网卡名称", v, c.env.Interfaces)
		case k == "plugin" || (k == "type" && (strings.EqualFold(v.Value, "atrust") || strings.EqualFold(v.Value, "easyconnect"))):
			c.inventory("插件", "所需插件 "+displayName(v.Value), v, c.env.Plugins)
		case k == "url" || strings.HasSuffix(k, "-url") || parent == "geox-url" || strings.HasPrefix(v.Value, "https://") || strings.HasPrefix(v.Value, "http://"):
			c.add("外部资源", "仅包含资源引用，未下载或验证可达性，请核对更新方式", v.Line, false)
		case k == "path" || k == "external-ui" || k == "certificate" || k == "private-key" || k == "ca" || k == "external-controller-unix" || k == "external-controller-pipe":
			if !strings.Contains(v.Value, "-----BEGIN") && !(k == "private-key" && (parent == "proxies" || parent == "wireguard")) {
				c.inventory("本机路径", "文件或本地路径", v, c.env.Paths)
			}
		}
		c.walk(v, k)
	}
}

func items(n *yaml.Node) []*yaml.Node {
	if n != nil && n.Kind == yaml.SequenceNode {
		return n.Content
	}
	return nil
}

func (c *checks) dependencies(root *yaml.Node) {
	names := map[string]bool{"DIRECT": true, "REJECT": true, "REJECT-DROP": true, "PASS": true, "COMPATIBLE": true, "GLOBAL": true}
	providerNames := func(section string) map[string]bool {
		result := map[string]bool{}
		if providers := field(root, section); providers != nil {
			for i := 0; i < len(providers.Content); i += 2 {
				result[providers.Content[i].Value] = true
			}
		}
		return result
	}
	proxyProviders, ruleProviders := providerNames("proxy-providers"), providerNames("rule-providers")
	graph := map[string][]string{}
	for _, section := range []string{"proxies", "proxy-groups"} {
		for _, node := range items(field(root, section)) {
			name := value(node, "name")
			if name == "" || names[name] {
				c.add("依赖", "节点或策略组名称缺失或重复", node.Line, true)
			}
			names[name] = true
		}
	}
	reference := func(name string, line int) {
		if !names[name] {
			c.add("依赖", "缺少节点或策略组 "+displayName(name), line, true)
		}
	}
	for _, section := range []string{"proxies", "proxy-groups"} {
		for _, node := range items(field(root, section)) {
			name := value(node, "name")
			for _, ref := range items(field(node, "proxies")) {
				reference(ref.Value, ref.Line)
				graph[name] = append(graph[name], ref.Value)
			}
			if dialer := field(node, "dialer-proxy"); dialer != nil && dialer.Value != "" {
				reference(dialer.Value, dialer.Line)
				graph[name] = append(graph[name], dialer.Value)
			}
			for _, provider := range items(field(node, "use")) {
				if !proxyProviders[provider.Value] {
					c.add("依赖", "缺少节点提供方 "+displayName(provider.Value), provider.Line, true)
				}
			}
		}
	}
	state := map[string]uint8{}
	var cycle func(string) bool
	cycle = func(from string) bool {
		if state[from] != 0 {
			return state[from] == 1
		}
		state[from] = 1
		for _, next := range graph[from] {
			if cycle(next) {
				return true
			}
		}
		state[from] = 2
		return false
	}
	for name := range graph {
		if cycle(name) {
			c.add("依赖", "策略组或拨号链存在循环引用", 0, true)
			break
		}
	}
	for _, n := range items(field(root, "rules")) {
		r, ok := readRule(n)
		if !ok {
			c.add("规则", "复杂规则的依赖与命中需由内核校验", n.Line, false)
			continue
		}
		if r.kind == "RULE-SET" && !ruleProviders[r.match] {
			c.add("依赖", "缺少规则提供方 "+displayName(r.match), n.Line, true)
		}
		reference(r.target, n.Line)
	}
}
