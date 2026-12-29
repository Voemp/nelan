package policy

import (
	"bytes"
	"slices"
	"strings"
	"testing"
)

func TestSurgicalEdits(t *testing.T) {
	const prefix = "\uFEFFmode: rule  # 保留\ncustom: &node {example: '  value  '}\nrules: # 优先级\n"
	const first = "  - DOMAIN-SUFFIX,example.org,DIRECT # 全站\n"
	const second = "  # 具体站点\n  - 'DOMAIN,docs.example.org,REJECT'  # 文档\n"
	const third = "  - \"MATCH,DIRECT\"\n"
	const suffix = "dns: {enable: false}\nopaque: *node"
	for _, nl := range []string{"\n", "\r\n"} {
		wrap := func(v string) string { return strings.ReplaceAll(prefix+v+suffix, "\n", nl) }
		original := wrap(first + second + third)
		originalBytes := []byte(original)
		p, err := Parse(originalBytes)
		if err != nil {
			t.Fatal(err)
		}
		originalBytes[0] = '!' // the parsed version owns its bytes
		test := func(want string) func([]byte, error) {
			t.Helper()
			return func(got []byte, err error) {
				t.Helper()
				if err != nil || string(got) != wrap(want) {
					t.Fatalf("got %q, err %v\nwant %q", got, err, wrap(want))
				}
				if len(got) > 0 {
					got[0] = '!'
				}
				if string(p.raw) != original {
					t.Fatal("mutated snapshot")
				}
			}
		}
		test(second + first + third)(p.Swap(0, 1))
		test(third + second + first)(p.Swap(0, 2))
		test(second + third + first)(p.Move(0, 2))
		test(third + first + second)(p.Move(2, 0))
		test(first + second + third)(p.Move(2, 2))
		test(first + "  - NETWORK,UDP,DIRECT\n" + second + third)(p.Insert(1, "NETWORK,UDP,DIRECT"))
		test(first + second + third + "  - NETWORK,TCP,DIRECT\n")(p.Insert(3, "NETWORK,TCP,DIRECT"))
		test(second + third)(p.Delete(0))
		test(first + second)(p.Delete(2))
		test(first + strings.Replace(second, "REJECT", "DIRECT", 1) + third)(p.Retarget(1, "DIRECT"))
		test(first + second + "  - \"MATCH,REJECT\"\n")(p.Replace(2, "MATCH,REJECT"))
	}
}

func TestNewAndEmptyList(t *testing.T) {
	for _, pair := range [][2]string{
		{"rules:", "rules: [\"MATCH,DIRECT\"]"},
		{"rules:  # note\n", "rules: [\"MATCH,DIRECT\"]  # note\n"},
		{"rules: null", "rules: [\"MATCH,DIRECT\"]"},
		{"rules: []", "rules: [\"MATCH,DIRECT\"]"},
		{"rules: [ ]", "rules: [\"MATCH,DIRECT\" ]"},
		{"mode: rule", "mode: rule\nrules:\n  - MATCH,DIRECT"},
		{"mode: rule\n...\n", "mode: rule\nrules:\n  - MATCH,DIRECT\n...\n"},
		{"{}", "{rules: [\"MATCH,DIRECT\"]}"},
		{"{mode: rule}", "{rules: [\"MATCH,DIRECT\"], mode: rule}"},
	} {
		p := mustParse(t, pair[0])
		got, err := p.Insert(0, "MATCH,DIRECT")
		if err != nil || string(got) != pair[1] {
			t.Errorf("input %q got %q err %v want %q", pair[0], got, err, pair[1])
		}
	}
	for _, pair := range [][2]string{
		{"rules: # keep\n  - MATCH,DIRECT", "rules: [] # keep"},
		{"rules:\r\n- MATCH,DIRECT\r\nmode: rule\r\n", "rules: []\r\nmode: rule\r\n"},
		{"rules: ['MATCH,DIRECT',]", "rules: []"},
	} {
		got, err := mustParse(t, pair[0]).Delete(0)
		if err != nil || string(got) != pair[1] {
			t.Errorf("got %q err %v want %q", got, err, pair[1])
		}
	}
}

func TestFlowLayoutAndEscapes(t *testing.T) {
	const src = `{备注: "保持原文", rules: ['DOMAIN,don''t.org,DIRECT', "DOMAIN,引用\",REJECT", 'MATCH,REJECT']} # end`
	p := mustParse(t, src)
	got, err := p.Swap(0, 2)
	if err != nil || string(got) != `{备注: "保持原文", rules: ['MATCH,REJECT', "DOMAIN,引用\",REJECT", 'DOMAIN,don''t.org,DIRECT']} # end` {
		t.Fatalf("%q %v", got, err)
	}
	got, err = p.Retarget(1, "DIRECT")
	if err != nil || string(got) != strings.Replace(src, ",REJECT", ",DIRECT", 1) {
		t.Fatalf("%q %v", got, err)
	}
	got, err = p.Replace(0, "DOMAIN,it's.test,REJECT")
	if err != nil || !bytes.Contains(got, []byte("it''s.test")) {
		t.Fatalf("%q %v", got, err)
	}
	for i := 0; i <= len(p.Rules); i++ {
		out, err := p.Insert(i, "DOMAIN,x.org,DIRECT")
		if err != nil {
			t.Fatal(err)
		}
		restored, err := mustParse(t, string(out)).Delete(i)
		if err != nil || string(restored) != src {
			t.Fatalf("%q %v", restored, err)
		}
	}
}

func TestReferencesAndRetarget(t *testing.T) {
	src := `rules:
- IP-CIDR, 192.168.0.0/16,  DIRECT  ,no-resolve # stable
- AND,((DOMAIN,x),(NETWORK,TCP)), DIRECT
- DOMAIN-REGEX,^do[a-z]{2,4}.*$,DIRECT
- MATCH, DIRECT
`
	p := mustParse(t, src)
	if !slices.Equal(p.RuleIndexes("DIRECT"), []int{0, 1, 2, 3}) {
		t.Fatal(p.RuleIndexes("DIRECT"))
	}
	for i, r := range p.Rules {
		got, err := p.Retarget(i, "REJECT")
		if err != nil || string(got) != strings.Replace(src, r.Raw, strings.Replace(r.Raw, "DIRECT", "REJECT", 1), 1) {
			t.Errorf("rule %d %q %v", i, got, err)
		}
	}
}

func TestRejectAmbiguousOrInvalidEdits(t *testing.T) {
	p := mustParse(t, demo)
	mustFail := func(b []byte, err error) {
		t.Helper()
		if err == nil || b != nil {
			t.Fatalf("unexpected %q", b)
		}
	}
	mustFail(p.Delete(-1))
	mustFail(p.Replace(3, "MATCH,DIRECT"))
	mustFail(p.Move(0, 3))
	mustFail(p.Swap(3, 0))
	mustFail(p.Insert(4, "MATCH,DIRECT"))
	mustFail(p.Retarget(2, "missing"))
	mustFail(p.Retarget(-1, "DIRECT"))
	mustFail(p.Replace(1, "MATCH,DIRECT\n- MATCH,REJECT"))
	mustFail(p.Retarget(1, "DIRECT,no-resolve"))
	mustFail(p.Insert(1, "NETWORK,broken,DIRECT"))
	for _, src := range []string{
		"base: &r ['MATCH,DIRECT']\nrules: *r",
		"rules: &r ['MATCH,DIRECT']\nother: *r",
		"rules:\n  - &r MATCH,DIRECT\n  - *r",
		"rules:\n  - >-\n    MATCH,DIRECT",
	} {
		mustFail(mustParse(t, src).Delete(0))
	}
}
