// Package tunguard checks Mihomo's TUN changes against the host's routing
// state. The caller owns the sidecar, applies the original YAML and stops it.
// The only cleanup it can issue is for Linux policy additions witnessed and
// verified in this process. A restarted controller is observation-only.
package tunguard

import (
	"bytes"
	"errors"
	"io"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"go4.org/netipx"
	"gopkg.in/yaml.v3"
)

const (
	defaultTable    = 2022
	defaultPriority = 9000
	ruleSpan        = 10 // sing-tun reserves [rule-index, rule-index + 10].
	maxRoutes       = 16384
)

// Plan contains only the configuration needed to identify TUN changes.
// Device may be empty until Prepare resolves the name against live interfaces.
type Plan struct {
	Enable              bool           `yaml:"enable" json:"enable"`
	Device              string         `yaml:"device" json:"device"`
	AutoRoute           bool           `yaml:"auto-route" json:"autoRoute"`
	AutoRedirect        bool           `yaml:"auto-redirect" json:"autoRedirect,omitempty"`
	StrictRoute         bool           `yaml:"strict-route" json:"strictRoute,omitempty"`
	Inet4Address        []netip.Prefix `yaml:"-" json:"inet4Address"`
	Inet6Address        []netip.Prefix `yaml:"inet6-address" json:"inet6Address,omitempty"`
	RouteAddress        []netip.Prefix `yaml:"route-address" json:"routeAddress,omitempty"`
	RouteExcludeAddress []netip.Prefix `yaml:"route-exclude-address" json:"routeExcludeAddress,omitempty"`
	IPRoute2TableIndex  int            `yaml:"iproute2-table-index" json:"iproute2TableIndex"`
	IPRoute2RuleIndex   int            `yaml:"iproute2-rule-index" json:"iproute2RuleIndex"`
}

type config struct {
	IPv6 bool `yaml:"ipv6"`
	DNS  struct {
		FakeIPRange string `yaml:"fake-ip-range"`
	} `yaml:"dns"`
	Tun struct {
		Plan                     `yaml:",inline"`
		FileDescriptor           int            `yaml:"file-descriptor"`
		Inet4RouteAddress        []netip.Prefix `yaml:"inet4-route-address"`
		Inet6RouteAddress        []netip.Prefix `yaml:"inet6-route-address"`
		Inet4RouteExcludeAddress []netip.Prefix `yaml:"inet4-route-exclude-address"`
		Inet6RouteExcludeAddress []netip.Prefix `yaml:"inet6-route-exclude-address"`
		RouteAddressSet          []string       `yaml:"route-address-set"`
		RouteExcludeAddressSet   []string       `yaml:"route-exclude-address-set"`
	} `yaml:"tun"`
	Listeners []struct {
		Type string `yaml:"type"`
	} `yaml:"listeners"`
	IPTables struct {
		Enable bool `yaml:"enable"`
	} `yaml:"iptables"`
}

// ParsePlan reads one Mihomo document without rewriting it or passing any
// proxy credentials, URLs, or YAML fragments into the journal or errors.
// Like Mihomo config.parseTun, derive IPv4 from dns.fake-ip-range, not the
// listener-only inet4-address. The runtime IPv6 check happens in Prepare.
func ParsePlan(raw []byte) (Plan, error) {
	c := config{IPv6: true}
	c.Tun.AutoRoute = true
	c.Tun.Inet6Address = []netip.Prefix{netip.MustParsePrefix("fdfe:dcba:9876::1/126")}
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	if err := decoder.Decode(&c); err != nil {
		return Plan{}, errors.New("无法安全解析 Mihomo 配置，请检查 YAML、重复键和 TUN 字段类型")
	}
	if err := decoder.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
		return Plan{}, errors.New("Mihomo 配置只能包含一份 YAML 文档")
	}
	for _, listener := range c.Listeners {
		if strings.EqualFold(strings.TrimSpace(listener.Type), "tun") {
			return Plan{}, errors.New("无法安全接管独立的 TUN 监听器，请使用顶层 tun 配置")
		}
	}
	if c.IPTables.Enable {
		return Plan{}, errors.New("无法验证 iptables 自动修改，已拒绝接管")
	}
	p := c.Tun.Plan
	if p.Enable && (c.Tun.FileDescriptor != 0 || len(c.Tun.RouteAddressSet) > 0 || len(c.Tun.RouteExcludeAddressSet) > 0) {
		return Plan{}, errors.New("无法验证外部 TUN 设备或动态路由规则集，已拒绝接管")
	}
	addr := netip.MustParseAddr("198.18.0.1")
	if c.DNS.FakeIPRange != "" {
		prefix, err := netip.ParsePrefix(c.DNS.FakeIPRange)
		if err != nil || !prefix.Addr().Is4() {
			return Plan{}, errors.New("dns.fake-ip-range 必须是 IPv4 前缀")
		}
		addr = prefix.Addr()
	}
	p.Inet4Address = []netip.Prefix{netip.PrefixFrom(addr, 30)}
	if !c.IPv6 {
		p.Inet6Address = nil
	}
	p.RouteAddress = slices.Concat(p.RouteAddress, c.Tun.Inet4RouteAddress, c.Tun.Inet6RouteAddress)
	p.RouteExcludeAddress = slices.Concat(p.RouteExcludeAddress, c.Tun.Inet4RouteExcludeAddress, c.Tun.Inet6RouteExcludeAddress)
	p.defaults()
	return p, nil
}

func (p *Plan) defaults() {
	if len(p.Inet4Address) == 0 {
		p.Inet4Address = []netip.Prefix{netip.MustParsePrefix("198.18.0.1/30")}
	}
	if p.IPRoute2TableIndex == 0 {
		p.IPRoute2TableIndex = defaultTable
	}
	if p.IPRoute2RuleIndex == 0 {
		p.IPRoute2RuleIndex = defaultPriority
	}
}

func (p Plan) resolve(s Snapshot) (Plan, error) {
	p.defaults()
	if s.Platform == "darwin" && (p.Device == "" || !utunName(p.Device)) {
		if suffix, ok := strings.CutPrefix(p.Device, "utun"); ok {
			if _, err := strconv.ParseInt(suffix, 10, 16); err == nil {
				return Plan{}, errors.New("macOS utun 编号必须是无符号且无前导零的十进制数")
			}
		}
		// Mihomo picks the first free utun number for a missing or non-utun
		// name. Pin that exact choice before the sidecar starts.
		for n := 0; n <= len(s.Interfaces); n++ {
			name := "utun" + strconv.Itoa(n)
			if s.device(name) == nil {
				p.Device = name
				break
			}
		}
	} else if p.Device == "" {
		p.Device = "Meta"
	}
	if !s.hasIPv6() {
		p.Inet6Address = nil
	}
	return p, p.validate(s.Platform)
}

func utunName(name string) bool {
	suffix, ok := strings.CutPrefix(name, "utun")
	if !ok {
		return false
	}
	n, err := strconv.ParseUint(suffix, 10, 15)
	return err == nil && strconv.Itoa(int(n)) == suffix
}

func (p Plan) validate(platform string) error {
	if !p.Enable {
		return errors.New("tun.enable 未开启，未申请 TUN 接管")
	}
	if p.Device == "" || len(p.Device) > 255 || strings.TrimSpace(p.Device) != p.Device || strings.ContainsAny(p.Device, "/\\\x00\t\r\n") {
		return errors.New("无效的 TUN 设备名")
	}
	if p.AutoRedirect {
		return errors.New("无法验证 auto-redirect 的防火墙规则，已拒绝 TUN 接管")
	}
	switch platform {
	case "linux":
		if len(p.Device) > 15 || strings.ContainsAny(p.Device, " :%") || p.Device == "." || p.Device == ".." {
			return errors.New("Linux TUN 设备名无效")
		}
		if p.IPRoute2TableIndex < 1 || p.IPRoute2TableIndex >= 253 && p.IPRoute2TableIndex <= 255 || p.IPRoute2TableIndex > 1<<31-1 ||
			p.IPRoute2RuleIndex < 1 || p.IPRoute2RuleIndex > 1<<31-1-ruleSpan {
			return errors.New("Linux TUN 路由表或策略优先级无效，不能使用系统保留表")
		}
		if !p.AutoRoute && len(p.Inet6Address) > 0 {
			return errors.New("Linux 在 auto-route 关闭时仍可能写入动态 IPv6 策略路由，无法安全验证")
		}
	case "windows":
		if p.AutoRoute && p.StrictRoute {
			return errors.New("无法验证 Windows strict-route 防火墙规则，已拒绝 TUN 接管")
		}
	case "darwin":
		if !utunName(p.Device) {
			return errors.New("无效的 macOS utun 设备名")
		}
	default:
		return errors.New("当前平台不支持 TUN 路由验证")
	}
	if len(p.Inet4Address) != 1 || !p.Inet4Address[0].Addr().Is4() || p.Inet4Address[0].Bits() != 30 || len(p.Inet6Address) > 64 {
		return errors.New("无效的 TUN 地址配置")
	}
	for _, addr := range slices.Concat(p.Inet4Address, p.Inet6Address) {
		if !addr.IsValid() || addr.Addr().Is4In6() || !addr.Addr().IsGlobalUnicast() || addr.Bits() == 0 {
			return errors.New("TUN 地址必须是有效的单播前缀")
		}
	}
	for _, addr := range p.Inet6Address {
		if !addr.Addr().Is6() {
			return errors.New("inet6-address 必须是 IPv6 前缀")
		}
	}
	if len(p.RouteAddress)+len(p.RouteExcludeAddress) > maxRoutes {
		return errors.New("TUN 路由列表过大")
	}
	for _, prefix := range slices.Concat(p.RouteAddress, p.RouteExcludeAddress) {
		if !prefix.IsValid() || prefix.Addr().Is4In6() || prefix != prefix.Masked() {
			return errors.New("TUN 路由前缀无效或未按网段对齐")
		}
	}
	return nil
}

// targets matches the per-family ranges used by Mihomo's sing-tun. Each
// enabled family defaults independently, even with an explicit list for
// the other one. Darwin uses eight ranges to preserve the default route.
func (p Plan) targets(platform string) ([]netip.Prefix, error) {
	if !p.AutoRoute {
		return nil, nil
	}
	var result []netip.Prefix
	for _, addresses := range [][]netip.Prefix{p.Inet4Address, p.Inet6Address} {
		if len(addresses) == 0 {
			continue
		}
		v4 := addresses[0].Addr().Is4()
		var ranges, exclude []netip.Prefix
		for _, r := range p.RouteAddress {
			if r.Addr().Is4() == v4 {
				ranges = append(ranges, r)
			}
		}
		for _, r := range p.RouteExcludeAddress {
			if r.Addr().Is4() == v4 {
				exclude = append(exclude, r)
			}
		}
		if len(ranges) == 0 {
			if platform == "darwin" {
				for bit := 0; bit < 8; bit++ {
					b := make([]byte, addresses[0].Addr().BitLen()/8)
					b[0] = 1 << bit
					addr, _ := netip.AddrFromSlice(b)
					ranges = append(ranges, netip.PrefixFrom(addr, 8-bit))
				}
			} else {
				ranges = []netip.Prefix{netip.PrefixFrom(addresses[0].Addr(), 0).Masked()}
			}
		} else if platform == "darwin" {
			for _, a := range addresses {
				if a.Bits() < 32 {
					ranges = append(ranges, a.Masked())
				}
			}
		}
		if len(exclude) > 0 {
			var builder netipx.IPSetBuilder
			for _, r := range ranges {
				builder.AddPrefix(r)
			}
			for _, r := range exclude {
				builder.RemovePrefix(r)
			}
			set, err := builder.IPSet()
			if err != nil {
				return nil, errors.New("无法计算 TUN 排除网段")
			}
			ranges = set.Prefixes()
		}
		result = append(result, ranges...)
		if len(result) > maxRoutes {
			return nil, errors.New("TUN 展开后的路由数量过多，无法安全验证")
		}
	}
	if len(result) == 0 {
		return nil, errors.New("TUN 自动路由经排除后没有可接管网段")
	}
	seen := make(map[netip.Prefix]bool, len(result))
	for _, p := range result {
		if seen[p] {
			return nil, errors.New("TUN 自动路由中存在重复目标")
		}
		seen[p] = true
	}
	return result, nil
}
