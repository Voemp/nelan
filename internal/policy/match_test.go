package policy

import (
	"slices"
	"strings"
	"testing"
)

const demo = `mode: rule
proxies:
  - {name: 网站, type: http, server: localhost}
  - {name: 节点, type: ss, udp: true}
proxy-groups:
  - name: 开发
    type: select
    proxies: [网站, 节点]
  - {name: 备用, type: fallback, proxies: [开发]}
rules:
  - DOMAIN-SUFFIX,example.org,DIRECT # 整站
  - 'DOMAIN,docs.example.org,开发' # 文档
  - MATCH,REJECT
`

var docs = Query{Host: "docs.example.org", Network: "TCP", Port: 443}

func mustParse(t testing.TB, s string) *Policy {
	t.Helper()
	p, err := Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func withRules(t testing.TB, rules ...string) *Policy {
	t.Helper()
	return mustParse(t, "rules:\n  - "+strings.Join(rules, "\n  - ")+"\n")
}

func TestOrderDefinitionsAndDuplicateIdentity(t *testing.T) {
	p := mustParse(t, demo)
	r := p.Match(docs)
	if !r.Matched || !r.Certain || r.Target != "DIRECT" || r.Rule.Index != 0 || r.Rule.Line != 11 || r.Trace[1].Status != Shadowed || p.RulesLine != 10 {
		t.Fatalf("%+v", r)
	}
	if p.DefinitionLine("开发") != 6 || p.DefinitionLine("网站") != 3 || p.DefinitionLine("DIRECT") != 0 {
		t.Fatal(p.Groups)
	}
	if !slices.Equal(p.Groups[0].Members, []string{"网站", "节点"}) || !slices.Equal(p.Groups[0].MemberLines, []int{8, 8}) {
		t.Fatal(p.Groups[0])
	}
	if !slices.Equal(p.Targets(), []string{"DIRECT", "REJECT", "REJECT-DROP", "PASS", "开发", "备用", "网站", "节点"}) {
		t.Fatal(p.Targets())
	}
	if got, ok := p.UniqueRule(p.Rules[1].Raw); !ok || got.Index != 1 {
		t.Fatal(got)
	}
	dup := withRules(t, "MATCH,DIRECT", "MATCH,DIRECT")
	if _, ok := dup.UniqueRule("MATCH,DIRECT"); ok {
		t.Fatal("ambiguous relocation")
	}
	if _, ok := p.UniqueRule("deleted"); ok {
		t.Fatal("deleted rule was relocated")
	}
}

func TestPredicates(t *testing.T) {
	q := Query{Host: "Docs.Example.Org.", Network: "tcp", IP: "203.0.113.5", Port: 443, SourceIP: "192.168.1.1", SourcePort: 1234, Process: "Browser.EXE", ProcessPath: "C:/Apps/Browser.exe", InType: "socks5", InName: "tun-in", InUser: "local", InPort: 7890, UID: 1024, DSCP: 0, HasDSCP: true}
	tests := []struct {
		rule string
		ok   bool
	}{
		{"DOMAIN,docs.example.org", true}, {"DOMAIN-SUFFIX,example.org", true}, {"DOMAIN-SUFFIX,ample.org", false},
		{"DOMAIN-KEYWORD,EXAM", true}, {"DOMAIN-REGEX,^do[a-z]{2,4}[.]example[.]org$", true}, {"DOMAIN-WILDCARD,*.ex?mple.org", true},
		{"IP-CIDR,203.0.113.0/24", true}, {"IP-CIDR6,2001:db8::/32", false}, {"IP-SUFFIX,0.0.0.5/11", false},
		{"IP-SUFFIX,0.0.1.5/11", true}, {"SRC-IP-CIDR,192.168.1.0/24", true}, {"SRC-IP-SUFFIX,0.0.1.1/16", true},
		{"GEOIP,LAN", false}, {"SRC-GEOIP,LAN", true}, {"DST-PORT,53/80/440-443", true}, {"SRC-PORT,1200-1233/1235", false},
		{"PROCESS-NAME,browser.exe", true}, {"PROCESS-PATH,C:/apps/browser.exe", true}, {"PROCESS-PATH-WILDCARD,*apps/*", true},
		{"PROCESS-NAME-REGEX,^browse.*exe$", true}, {"NETWORK,TCP", true}, {"NETWORK,udp", false}, {"IN-PORT,7890", true},
		{"IN-TYPE,SOCKS/HTTP", true}, {"IN-USER,LOCAL", false}, {"IN-NAME,first/tun-in", true}, {"DSCP,0", true}, {"UID,1024-2048", true},
		{"AND,((DOMAIN-SUFFIX,example.org),(NETWORK,TCP),(IP-CIDR,192.168.0.0/16,src))", true},
		{"OR,((NETWORK,UDP),(NOT,((DST-PORT,443))))", false},
		{"NOT,((OR,((NETWORK,UDP),(DST-PORT,80))))", true},
		{"OR,((RULE-SET,unavailable),(NETWORK,TCP))", true},
		{"AND,((RULE-SET,unavailable),(NETWORK,UDP))", false},
		{"SUB-RULE,(NETWORK,UDP)", false},
	}
	for _, tt := range tests {
		t.Run(tt.rule, func(t *testing.T) {
			p := withRules(t, tt.rule+",REJECT", "MATCH,DIRECT")
			res := p.Match(q)
			if !res.Certain || !res.Matched || (res.Target == "REJECT") != tt.ok {
				t.Fatalf("%+v", res)
			}
		})
	}
}

func TestIncompleteEvidenceDoesNotSelectFallback(t *testing.T) {
	for _, rule := range []string{
		"RULE-SET,provider,REJECT", "GEOSITE,ads,REJECT", "GEOIP,CN,REJECT", "IP-CIDR,10.0.0.0/8,REJECT",
		"PROCESS-NAME,curl,REJECT", "SRC-PORT,1234,REJECT", "IN-TYPE,HTTP,REJECT", "DSCP,0,REJECT",
		"DOMAIN-REGEX,(?=abc),REJECT", "INCOMPLETE,thing,REJECT", "NOT,((RULE-SET,remote)),REJECT",
		"OR,((NETWORK,UDP),(PROCESS-PATH,example))" + ",REJECT", "SUB-RULE,(NETWORK,TCP),sub", "DOMAIN,docs.example.org,missing",
	} {
		t.Run(rule, func(t *testing.T) {
			p := withRules(t, rule, "DOMAIN,docs.example.org,DIRECT", "MATCH,REJECT")
			r := p.Match(docs)
			if r.Certain || r.Matched || r.Target != "" || r.Rule.Line != 0 || r.Reason == "" || r.Candidate == nil || r.Candidate.Index != 1 || r.Trace[0].Status != Unknown || r.Trace[1].Status != Possible {
				t.Fatalf("%+v", r)
			}
		})
	}
	p := withRules(t, "DOMAIN,docs.example.org,DIRECT", "GEOSITE,ads,REJECT")
	if got := p.Match(docs); !got.Certain || got.Trace[1].Status != Unreached {
		t.Fatal(got)
	}
	p = withRules(t, "NETWORK,TCP,DIRECT", "MATCH,REJECT")
	if got := p.Match(Query{Host: "a.example"}); got.Certain {
		t.Fatal(got)
	}
}

func TestNoResolveAndSource(t *testing.T) {
	p := withRules(t, "IP-CIDR,192.168.0.0/16,REJECT,no-resolve", "MATCH,DIRECT")
	if r := p.Match(docs); !r.Certain || r.Target != "DIRECT" || !strings.Contains(r.Trace[0].Reason, "no-resolve") {
		t.Fatal(r)
	}
	q := docs
	q.IP = "192.168.1.2"
	if r := p.Match(q); r.Target != "REJECT" {
		t.Fatal(r)
	}
	p = withRules(t, "IP-CIDR,172.16.0.0/12,PASS", "IP-CIDR,192.168.0.0/16,REJECT,no-resolve", "MATCH,DIRECT")
	if r := p.Match(docs); r.Certain || r.Trace[1].Status != Unknown {
		t.Fatal(r)
	}
	p = withRules(t, "IP-CIDR,192.168.0.0/16,REJECT,src", "MATCH,DIRECT")
	if r := p.Match(q); r.Certain {
		t.Fatal(r)
	}
	q.SourceIP = "192.168.2.1"
	if r := p.Match(q); r.Target != "REJECT" {
		t.Fatal(r)
	}
	p = withRules(t, "IP-CIDR6,2001:db8::/32,REJECT,no-resolve")
	if r := p.Match(Query{IP: "2001:db8::1234"}); r.Target != "REJECT" {
		t.Fatal(r)
	}
}
