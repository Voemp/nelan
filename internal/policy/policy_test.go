package policy

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestGroupResolution(t *testing.T) {
	p := mustParse(t, strings.Split(demo, "rules:")[0]+`  - {name: 关, type: select, disable-udp: true, proxies: [DIRECT]}
  - {name: 外部, type: select, use: [provider]}
  - {name: 环, type: select, proxies: [环]}
rules:
  - DOMAIN,external.org,外部
  - DOMAIN,cycle.org,环
  - MATCH,PASS
  - MATCH,关
  - MATCH,网站
  - MATCH,备用
  - MATCH,REJECT
`)
	q := Query{Host: "example.org", Network: "UDP"}
	r := p.Match(q)
	if r.Certain || r.Candidate == nil || r.Candidate.Target != "REJECT" || r.Trace[5].Status != Unknown {
		t.Fatal(r)
	}
	for _, i := range []int{2, 3, 4} {
		if r.Trace[i].Status != Skipped {
			t.Fatal(r.Trace[i])
		}
	}
	if r = p.MatchWith(q, map[string]string{"开发": "网站"}); !r.Certain || r.Target != "REJECT" {
		t.Fatal(r)
	}
	if r = p.MatchWith(q, map[string]string{"开发": "节点"}); !r.Certain || r.Target != "备用" || !slices.Equal(r.Path, []string{"备用", "开发", "节点"}) {
		t.Fatal(r)
	}
	if r = p.MatchWith(q, map[string]string{"开发": "旧选择"}); r.Certain {
		t.Fatal(r)
	}
	for _, h := range []string{"external.org", "cycle.org"} {
		q.Host = h
		if r = p.Match(q); r.Certain {
			t.Fatal(r)
		}
	}
	p = mustParse(t, strings.Replace(demo, "example.org,DIRECT", "example.org,开发", 1))
	if r = p.Match(docs); r.Target != "开发" || !slices.Equal(r.Path, []string{"开发"}) {
		t.Fatal(r)
	}
}

func TestUDPDefaultsAndAliases(t *testing.T) {
	p := mustParse(t, `defaults: &default {type: ss, udp: true, password: secret-placeholder}
proxies:
  - {name: a, <<: *default, udp: false}
  - {name: b, <<: *default}
  - {name: c, type: ss}
  - {name: d, type: tuic}
rules:
  - MATCH,a
  - MATCH,c
  - MATCH,b
  - MATCH,d
`)
	r := p.Match(Query{Host: "test", Network: "udp"})
	if r.Target != "b" || r.Trace[0].Status != Skipped || r.Trace[1].Status != Skipped || r.Trace[3].Status != Shadowed {
		t.Fatal(r)
	}
	js, err := json.Marshal(p)
	if err != nil || strings.Contains(string(js), "secret-placeholder") {
		t.Fatal("proxy fields leaked")
	}
}

func TestModeAndImplicitFallback(t *testing.T) {
	for mode, target := range map[string]string{"direct": "DIRECT", "global": "GLOBAL", "rule": "REJECT", "unknown": ""} {
		p := mustParse(t, "mode: "+mode+"\nrules: ['MATCH,REJECT']")
		r := p.Match(docs)
		if r.Target != target || r.Matched != (mode == "rule") || r.Certain != (target != "") {
			t.Fatal(r)
		}
	}
	p := mustParse(t, "mixed-port: 8080")
	if r := p.Match(docs); r.Matched || !r.Certain || r.Target != "DIRECT" {
		t.Fatal(r)
	}
	if r := p.Match(Query{}); r.Certain {
		t.Fatal(r)
	}
}

func TestParseValidation(t *testing.T) {
	for _, invalid := range []string{
		"", "- other", "{}\n---\n{}\n", "rules: []\nrules: []", "rules: invalid", "rules: [null]", "rules: [123]",
		"rules: ['DOMAIN,x']", "rules: ['MATCH,DIRECT,abc']", "rules: ['IP-CIDR,not-an-ip,DIRECT']",
		"rules: ['DST-PORT,70000,DIRECT']", "rules: ['NETWORK,TLS,DIRECT']", "rules: ['NOT,((NETWORK,UDP),(NETWORK,TCP)),DIRECT']",
		"rules: ['OR,((NETWORK,UDP),),DIRECT']", "rules: ['AND,((NETWORK,UDP),DIRECT']",
		"proxies: [{name: duplicate}, {name: duplicate}]", "proxies: [{type: http}]",
		"proxy-groups: [{name: group, proxies: x}]", "loop: &a {<<: *a}\n<<: *a",
	} {
		if _, err := Parse([]byte(invalid)); err == nil {
			t.Errorf("accepted %q", invalid)
		}
	}
}

func TestNewQuery(t *testing.T) {
	for in, want := range map[string]string{
		"Example.ORG.": "example.org", "https://name:pass@example.org/path?secret=value": "example.org:443",
		"http://example.org:8080": "example.org:8080", "10.2.0.4:80": "10.2.0.4:80", "[2001:db8::1]:443": "[2001:db8::1]:443",
		"[::1]": "::1", "::1": "::1",
	} {
		got, err := NewQuery(in, "tcp")
		if err != nil || got.Address() != want || got.Network != "TCP" {
			t.Fatalf("%q %+v %v", in, got, err)
		}
	}
	for _, invalid := range []string{"", ":80", "x:65536", "x:0", "x:abc", "abc def", "ftp://user@example.org", "a@b", "[]", "[example.org]", "x/path"} {
		if _, err := NewQuery(invalid, "tcp"); err == nil {
			t.Error(invalid)
		}
	}
	if _, err := NewQuery("server", "icmp"); err == nil {
		t.Fatal("unknown protocol")
	}
}
