package access

import (
	"errors"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"nelan/internal/app"
	"nelan/internal/network/routing"
	"nelan/internal/store"
)

func target(t *testing.T, address string) routing.Target {
	t.Helper()
	dst, err := routing.ParseTarget("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	return dst
}

func resource(id, domain string) routing.Resource {
	return routing.Resource{AppID: id, Domain: domain, Protocol: "tcp", FirstPort: 443, LastPort: 443}
}

func TestConditionsPreserveGatewayScope(t *testing.T) {
	resources := []routing.Resource{
		resource("site", "APP.Example.Test."),
		resource("wild", "*.example.test"),
		resource("all", "*"),
		resource("short", "intranet"),
		{First: netip.MustParseAddr("10.1.0.5"), Last: netip.MustParseAddr("10.1.0.18"), FirstPort: 440, LastPort: 445, Protocol: "all"},
		{First: netip.MustParseAddr("2001:db8::"), Last: netip.MustParseAddr("2001:db8::f"), FirstPort: 0, LastPort: 65535, Protocol: "tcp"},
		{Domain: "rtc.test", FirstPort: 443, LastPort: 443, Protocol: "udp"},
	}
	for _, res := range resources {
		items, err := conditions(res)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range items {
			r := rule{match: c}
			if c.network == "tcp" {
				r.grants = grant([32]byte{1}, res)
			}
			decoded, err := parseRule(r.value(), r.comment())
			if err != nil || decoded != r {
				t.Fatalf("round trip failed %q, %q: %v", r.value(), r.comment(), err)
			}
			if c.prefix.IsValid() && !strings.Contains(r.value(), ",no-resolve") {
				t.Fatal("CIDR could trigger DNS")
			}
		}
		for _, addr := range []string{"example.test:443", "app.example.test:443", "A.B.example.test.:443", "intranet:443", "unrelated.test:443", "rtc.test:443", "10.1.0.4:443", "10.1.0.5:440", "10.1.0.5:439", "10.1.0.17:443", "10.1.0.18:445", "10.1.0.18:446", "10.1.0.19:443", "[2001:db8::f]:1", "[2001:db8::10]:443"} {
			dst := target(t, addr)
			ip, _ := netip.ParseAddr(dst.Host)
			for _, dst.Network = range []string{"tcp", "udp"} {
				matched := slices.ContainsFunc(items, func(c condition) bool { return c.matches(dst, ip) })
				if matched != res.Matches(dst) {
					t.Fatalf("scope mismatch for %+v on %+v", res, dst)
				}
			}
		}
	}
}

func TestCompileBindsOverlapAndResourceChanges(t *testing.T) {
	site := resource("a", "docs.test")
	wide := resource("b", "*.test")
	a := app.AccessProfile{ID: "a", Key: [32]byte{1}, Online: true, Resources: []routing.Resource{site, site}}
	b := app.AccessProfile{ID: "b", Key: [32]byte{2}, Online: true, Resources: []routing.Resource{wide}}
	dst := target(t, "docs.test:443")
	scope := app.AccessScope{Profiles: []app.AccessProfile{a, b}}
	fromA := app.AccessRoute{ProfileID: a.ID, Key: a.Key, Resource: site}
	unpinned, err := compile(scope, nil, false)
	if err != nil || len(unpinned) != 2 {
		t.Fatalf("unexpected policy %+v: %v", unpinned, err)
	}
	if !errors.Is(unpinned.permits(dst, fromA), ErrOverlap) {
		t.Fatal("an offline owner silently resolved the conflict")
	}
	scope.Choices = []store.Choice{{Target: dst, ProfileID: a.ID}}
	fromA.Chosen = true
	if unpinned.permits(dst, fromA) == nil {
		t.Fatal("new pin active before review")
	}
	pinned, err := compile(scope, unpinned, false)
	if err != nil || !pinned[0].pin || pinned.permits(dst, fromA) != nil {
		t.Fatalf("bad pin: %+v, %v", pinned, err)
	}
	fromB := app.AccessRoute{ProfileID: b.ID, Key: b.Key, Resource: wide, Chosen: true}
	if pinned.permits(dst, fromB) == nil {
		t.Fatal("silently switched gateway")
	}
	narrower := fromA
	narrower.Resource.FirstPort = 442
	if pinned.permits(dst, narrower) == nil {
		t.Fatal("authorization survived application range change")
	}
	fromA.Chosen = false
	if pinned.permits(dst, fromA) == nil {
		t.Fatal("pin removed without review")
	}
	scope.Profiles[0].Online = false
	offline, err := compile(scope, pinned, false)
	if err != nil || !slices.Equal(offline, pinned) {
		t.Fatalf("temporary disconnect rewrote approved policy: %+v, %v", offline, err)
	}
	scope.Profiles[0].Disabled = map[string]bool{"a": true}
	disabled, err := compile(scope, pinned, false)
	if err != nil || disabled[0].grants != "" || !disabled.protects(dst) {
		t.Fatal("disabled pin lost its guard")
	}
	retired, err := compile(app.AccessScope{}, pinned, false)
	if err != nil || !retired.protects(dst) || !retired.protects(target(t, "other.test:443")) {
		t.Fatal("deleted resources lost their guards")
	}
	if n, _ := retired.counts(); n != 0 {
		t.Fatal("retired rules granted forwarding")
	}
}

func TestUnsafeResourcesAndEditedRules(t *testing.T) {
	for _, domain := range []string{"a.test,DIRECT", "a.test),(NETWORK,UDP", "*.bad.*", "a.test\n", "a..test", "127.0.0.1", "-name", "a.test.."} {
		if _, err := conditions(resource("id", domain)); err == nil {
			t.Fatalf("accepted unsafe host %q", domain)
		}
	}
	cond, err := exact(target(t, "docs.test:443"))
	if err != nil {
		t.Fatal(err)
	}
	r := rule{match: cond, grants: grant([32]byte{9}, resource("id", "docs.test"))}
	for _, changed := range []string{
		strings.Replace(r.value(), ProxyName, "DIRECT", 1),
		strings.Replace(r.value(), "NETWORK,TCP", "NETWORK,UDP", 1),
		strings.Replace(r.value(), "DST-PORT,443", "DST-PORT,0-65535", 1),
		strings.Replace(r.value(), "DOMAIN,docs.test", "DOMAIN,other.test", 1),
	} {
		if _, err := parseRule(changed, r.comment()); err == nil {
			t.Fatalf("accepted %q", changed)
		}
	}
}
