package policy

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func TestLargeUnicodeFlowSequence(t *testing.T) {
	var raw strings.Builder
	raw.WriteString("\uFEFF{备注: 规则, rules: [")
	for i := 0; i < 10000; i++ {
		fmt.Fprintf(&raw, "'DOMAIN,站点-%d.test,DIRECT', ", i)
	}
	raw.WriteString("'MATCH,REJECT']} # end")
	p := mustParse(t, raw.String())
	changed, err := p.Move(0, len(p.Rules)-1)
	if err != nil {
		t.Fatal(err)
	}
	moved := mustParse(t, string(changed))
	if moved.Rules[0].Payload != "站点-1.test" || moved.Rules[len(moved.Rules)-1].Payload != "站点-0.test" {
		t.Fatal("wrong order")
	}
	back, err := moved.Move(len(p.Rules)-1, 0)
	if err != nil || string(back) != raw.String() {
		t.Fatal("non-reversible flow edit", err)
	}
}

func FuzzCandidate(f *testing.F) {
	f.Add(demo, "DOMAIN,docs.example.net,DIRECT")
	f.Add("rules: ['MATCH,DIRECT']", "DOMAIN,unicode-🎁.test,REJECT")
	f.Add("rules: []", "DOMAIN,quote # example,DIRECT")
	f.Add("rules: &r [\"MATCH,DIRECT\"]\nother: *r", "MATCH,REJECT")
	f.Add("rules: # none\nmode: direct", "NETWORK,tcp,DIRECT")
	f.Fuzz(func(t *testing.T, input, rule string) {
		if len(input) > 32<<10 || len(rule) > 4096 {
			t.Skip()
		}
		p, err := Parse([]byte(input))
		if err != nil {
			return
		}
		ensure := func(candidate []byte, err error) {
			t.Helper()
			if err != nil {
				if candidate != nil {
					t.Fatal("partial candidate")
				}
				return
			}
			if _, err := Parse(candidate); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(p.raw, []byte(input)) {
				t.Fatal("mutated original")
			}
		}
		ensure(p.Insert(0, rule))
		if len(p.Rules) > 0 {
			ensure(p.Retarget(0, "REJECT"))
			ensure(p.Replace(0, rule))
			ensure(p.Delete(len(p.Rules) - 1))
			ensure(p.Swap(0, len(p.Rules)-1))
			ensure(p.Move(len(p.Rules)-1, 0))
		}
	})
}
