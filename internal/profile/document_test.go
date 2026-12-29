package profile

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func mustParse(t *testing.T, raw string) *Document {
	t.Helper()
	d, err := Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestParsePreservesSourceAndOrder(t *testing.T) {
	raw := `# 首页
mixed-port: 7890
tun: {enable: true, stack: mixed}
未知: &base {type: socks5, server: node.example, port: 7788}
proxies:
  - {name: 东京, <<: *base}
  - {name: 台北, <<: [*base], port: 443}
proxy-groups:
  - name: 开发
    type: select
    proxies:
      - 台北
      - 东京 # 手动顺序
  - {name: GLOBAL, type: select, proxies: [开发, DIRECT]}
rules:
  - DOMAIN,docs.example,开发
  - DOMAIN,docs.example,开发
  - IP-CIDR,127.0.0.0/8,DIRECT,no-resolve
  - MATCH,GLOBAL`
	raw = "\ufeff" + strings.ReplaceAll(raw, "\n", "\r\n")
	b := []byte(raw)
	d, err := Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	b[0] = 'x'
	if string(d.Raw) != raw || d.MixedPort != 7890 || !d.Tun {
		t.Fatal("lost input or controls")
	}
	if d.Version != mustParse(t, raw).Version || d.Version == mustParse(t, raw+"\n").Version {
		t.Fatal("version must reflect exact bytes")
	}
	if len(d.Proxies) != 2 || d.Proxies[0].Server != "node.example" || d.Proxies[0].Port != 7788 || d.Proxies[1].Port != 443 {
		t.Fatal("YAML merge precedence")
	}
	if len(d.Groups) != 2 || d.Groups[0].Name != "开发" || d.Groups[1].Name != "GLOBAL" || d.Groups[0].Members[0].Name != "台北" || d.Groups[0].Members[1].Line != 13 {
		t.Fatal("group/member order or position")
	}
	if len(d.Rules) != 4 || d.Rules[1].Line != 17 || d.Rules[2].Target != "DIRECT" || d.Rules[2].Payload != "127.0.0.0/8" || d.Rules[2].Params[0] != "no-resolve" || d.Rules[3].Type != "MATCH" {
		t.Fatal("rule order/metadata")
	}
	for path, line := range map[string]int{"mixed-port": 2, "tun.enable": 3, "proxies[1].port": 7, "proxy-groups[0].proxies[1]": 13, "rules[2]": 18} {
		ref, ok := d.Locate(path)
		if !ok || ref.Line != line || ref.Version != d.Version || ref.Column < 1 {
			t.Errorf("wrong position for %s", path)
		}
	}
}

func TestResolveHistoricalLocation(t *testing.T) {
	v1 := mustParse(t, "proxies: [{name: a, type: direct}, {name: b, type: direct}]\nrules: ['MATCH,a','MATCH,b','MATCH,b']\n")
	v2 := mustParse(t, "proxies: [{name: b, type: direct}, {name: a, type: direct}]\nrules: ['MATCH,b','MATCH,a']\n")
	for before, after := range map[string]string{"proxies[0]": "proxies[1]", "proxies[0].type": "proxies[1].type", "rules[0]": "rules[1]"} {
		ref, _ := v1.Locate(before)
		got, ok := v2.Resolve(ref)
		if !ok || got.Path != after || got.Version != v2.Version {
			t.Fatalf("%s didn't move to %s", before, after)
		}
	}
	if _, ok := v2.Resolve(v1.Rules[2].Location); ok {
		t.Error("ambiguous old location")
	}
	if _, ok := v1.Resolve(v2.Rules[0].Location); ok {
		t.Error("ambiguous destination")
	}
	if _, ok := v1.Resolve(v1.Rules[2].Location); !ok {
		t.Error("same version")
	}
	if _, ok := mustParse(t, "rules: ['MATCH,DIRECT']").Resolve(v1.Rules[0].Location); ok {
		t.Error("deleted rule")
	}
}

func TestProviderAndLogicalRuleReferences(t *testing.T) {
	d := mustParse(t, `proxy-providers:
  remote.feed: {type: http, url: "https://provider.invalid/"}
rule-providers:
  private: {type: file, path: ./private.yaml}
proxy-groups:
  - {name: auto, type: url-test, use: [remote.feed]}
  - {name: all, type: select, include-all: true}
  - {name: relay, type: future-extension, proxies: [all, auto, REJECT-DROP, COMPATIBLE]}
sub-rules:
  work:
    - MATCH,PASS-RULE
rules:
  - RULE-SET,private,relay
  - AND,((NETWORK,udp),(RULE-SET,private)),DIRECT
  - SUB-RULE,(NETWORK,tcp),work
  - MATCH,PASS
`)
	if d.Groups[0].Use[0].Name != "remote.feed" || !d.Groups[1].IncludeAll || d.Rules[1].Payload != "((NETWORK,udp),(RULE-SET,private))" {
		t.Error("missing provider or nested rule metadata")
	}
	if _, ok := d.Locate("proxy-providers[\"remote.feed\"].url"); !ok {
		t.Error("dotted provider key")
	}
}

func TestRejectInvalidStructureOrGraph(t *testing.T) {
	for name, raw := range map[string]string{
		"empty": "", "sequence": "- foo", "multidoc": "{}\n---\n{}", "trailing syntax": "{}\n---\nb: [", "syntax": "a: [",
		"non utf8": string([]byte{0xff}), "duplicate": "dns: {enable: true, enable: false}",
		"alias loop": "a: &a [*a]", "merge": "x: {<<: 3}", "mapping key": "? [a, b]\n: true",
		"big port": "mixed-port: 65536", "port float": "mixed-port: 2.5", "negative port": "port: -1",
		"tun shape": "tun: true", "bad enable": "tun: {enable: [true]}", "bad flag": "tun: {enable: maybe}",
		"bad nodes": "proxies: {}", "node type": "proxies: [{name: bad}]",
		"group member":     "proxy-groups: [{name: a, type: select, proxies: [unknown]}]",
		"unknown provider": "proxy-groups: [{name: a, type: select, use: [unknown]}]",
		"rule target":      "rules: ['DOMAIN,foo,missing']", "bad rule": "rules: ['DOMAIN,foo']",
		"missing ruleset":       "rules: ['RULE-SET,absent,DIRECT']",
		"nested ruleset":        "rules: ['AND,((NETWORK,udp),(RULE-SET,absent)),DIRECT']",
		"subrule":               "rules: ['SUB-RULE,(NETWORK,tcp),absent']",
		"subrule loop":          "sub-rules: {a: ['SUB-RULE,(NETWORK,tcp),b'], b: ['SUB-RULE,(NETWORK,tcp),a']}",
		"group cycle":           "proxy-groups: [{name: a, type: select, proxies: [b]}, {name: b, type: select, proxies: [a]}]",
		"dialer cycle":          "proxies: [{name: a, type: direct, dialer-proxy: b}]\nproxy-groups: [{name: b, type: select, proxies: [a]}]",
		"provider dialer cycle": "proxy-providers: {p: {type: file, override: {dialer-proxy: a}}}\nproxy-groups: [{name: a, type: select, use: [p]}]",
		"cross duplicate":       "proxies: [{name: a, type: direct}]\nproxy-groups: [{name: a, type: select, proxies: [DIRECT]}]",
	} {
		t.Run(name, func(t *testing.T) {
			b := []byte(raw)
			got, err := Parse(b)
			var problem *ValidationError
			if got != nil || !errors.As(err, &problem) {
				t.Errorf("expected validation error, got %v", err)
			}
			if !bytes.Equal(b, []byte(raw)) {
				t.Error("input edited")
			}
		})
	}
}

func TestErrorNeverContainsRawValue(t *testing.T) {
	for _, raw := range []string{"url: *syntheticPrivateValue", "secret: syntheticPrivateValue\nsecret: bad", "rules: ['MATCH,syntheticPrivateValue']"} {
		_, err := Parse([]byte(raw))
		if err == nil || strings.Contains(err.Error(), "syntheticPrivateValue") {
			t.Fatal("unsanitized validation error")
		}
	}
}

func TestRejectMalformedKnownFieldsAndReferences(t *testing.T) {
	for _, src := range []string{
		"listeners: wrong",
		"listeners: [false]",
		"listeners: [{name: in, type: http, port: 8001, proxy: missing}]",
		"dns: {enable: invalid}",
		"dns: {nameserver-policy: {'rule-set:missing': system}}",
		"dns: {fake-ip-filter-mode: rule, fake-ip-filter: ['RULE-SET,missing,fake-ip']}",
		"proxies: [{name: a, type: socks5, server: [], port: 80}]",
		"proxies: [{name: a, type: socks5, port: -1}]",
		"proxies: [{name: a, type: socks5, port: '65536'}]",
		"proxies: [{name: a, type: direct, dialer-proxy: [DIRECT]}]",
		"proxy-groups: [{name: g, type: select, include-all: maybe}]",
	} {
		if _, err := Parse([]byte(src)); err == nil {
			t.Errorf("accepted invalid field %q", src)
		}
	}
}
