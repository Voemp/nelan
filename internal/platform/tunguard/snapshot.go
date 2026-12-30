package tunguard

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

// Probe must return a complete, read-only snapshot of the namespace in which
// the sidecar runs. Return an error on an incomplete dump. CanConfigure refers
// to the sidecar's execution context, not a request for elevation.
type Probe func(context.Context) (Snapshot, error)

type Snapshot struct {
	Platform     string // windows, darwin or linux
	CanConfigure bool
	ForceIPv6    bool // sidecar has SKIP_SYSTEM_IPV6_CHECK=true
	Interfaces   []Interface
	Routes       []Route
	Rules        []Rule // Linux policy routing, both families
}

type Interface struct {
	Name       string
	Index      int
	Identity   uint64 // Windows interface LUID, zero when unavailable
	Up, Tunnel bool
	Addresses  []netip.Prefix
}

type Route struct {
	Prefix   netip.Prefix
	Index    int
	Identity uint64     // Windows route interface LUID
	Gateway  netip.Addr // zero for on-link routes
	Table    int        // Linux routing table, zero on other platforms
	Metric   uint32
	Protocol int
	Special  bool // scoped, multipath, non-unicast or unknown next hop
}

type Rule struct {
	IPv6                  bool
	Priority, Table, Goto int
	Input, Output         string
	MainBypass            bool   // inverted DNS-port selector, suppressing the main default
	Restricted            bool   // a selector cannot prove a general lookup in the TUN table
	Signature             string // detects changes to all other selectors
}

// Evidence records OS observations. This cannot establish application traffic,
// reachability, or process ownership on its own.
type Evidence struct {
	Device   string
	Index    int
	Identity uint64
	Routes   []Route
	Rules    []Rule
}

func deviceNameEqual(platform, a, b string) bool {
	return a == b || platform == "windows" && strings.EqualFold(a, b)
}

func (s Snapshot) device(name string) *Interface {
	for i := range s.Interfaces {
		if deviceNameEqual(s.Platform, s.Interfaces[i].Name, name) {
			return &s.Interfaces[i]
		}
	}
	return nil
}

func (s Snapshot) hasIPv6() bool {
	if s.ForceIPv6 {
		return true
	}
	for _, iface := range s.Interfaces {
		for _, p := range iface.Addresses {
			if ip := p.Addr().Unmap(); ip.Is6() && ip.IsGlobalUnicast() {
				return true
			}
		}
	}
	return false
}

func (s Snapshot) validate() error {
	if len(s.Interfaces) == 0 {
		return errors.New("无法取得系统网络接口")
	}
	names := make(map[string]bool)
	indices := make(map[int]bool)
	for _, iface := range s.Interfaces {
		name := iface.Name
		if s.Platform == "windows" {
			name = strings.ToLower(name)
		}
		if iface.Index < 1 || indices[iface.Index] || name == "" || names[name] {
			return errors.New("网络接口身份不完整或重复")
		}
		names[name], indices[iface.Index] = true, true
		for _, addr := range iface.Addresses {
			if !addr.IsValid() {
				return errors.New("无法确认网络接口地址")
			}
		}
	}
	for _, r := range s.Routes {
		if !r.Prefix.IsValid() || r.Prefix != r.Prefix.Masked() || r.Gateway.IsValid() && r.Gateway.Is4() != r.Prefix.Addr().Is4() {
			return errors.New("无法识别系统路由")
		}
	}
	return nil
}

func (p Plan) collides(prefix netip.Prefix) bool {
	if prefix.Bits() == 0 {
		return false
	}
	for _, a := range p.Inet4Address {
		if prefix.Overlaps(a) {
			return true
		}
	}
	for _, a := range p.Inet6Address {
		if prefix.Overlaps(a) {
			return true
		}
	}
	return false
}

// globalSplit detects the split default routes used by desktop VPNs without
// treating every unrelated local route as a competing default.
func globalSplit(prefix netip.Prefix) bool {
	if prefix.Bits() == 1 {
		return true
	}
	if prefix.Bits() < 2 || prefix.Bits() > 8 {
		return false
	}
	return prefix.Addr().AsSlice()[0] == 1<<(8-prefix.Bits())
}

func (p Plan) fullFamily(v4 bool) bool {
	if !p.AutoRoute || !v4 && len(p.Inet6Address) == 0 {
		return false
	}
	explicit := false
	for _, r := range p.RouteAddress {
		if r.Addr().Is4() == v4 {
			if r.Bits() == 0 {
				return true
			}
			explicit = true
		}
	}
	return !explicit
}

func (s Snapshot) gateway(p Plan, v4 bool) netip.Addr {
	family := p.Inet4Address
	if !v4 {
		family = p.Inet6Address
	}
	a := family[0]
	if s.Platform == "darwin" {
		return a.Addr()
	}
	if next := a.Addr().Next(); a.Contains(next) {
		return next
	}
	if s.Platform == "windows" {
		return a.Addr()
	}
	return netip.Addr{}
}

func (s Snapshot) physicalDefault(r Route) bool {
	if r.Prefix.Bits() != 0 || r.Special || !r.Gateway.IsValid() || r.Gateway.IsUnspecified() {
		return false
	}
	if s.Platform == "linux" && r.Table != 254 {
		return false
	}
	for _, i := range s.Interfaces {
		if i.Index == r.Index {
			return !i.Tunnel && r.Identity == i.Identity
		}
	}
	return false
}

func (p Plan) connected(prefix netip.Prefix) bool {
	ip := prefix.Addr()
	if ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip == netip.AddrFrom4([4]byte{255, 255, 255, 255}) {
		return true
	}
	for _, a := range p.Inet4Address {
		if a.Contains(ip) && prefix.Bits() >= a.Bits() {
			return true
		}
	}
	for _, a := range p.Inet6Address {
		if a.Contains(ip) && prefix.Bits() >= a.Bits() {
			return true
		}
	}
	return false
}

// inspect checks the same reserved space before, during, and after the
// sidecar lifetime. Physical defaults can coexist with auto-route but must
// remain intact. No complete host table or unassociated interfaces are saved.
func (s Snapshot) inspect(p Plan, targets []netip.Prefix, active bool) ([]Route, Evidence, error) {
	var e Evidence
	var defaults []Route
	device := s.device(p.Device)
	if !active && device != nil {
		return nil, e, fmt.Errorf("%w：设备 %q 已存在", ErrConflict, p.Device)
	}
	if active {
		if device == nil || !device.Up || !device.Tunnel {
			return nil, e, fmt.Errorf("%w：未看到已启用的 TUN 设备 %q", ErrUnverified, p.Device)
		}
		for _, a := range slices.Concat(p.Inet4Address, p.Inet6Address) {
			if !slices.Contains(device.Addresses, a) {
				return nil, e, fmt.Errorf("%w：设备 %q 缺少地址 %s", ErrUnverified, p.Device, a)
			}
		}
		e.Device, e.Index, e.Identity = device.Name, device.Index, device.Identity
		for _, a := range device.Addresses {
			if a.Addr().IsGlobalUnicast() && !slices.Contains(p.Inet4Address, a) && !slices.Contains(p.Inet6Address, a) {
				return nil, e, fmt.Errorf("%w：TUN 设备上存在计划外的单播地址", ErrConflict)
			}
		}
	}
	for _, iface := range s.Interfaces {
		if iface.Index == e.Index {
			continue
		}
		for _, a := range iface.Addresses {
			if p.collides(a) {
				return nil, e, fmt.Errorf("%w：%q 已占用 TUN 网段", ErrConflict, iface.Name)
			}
		}
	}
	want := make(map[netip.Prefix]bool, len(targets))
	for _, target := range targets {
		want[target] = false
	}
	full4, full6 := p.fullFamily(true), p.fullFamily(false)
	linux := s.Platform == "linux"
	for _, r := range s.Routes {
		seen, planned := want[r.Prefix]
		inTable := linux && p.AutoRoute && r.Table == p.IPRoute2TableIndex
		if active && r.Index == e.Index {
			if s.Platform == "windows" && r.Identity != e.Identity {
				return nil, e, fmt.Errorf("%w：路由与 TUN 设备的接口标识不匹配", ErrConflict)
			}
			// An automatically created on-link entry can share the TUN
			// subnet with a planned Darwin gateway route. It is never
			// evidence that the corresponding gateway route was installed.
			if !inTable && !r.Gateway.IsValid() && p.connected(r.Prefix) {
				continue
			}
			if planned && (!linux || inTable) {
				if seen || r.Special || r.Gateway != s.gateway(p, r.Prefix.Addr().Is4()) {
					return nil, e, fmt.Errorf("%w：%s 的下一跳或路由属性不符", ErrUnverified, r.Prefix)
				}
				want[r.Prefix] = true
				e.Routes = append(e.Routes, r)
				continue
			}
			return nil, e, fmt.Errorf("%w：TUN 设备出现计划外路由 %s", ErrConflict, r.Prefix)
		}
		if inTable {
			return nil, e, fmt.Errorf("%w：Linux 路由表 %d 已被占用", ErrConflict, p.IPRoute2TableIndex)
		}
		full := full4
		if r.Prefix.Addr().Is6() {
			full = full6
		}
		if full && r.Prefix.Bits() == 0 && s.physicalDefault(r) && !(planned && s.Platform == "darwin") {
			defaults = append(defaults, r)
			continue
		}
		if planned || p.collides(r.Prefix) || full && (r.Prefix.Bits() == 0 || globalSplit(r.Prefix)) {
			return nil, e, fmt.Errorf("%w：已有路由 %s 与 TUN 计划冲突", ErrConflict, r.Prefix)
		}
	}
	if active {
		for _, target := range targets {
			if !want[target] {
				return nil, e, fmt.Errorf("%w：缺少经 %q 的路由 %s", ErrUnverified, p.Device, target)
			}
		}
	}
	if linux && p.AutoRoute {
		if err := s.inspectRules(p, active, &e); err != nil {
			return nil, e, err
		}
	}
	return defaults, e, nil
}

func (p Plan) inBand(n int) bool {
	return p.IPRoute2RuleIndex <= n && n <= p.IPRoute2RuleIndex+ruleSpan
}

func (p Plan) touches(r Rule) bool {
	return p.inBand(r.Priority) || p.inBand(r.Goto) || r.Table == p.IPRoute2TableIndex || r.Input == p.Device || r.Output == p.Device
}

func (s Snapshot) inspectRules(p Plan, active bool, e *Evidence) error {
	last := p.IPRoute2RuleIndex + ruleSpan
	var hasTable, hasJump [2]bool
	for _, r := range s.Rules {
		if !p.touches(r) {
			continue
		}
		otherTable := r.Table > 0 && r.Table != p.IPRoute2TableIndex && !(r.Table == 254 && r.MainBypass)
		badJump := r.Goto > 0 && (!p.inBand(r.Goto) || r.Goto <= r.Priority || r.Table > 0)
		otherInterface := r.Output != "" || r.Table == p.IPRoute2TableIndex && r.Input != "" && r.Input != "lo"
		// With strict-route, a disabled IPv6 family may have an unreachable
		// rule but cannot have a table lookup or an interface jump.
		unexpectedIPv6 := r.IPv6 && len(p.Inet6Address) == 0 && (!p.StrictRoute || r.Table > 0 || r.Goto > 0 || r.Input != "")
		if !active || !p.inBand(r.Priority) || otherTable || badJump || otherInterface || unexpectedIPv6 {
			return fmt.Errorf("%w：Linux 策略路由优先级 %d 或路由表 %d 被占用", ErrConflict, r.Priority, r.Table)
		}
		family := 0
		if r.IPv6 {
			family = 1
		}
		if r.Table == p.IPRoute2TableIndex && !r.Restricted {
			hasTable[family] = true
		}
		if r.Input == p.Device && r.Goto == last {
			hasJump[family] = true
		}
		e.Rules = append(e.Rules, r)
	}
	if active && (!hasTable[0] || !hasJump[0] || len(p.Inet6Address) > 0 && (!hasTable[1] || !hasJump[1])) {
		return fmt.Errorf("%w：缺少 Linux TUN 策略路由或回环保护", ErrUnverified)
	}
	return nil
}
