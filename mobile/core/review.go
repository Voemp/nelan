package core

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"reflect"
	"strings"
	"unicode"
	"unicode/utf8"

	"nelan/internal/profile"

	"github.com/metacubex/mihomo/adapter"
	"github.com/metacubex/mihomo/adapter/outboundgroup"
	"github.com/metacubex/mihomo/common/structure"
	"github.com/metacubex/mihomo/common/utils"
	"github.com/metacubex/mihomo/config"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/log"
	"github.com/metacubex/mihomo/rules"
	rc "github.com/metacubex/mihomo/rules/common"
)

var (
	errYAML       = errors.New("Mihomo 无法解析该配置，请检查字段类型和内容")
	errRevision   = errors.New("配置与审阅版本不一致，请重新预览")
	errDNS        = errors.New("移动 VPN 需要在 YAML 中明确启用 dns.enable 并填写 dns.nameserver")
	tunnelNetwork = netip.MustParsePrefix("198.18.0.1/30")
	dnsEndpoint   = netip.MustParseAddrPort("198.18.0.2:53")
	optionKey     = strings.NewReplacer("-", "", "_", "")
)

func init() {
	// Upstream log messages can include credentials or request data.
	log.SetLevel(log.SILENT)
}

type reviewed struct {
	doc *profile.Document
	raw *config.RawConfig
}

// review is deliberately independent of executor.ApplyConfig and
// config.ParseRawConfig. Even parsing a full upstream config temporarily
// changes global settings and can resolve external data dependencies.
func review(source string) (result *reviewed, err error) {
	defer func() {
		// Some upstream parsers panic on malformed options. Never send their
		// diagnostics (which may include the original YAML) across the ABI.
		if recover() != nil {
			result, err = nil, errYAML
		}
	}()
	if len(source) > MaxYAML {
		return nil, errors.New("移动端 YAML 不能超过 2 MiB")
	}
	if !utf8.ValidString(source) || strings.ContainsRune(source, 0) {
		return nil, errYAML
	}
	doc, err := profile.Parse([]byte(source))
	if err != nil {
		return nil, err
	}
	raw, err := config.UnmarshalRawConfig(doc.Raw)
	if err != nil {
		return nil, errYAML
	}
	r := &reviewed{doc: doc, raw: raw}
	if err := r.validate(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *reviewed) preview() Response {
	out := emptyResponse()
	out.Revision = r.doc.Version
	out.MixedPort = r.doc.MixedPort
	for _, g := range r.doc.Groups {
		entry := Group{Name: g.Name, Type: g.Type, Line: g.Line, All: []string{}}
		for _, m := range g.Members {
			entry.All = append(entry.All, m.Name)
		}
		out.Groups = append(out.Groups, entry)
	}
	for _, rule := range r.doc.Rules {
		out.Rules = append(out.Rules, Rule{Line: rule.Line, Text: rule.Raw})
	}
	return out
}

func (r *reviewed) validate() error {
	c, d := r.raw, r.doc
	if len(c.Rule) != len(d.Rules) || len(c.Proxy) != len(d.Proxies) || len(c.ProxyGroup) != len(d.Groups) || c.MixedPort != d.MixedPort {
		return errYAML
	}
	if len(c.Rule) > 10000 || len(c.Proxy) > 1024 || len(c.ProxyGroup) > 128 {
		return errors.New("配置超出移动端的规则、节点或组数量限制")
	}
	if c.AllowLan || (c.BindAddress != "*" && c.BindAddress != "127.0.0.1" && c.BindAddress != "localhost") ||
		c.Port != 0 || c.SocksPort != 0 || c.RedirPort != 0 || c.TProxyPort != 0 || c.ShadowSocksConfig != "" || c.VmessConfig != "" ||
		c.TuicServer.Enable || len(c.Listeners) != 0 || len(c.Tunnels) != 0 || len(c.SkipAuthPrefixes) != 0 ||
		c.DNS.Listen != "" || len(c.Authentication) != 0 {
		return errors.New("仅支持可选的 127.0.0.1 mixed-port，不能开启其他监听、共享或认证入口")
	}
	if c.ExternalController != "" || c.ExternalControllerTLS != "" || c.ExternalControllerUnix != "" || c.ExternalControllerPipe != "" ||
		c.ExternalDohServer != "" || c.ExternalUI != "" || c.Secret != "" {
		return errors.New("内嵌内核不开放外部控制器或仪表盘")
	}
	if !r.systemTUNOnly() || c.IPTables.Enable || c.NTP.Enable || c.NTP.WriteToSystem ||
		c.RoutingMark != 0 || c.Interface != "" || c.DNS.ListenRoutingMark != 0 || c.ClashForAndroid.AppendSystemDNS {
		return errors.New("系统 VPN、文件描述符、出站接口和路由必须由系统授权，不能写入 YAML")
	}
	// Even a disabled sniffer parses its domain and address matchers, which
	// can trigger GeoIP/GEOSITE resource initialization in ParseRawConfig.
	sn := c.Sniffer
	if c.GeoAutoUpdate || len(c.RuleProvider) > 0 || len(c.ProxyProvider) > 0 || len(c.SubRules) > 0 || c.Profile.StoreFakeIP ||
		len(c.TLS.CustomTrustCert) > 0 || c.TLS.Certificate != "" || c.TLS.PrivateKey != "" || sn.Enable ||
		len(sn.ForceDomain)+len(sn.SkipDomain)+len(sn.SkipSrcAddress)+len(sn.SkipDstAddress) != 0 {
		return errors.New("请先移除或内联外部资源，移动端暂不支持提供器、子规则、证书文件、嗅探和磁盘缓存")
	}
	for _, key := range []string{"geox-url", "external-ui-url", "external-ui-name", "experimental", "profile.store-selected", "keep-alive-idle", "keep-alive-interval", "disable-keep-alive", "inbound-tfo", "inbound-mptcp", "find-process-mode"} {
		if _, set := d.Locate(key); set {
			if key == "profile.store-selected" && !c.Profile.StoreSelected {
				continue
			}
			if key == "find-process-mode" && c.FindProcessMode.String() == "off" {
				continue
			}
			return fmt.Errorf("移动端不支持 %s，请先从候选配置中移除", key)
		}
	}
	for _, values := range c.Hosts {
		hosts, err := utils.ToStringSlice(values)
		if err != nil || len(hosts) == 0 {
			return errYAML
		}
		for _, v := range hosts {
			if _, err := netip.ParseAddr(v); err != nil || virtualHost(v) {
				return errors.New("移动端 hosts 仅支持明确的 IP 地址")
			}
		}
	}
	if err := r.checkDNS(); err != nil {
		return err
	}
	for i, p := range d.Proxies {
		m := c.Proxy[i]
		if !safeName(p.Name) || m["name"] != p.Name || m["type"] != p.Type || !safeOptions(m) {
			return fmt.Errorf("第 %d 行节点含不支持的资源、名称或出站选项", p.Line)
		}
		switch p.Type {
		case "direct", "reject":
		case "ss", "socks5", "http", "trojan", "vmess", "vless":
			if p.Server == "" || p.Port < 1 || virtualHost(p.Server) {
				return fmt.Errorf("第 %d 行节点服务器或端口无效", p.Line)
			}
		default:
			return fmt.Errorf("第 %d 行节点类型尚未验证移动出站保护", p.Line)
		}
		proxy, err := adapter.ParseProxy(m)
		if err != nil {
			return fmt.Errorf("第 %d 行节点参数无效", p.Line)
		}
		_ = proxy.Close()
	}
	groupDecoder := structure.NewDecoder(structure.Option{TagName: "group", WeaklyTypedInput: true})
	for i, g := range d.Groups {
		m := c.ProxyGroup[i]
		var options outboundgroup.GroupCommonOption
		if !safeName(g.Name) || m["name"] != g.Name || m["type"] != g.Type || len(g.Members) == 0 ||
			len(g.Members) > 1024 || g.IncludeAll || g.IncludeAllProxies || g.IncludeAllProviders || len(g.Use) > 0 ||
			!safeOptions(m) || groupDecoder.Decode(m, &options) != nil || len(options.Use) != 0 {
			return fmt.Errorf("第 %d 行策略组需列出有序的本地成员", g.Line)
		}
		switch g.Type {
		case "select":
			if options.Interval != 0 {
				return fmt.Errorf("第 %d 行手动组不能设置自动探测间隔", g.Line)
			}
		case "url-test", "fallback", "load-balance":
			u, err := url.Parse(options.URL)
			if err != nil || u.Hostname() == "" || u.User != nil || virtualHost(u.Hostname()) || (u.Scheme != "https" && u.Scheme != "http") {
				return fmt.Errorf("第 %d 行自动组需明确可审阅的 HTTP 或 HTTPS 健康检查地址", g.Line)
			}
			if n := options.Interval; n != 0 && (n < 30 || n > 86400) {
				return fmt.Errorf("第 %d 行健康检查间隔须为 30 到 86400 秒", g.Line)
			}
			if n := options.TestTimeout; n < 0 || n > 30000 {
				return fmt.Errorf("第 %d 行健康检查超时应在 0 到 30000 毫秒内", g.Line)
			}
		default:
			return fmt.Errorf("第 %d 行策略组类型不受支持", g.Line)
		}
	}
	for i, row := range d.Rules {
		if row.Raw != c.Rule[i] || len(row.Raw) > 4096 || strings.Contains(row.Raw, "://") ||
			strings.Contains(row.Raw, "@") || strings.IndexFunc(row.Raw, unicode.IsControl) >= 0 {
			return errYAML
		}
		tp, payload, target, params := rc.ParseRulePayload(row.Raw, true)
		// Compile only self-contained matchers. Nested expressions could
		// instantiate GeoIP/GEOSITE or file-backed rule sets during parsing.
		switch tp {
		case "DOMAIN", "DOMAIN-SUFFIX", "DOMAIN-KEYWORD", "DOMAIN-WILDCARD", "IP-CIDR", "IP-CIDR6", "SRC-IP-CIDR", "IP-SUFFIX", "SRC-IP-SUFFIX", "SRC-PORT", "DST-PORT", "IN-PORT", "DSCP", "NETWORK", "IN-TYPE", "IN-NAME", "MATCH":
		default:
			return fmt.Errorf("第 %d 行规则需要未支持的条件或外部资源", row.Line)
		}
		if _, err := rules.ParseRule(tp, payload, target, params, nil); err != nil || target != row.Target {
			return fmt.Errorf("第 %d 行规则参数无效", row.Line)
		}
	}
	return nil
}

func (r *reviewed) systemTUNOnly() bool {
	// The parser defaults auto-route and auto-detect-interface to true even
	// with tun disabled. Accept their absence or an explicit opt-out. Do not
	// change the original YAML or silently discard platform routing policy.
	t := r.raw.Tun
	def := config.DefaultRawConfig().Tun
	if _, set := r.doc.Locate("tun.auto-route"); set && t.AutoRoute {
		return false
	}
	if _, set := r.doc.Locate("tun.auto-detect-interface"); set && t.AutoDetectInterface {
		return false
	}
	t.AutoRoute, t.AutoDetectInterface = def.AutoRoute, def.AutoDetectInterface
	return reflect.DeepEqual(t, def)
}

func (r *reviewed) checkDNS() error {
	c := r.raw.DNS
	if c.Enable {
		if _, explicit := r.doc.Locate("dns.nameserver"); !explicit || len(c.NameServer) == 0 {
			return errDNS
		}
	}
	if len(c.Fallback) != 0 || c.RespectRules || c.NameServerPolicy != nil || c.ProxyServerNameserverPolicy != nil || c.FakeIPFilterMode == C.FilterRule ||
		c.CacheMaxSize < 0 || c.CacheMaxSize > 8192 || c.FakeIPRange6 != "" {
		return errors.New("移动端 DNS 暂不支持外部过滤、回退策略或过大的缓存")
	}
	for _, f := range c.FakeIPFilter {
		if strings.Contains(f, ":") {
			return errors.New("fake-ip-filter 仅支持本地域名")
		}
	}
	for _, list := range [][]string{c.NameServer, c.DefaultNameserver, c.ProxyServerNameserver, c.DirectNameServer} {
		for _, s := range list {
			if s == "system" {
				return errors.New("不支持系统 DNS 上游，请明确指定 DNS 服务器")
			}
			if ip, err := netip.ParseAddr(s); err == nil && ip.Is6() {
				s = "udp://[" + s + "]"
			} else if !strings.Contains(s, "://") {
				s = "udp://" + s
			}
			u, err := url.Parse(s)
			if err != nil || u.User != nil || u.Hostname() == "" || u.Fragment != "" || virtualHost(u.Hostname()) {
				return errors.New("DNS 上游地址无效或会回送到系统 VPN")
			}
			switch u.Scheme {
			case "udp", "tcp", "tls", "https", "quic", "rcode":
			default:
				return errors.New("不支持自动发现、系统或组网 DNS 上游")
			}
		}
	}
	return nil
}

func safeName(name string) bool {
	return name != "" && len(name) <= 256 && strings.IndexFunc(name, unicode.IsControl) < 0 && !strings.Contains(name, "://") && !strings.Contains(name, "@")
}

func virtualHost(host string) bool {
	addr, err := netip.ParseAddr(strings.Trim(host, "[]"))
	return err == nil && tunnelNetwork.Contains(addr.Unmap())
}

// Mihomo's weakly typed proxy decoder also recognizes alternative key spellings.
func safeOptions(v any) bool {
	switch m := v.(type) {
	case map[string]any:
		for k, value := range m {
			k = optionKey.Replace(strings.ToLower(k))
			switch k {
			case "interfacename", "routingmark", "certificate", "privatekey", "dialerproxy", "clientkey", "clientcert", "plugin", "pluginopts", "filter", "excludefilter", "excludetype", "smux", "echopts", "includeall", "includeallproxies", "includeallproviders":
				return false
			}
			if !safeOptions(value) {
				return false
			}
		}
	case map[any]any:
		return false
	case []any:
		for _, value := range m {
			if !safeOptions(value) {
				return false
			}
		}
	}
	return true
}
