package tunguard

import (
	"net/netip"
	"slices"
	"strings"
	"testing"
)

func mustPlan(t *testing.T, raw string) Plan {
	t.Helper()
	p, err := ParsePlan([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestParseMihomoDefaults(t *testing.T) {
	p := mustPlan(t, "tun: {enable: true}")
	if !p.Enable || !p.AutoRoute || p.IPRoute2TableIndex != 2022 || p.IPRoute2RuleIndex != 9000 ||
		!slices.Equal(p.Inet4Address, []netip.Prefix{netip.MustParsePrefix("198.18.0.1/30")}) ||
		!slices.Equal(p.Inet6Address, []netip.Prefix{netip.MustParsePrefix("fdfe:dcba:9876::1/126")}) {
		t.Fatalf("defaults: %+v", p)
	}
	if mustPlan(t, "mixed-port: 7890").Enable {
		t.Fatal("missing tun must be disabled")
	}
	custom := mustPlan(t, `ipv6: false
dns: {fake-ip-range: 198.19.8.5/16}
tun:
  enable: true
  device: mytun
  auto-route: false
  inet4-address: [10.99.0.1/24]
  inet6-address: [fd00::1/126]
  iproute2-table-index: 7700
  iproute2-rule-index: 12000
  route-address: [10.0.0.0/8]
  inet4-route-address: [172.16.0.0/12]
  inet6-route-address: ['2001:db8::/32']
  inet4-route-exclude-address: [10.1.0.0/16]
`)
	if custom.AutoRoute || custom.Device != "mytun" || custom.Inet4Address[0].String() != "198.19.8.5/30" || len(custom.Inet6Address) != 0 ||
		custom.IPRoute2TableIndex != 7700 || custom.IPRoute2RuleIndex != 12000 || len(custom.RouteAddress) != 3 || len(custom.RouteExcludeAddress) != 1 {
		t.Fatalf("custom plan: %+v", custom)
	}
}

func TestParsePlanFailsClosedAndRedactsInput(t *testing.T) {
	for _, raw := range []string{
		"", "tun: [", "tun: {enable: true, enable: false}", "tun: {}\ntun: {}",
		"tun: {enable: true}\n---\ntun: {enable: false}",
		"tun: {enable: sensitive}", "tun: {enable: true, route-address: [sensitive]}",
		"dns: {fake-ip-range: sensitive}", "dns: {fake-ip-range: '2001:db8::/64'}",
		"tun: {enable: true, file-descriptor: 42}", "tun: {enable: true, route-address-set: [sensitive]}",
		"tun: {enable: true, route-exclude-address-set: [x]}", "listeners: [{type: tun, name: sensitive}]",
		"iptables: {enable: true}",
	} {
		if _, err := ParsePlan([]byte(raw)); err == nil || strings.Contains(err.Error(), "sensitive") {
			t.Fatalf("unsafe parse %q: %v", raw, err)
		}
	}
}

func TestResolveDeviceAndIPv6(t *testing.T) {
	p := mustPlan(t, "tun: {enable: true}")
	s := Snapshot{Platform: "darwin", Interfaces: []Interface{
		{Name: "utun2", Index: 2}, {Name: "utun0", Index: 1, Addresses: []netip.Prefix{netip.MustParsePrefix("fe80::1/64")}},
	}}
	actual, err := p.resolve(s)
	if err != nil || actual.Device != "utun1" || len(actual.Inet6Address) != 0 {
		t.Fatalf("automatic macOS name: %+v %v", actual, err)
	}
	ambiguous := p
	ambiguous.Device = "utun01"
	if _, err := ambiguous.resolve(s); err == nil {
		t.Fatal("accepted an ambiguous utun number")
	}
	s.Platform = "windows"
	s.ForceIPv6 = true
	actual, err = p.resolve(s)
	if err != nil || actual.Device != "Meta" || len(actual.Inet6Address) != 1 {
		t.Fatalf("automatic Windows name: %+v %v", actual, err)
	}
	s.ForceIPv6 = false
	s.Platform = "linux"
	s.Interfaces[0].Addresses = []netip.Prefix{netip.MustParsePrefix("2001:db8::123/64")}
	actual, err = p.resolve(s)
	if err != nil || actual.Device != "Meta" || len(actual.Inet6Address) != 1 {
		t.Fatalf("automatic Linux name: %+v %v", actual, err)
	}
}

func TestPlanPerFamilyRoutesAndExclusions(t *testing.T) {
	p := mustPlan(t, "tun: {enable: true}")
	for _, platform := range []string{"windows", "linux"} {
		result, err := p.targets(platform)
		if err != nil || !slices.Equal(result, []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0"), netip.MustParsePrefix("::/0")}) {
			t.Fatalf("%s: %v %v", platform, result, err)
		}
	}
	result, err := p.targets("darwin")
	if err != nil || len(result) != 16 || result[0].String() != "1.0.0.0/8" || result[7].String() != "128.0.0.0/1" ||
		result[8].String() != "100::/8" || result[15].String() != "8000::/1" {
		t.Fatalf("macOS split ranges %v: %v", result, err)
	}
	p.RouteAddress = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	p.RouteExcludeAddress = []netip.Prefix{netip.MustParsePrefix("10.128.0.0/9")}
	result, err = p.targets("windows")
	if err != nil || len(result) != 2 || result[0].String() != "10.0.0.0/9" || result[1].String() != "::/0" {
		t.Fatalf("exclusions %v: %v", result, err)
	}
	result, err = p.targets("darwin")
	if err != nil || !slices.Contains(result, netip.MustParsePrefix("198.18.0.0/30")) {
		t.Fatalf("missing utun network: %v, %v", result, err)
	}
	p.AutoRoute = false
	if result, err = p.targets("darwin"); err != nil || len(result) != 0 {
		t.Fatalf("manual routing: %v, %v", result, err)
	}
}

func TestPlanUnsafeSelections(t *testing.T) {
	for _, tc := range []struct{ os, options string }{
		{"linux", "iproute2-table-index: 254"}, {"linux", "iproute2-rule-index: -1"},
		{"linux", "device: 'bad name'"}, {"linux", "auto-redirect: true"},
		{"windows", "strict-route: true"}, {"linux", "auto-route: false"},
		{"windows", "route-address: [10.1.2.3/8]"}, {"windows", "inet6-address: [10.0.0.1/30]"},
		{"windows", "route-address: [10.0.0.0/8,10.0.0.0/8]"}, {"unsupported", "auto-route: true"},
	} {
		p := mustPlan(t, "tun: {enable: true, "+tc.options+"}")
		resolved, err := p.resolve(Snapshot{Platform: tc.os, ForceIPv6: true})
		if err == nil {
			_, err = resolved.targets(tc.os)
		}
		if err == nil {
			t.Fatalf("accepted %+v", tc)
		}
	}
}
