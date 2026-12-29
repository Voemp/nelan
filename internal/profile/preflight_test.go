package profile

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestDependencyInventoryDoesNotExposeValues(t *testing.T) {
	d := mustParse(t, `proxy-providers:
  first:
    type: http
    url: https://host.invalid/fakePrivateInput
    interval: 3600
    path: ./fakePrivateInput/cache.yaml
    health-check: {enable: true, interval: 60, url: 'https://host.invalid/ping'}
  second: {type: inline, payload: []}
rule-providers:
  docs: {type: file, path: ./fakePrivateInput/docs.yaml}
tls:
  certificate: ./fakePrivateInput/cert.pem
  private-key: |
    -----BEGIN PRIVATE KEY-----
    fakePrivateInput
    -----END PRIVATE KEY-----
  custom-certificates: [./example.crt]
geox-url:
  geosite: https://host.invalid/geosite.dat
external-ui: ./ui
external-ui-url: https://host.invalid/fakePrivateInput
`)
	want := []string{"proxy-providers.first.url", "proxy-providers.first.path", "proxy-providers.first.health-check.url", "rule-providers.docs.path", "tls.certificate", "tls.custom-certificates[0]", "geox-url.geosite", "external-ui", "external-ui-url"}
	if len(d.Dependencies) != len(want) {
		t.Fatalf("got %d dependencies", len(d.Dependencies))
	}
	for i, dep := range d.Dependencies {
		if dep.Path != want[i] || dep.Version != d.Version || dep.Line == 0 {
			t.Fatalf("wrong dependency %d", i)
		}
	}
	if !d.Dependencies[0].Remote || d.Dependencies[0].Interval != 3600 || !d.Dependencies[1].Cache || d.Dependencies[2].Interval != 60 || d.Dependencies[3].Remote || d.Dependencies[3].Cache {
		t.Error("incorrect update or cache status")
	}
	out, err := json.Marshal(d.Dependencies)
	if err != nil || strings.Contains(string(out), "fakePrivateInput") || strings.Contains(string(out), "host.invalid") {
		t.Error("exposed dependency value")
	}
}

func TestPortCheckDistinguishesHostsAndProtocols(t *testing.T) {
	d := mustParse(t, `mixed-port: 7890
port: 7890
socks-port: 0
external-controller: 127.0.0.2:7890
external-controller-tls: "[::1]:7890"
dns:
  enable: true
  listen: 0.0.0.0:7890
listeners:
  - {name: extra, type: mixed, listen: 127.0.0.1, port: 7891, udp: false}
  - {name: alt, type: tuic, listen: 127.0.0.1, port: 7891}
`)
	conflicts := d.CheckPorts(nil)
	if len(conflicts) != 3 || conflicts[0].Path != "port" || conflicts[1].Path != "dns.listen" || conflicts[2].Network != "udp" {
		t.Errorf("unexpected static overlaps %v", conflicts)
	}
	var calls int
	conflicts = d.CheckPorts(func(network, address string) error {
		calls++
		if network == "udp" && address == "127.0.0.1:7891" {
			return errors.New("address in use")
		}
		return nil
	})
	if calls != 6 || len(conflicts) != 4 || conflicts[3].Path != "listeners[1].port" || conflicts[3].OtherPath != "" {
		t.Fatal("probe wasn't applied to distinct listeners")
	}
}

func TestPortCheckNeverResolvesHostnames(t *testing.T) {
	d := mustParse(t, "allow-lan: true\nbind-address: '*'\nport: 8001\nexternal-controller: '127.0.0.1:8001'\ndns: {enable: false, listen: ':8001'}")
	if len(d.Listeners) != 2 || len(d.CheckPorts(nil)) != 1 {
		t.Error("wrong wildcard overlap")
	}
	if ProbePort("tcp", "never-resolve.invalid:80") == nil || ProbePort("tcp", "invalid") == nil || ProbePort("sctp", "127.0.0.1:1") == nil {
		t.Error("invalid probes must short-circuit")
	}
}

func TestListenerRangesAndPolicyReferences(t *testing.T) {
	d := mustParse(t, `port: 8002
proxies: [{name: jump, type: socks5, server: relay.example, port: '443'}]
listeners:
 - {name: range, type: http, port: '8000-8003,8100-8102', rule: fallback, proxy: jump}
rule-providers:
  docs: {type: inline, behavior: domain, payload: [example.org]}
dns:
  nameserver-policy: {'rule-set:docs': system}
  fake-ip-filter-mode: rule
  fake-ip-filter: ['RULE-SET,docs,fake-ip']
`)
	if d.Proxies[0].Port != 443 {
		t.Error("quoted decimal proxy port")
	}
	c := d.CheckPorts(func(_ string, address string) error {
		if address == ":8101" {
			return errors.New("occupied")
		}
		return nil
	})
	if len(c) != 2 || c[0].Port != 8002 || c[0].OtherPath != "port" || c[1].Port != 8101 || c[1].OtherPath != "" {
		t.Fatal("range checks", c)
	}
}
