package core

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"

	"github.com/metacubex/mihomo/tunnel"
)

const localDNS = "dns: {enable: true, nameserver: [rcode://refused]}\n"

func digest(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

func TestReviewRetainsSingleDocumentAndRedacts(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	source := fmt.Sprintf(`# comment
x-extension: unchanged
mixed-port: %d
proxies:
  - {name: private, type: socks5, server: 127.0.0.1, port: 8080, username: fixture-only}
proxy-groups:
  - {name: 首选, type: select, proxies: [后备, private, DIRECT]}
  - {name: 后备, type: select, proxies: [REJECT, DIRECT]}
rules:
  - DOMAIN,host.test,首选
  - MATCH,后备
`, l.Addr().(*net.TCPAddr).Port)
	source = strings.ReplaceAll(source, "\n", "\r\n")
	state, mode := tunnel.Status(), tunnel.Mode()
	plan, err := review(source)
	if err != nil {
		t.Fatal(err)
	}
	p := plan.preview()
	if p.Revision != digest(source) || string(plan.doc.Raw) != source || p.Running || state != tunnel.Status() || mode != tunnel.Mode() {
		t.Fatal("review changed raw YAML or global state")
	}
	if len(p.Groups) != 2 || p.Groups[0].Name != "首选" || !slices.Equal(p.Groups[0].All, []string{"后备", "private", "DIRECT"}) || p.Groups[1].Name != "后备" {
		t.Fatal("out-of-order groups")
	}
	if len(p.Rules) != 2 || p.Rules[0].Line != 10 || p.Rules[1].Text != "MATCH,后备" || p.Rules[0].Hits != 0 {
		t.Fatal("invalid rule projection")
	}
	b, err := json.Marshal(p)
	if err != nil || strings.Contains(string(b), "fixture-only") || strings.Contains(string(b), "username") {
		t.Fatal("sensitive node fields leaked")
	}
}

func TestReviewGuardsBeforeMihomo(t *testing.T) {
	for _, s := range []string{
		"", "rules: [", "rules: []\n---\nrules: []", "allow-lan: true", "bind-address: 0.0.0.0",
		"mixed-port: 70000", "socks-port: 1234", "port: 1234", "listeners: [{name: lan, type: http, port: 1234}]",
		"external-controller: 127.0.0.1:9000", "external-controller-unix: fixture-only", "external-ui: ../fixture-only",
		"tun: {enable: true}", "tun: {file-descriptor: 5}", "tun: {auto-redirect: true}", "routing-mark: 111",
		"tun: {auto-route: true}", "tun: {auto-detect-interface: true}", "tun: {include-uid: [123]}",
		"tun: {route-address: [0.0.0.0/0]}", "tun: {device: tun0}",
		"interface-name: wifi0", "ntp: {enable: true}", "iptables: {enable: true}", "geo-auto-update: true",
		"proxy-providers: {source: {type: http, url: 'http://127.0.0.1/fixture-only'}}",
		"rule-providers: {source: {type: file, path: ../fixture-only}}", "tls: {private-key: ../fixture-only}",
		"profile: {store-fake-ip: true}", "profile: {store-selected: true}", "sniffer: {enable: true}",
		"sniffer: {enable: false, force-domain: ['geosite:cn']}", "sniffer: {skip-dst-address: ['geoip:cn']}",
		"proxies: [{name: a, type: http, server: 127.0.0.1, port: 8888, private_key: ../fixture-only}]",
		"proxies: [{name: a, type: socks5, server: 198.18.0.2, port: 5555}]",
		"proxies: [{name: a, type: direct, interface_name: lo}]",
		"proxies: [{name: a, type: wireguard}]", "proxies: [{name: a, type: direct, dialer-proxy: a}]",
		"proxy-groups: [{name: loop, type: select, proxies: [loop]}]", "proxy-groups: [{name: test, type: fallback, proxies: [DIRECT]}]",
		"proxy-groups: [{name: test, type: select, proxies: [DIRECT], interval: 1}]",
		"proxy-groups: [{name: test, type: select, proxies: [DIRECT], INTERVAL: 1}]",
		"proxy-groups: [{name: test, type: fallback, url: 'http://127.0.0.1:8888', proxies: [DIRECT], Timeout: -1}]",
		"dns: {enable: true}", "dns: {listen: 127.0.0.1:53}", "dns: {enable: true, nameserver: [198.18.0.2]}",
		"dns: {enable: true, nameserver: [system://]}", "dns: {fallback: [127.0.0.1]}",
		"dns: {enable: true, nameserver: [system]}", "dns: {respect-rules: true}",
		"dns: {enable: true, nameserver: [false]}", "dns: {enable: true, nameserver: [null]}",
		"dns: {enable: true, nameserver: [192.0.2.53, ' ']}",
		"hosts: {a.test: 198.18.0.2}", "rules: ['DOMAIN,https://example.test/fixture-only,DIRECT']",
		"dns: {fake-ip-filter: ['geosite:cn']}", "dns: {nameserver-policy: {'geosite:cn': 127.0.0.1}}",
		"rules: ['GEOIP,CN,DIRECT']", "rules: ['GEOSITE,CN,DIRECT']", "rules: ['AND,((GEOIP,CN),(NETWORK,TCP)),DIRECT']",
		"rules: ['IP-CIDR,not-an-ip,DIRECT']", "rules: ['MATCH,absent']", "rules: ['PROCESS-NAME,app,DIRECT']",
		"base: &forbidden {external-controller: 127.0.0.1:9999}\n<<: *forbidden", "hosts: {a.test: a.test}",
	} {
		if _, err := review(s); err == nil || strings.Contains(err.Error(), "fixture-only") {
			t.Errorf("expected sanitized rejection of %q, got %v", s, err)
		}
	}
	if _, err := review(strings.Repeat("x", MaxYAML+1)); err == nil {
		t.Fatal("oversized YAML accepted")
	}
}

func TestReviewMobileTemplate(t *testing.T) {
	for _, s := range []string{
		localDNS + "rules: ['MATCH,DIRECT']",
		"dns: {enable: true, enhanced-mode: fake-ip, nameserver: [127.0.0.1:15353]}\nmode: rule\nipv6: false\ntun: {enable: false}",
		"proxy-groups: [{name: auto, type: fallback, url: 'http://127.0.0.1:9876/check', interval: 60, proxies: [REJECT,DIRECT]}]",
		"base: &off {enable: false}\ntun: *off\nprofile: {store-selected: false}\nfind-process-mode: off",
		"tun: {enable: false, auto-route: false, auto-detect-interface: false}",
	} {
		if _, err := review(s); err != nil {
			t.Errorf("review rejected mobile profile %q: %v", s, err)
		}
	}
}
