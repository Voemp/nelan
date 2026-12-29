package profile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

func mustCompare(t *testing.T, before, after string) *Preview {
	t.Helper()
	p, err := Compare([]byte(before), []byte(after))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDiffNumbersContextAndSelectiveAdoption(t *testing.T) {
	before := "# header\r\nmixed-port: 7000 # note\r\nmode: rule\r\ntun: {enable: false}\r\nsecret: fakeOldValue"
	after := "# header\r\nmixed-port: 7001 # note\r\nmode: global\r\ntun: {enable: false}\r\nsecret: fakeNewValue"
	p := mustCompare(t, before, after)
	if len(p.Hunks) != 3 {
		t.Fatalf("%d hunks", len(p.Hunks))
	}
	first := p.Hunks[0].Lines
	if len(first) != 3 || first[0].OldLine != 1 || first[0].NewLine != 1 || first[0].Kind != " " ||
		first[1].Kind != "-" || first[1].OldLine != 2 || first[1].NewLine != 0 || first[1].Text != "mixed-port: 7000" ||
		first[2].Kind != "+" || first[2].OldLine != 0 || first[2].NewLine != 2 || first[2].Text != "mixed-port: 7001" {
		t.Errorf("bad context %#v", first)
	}
	got, err := p.Select(1, 3)
	if err != nil || string(got.Raw()) != strings.Replace(after, "mode: global", "mode: rule", 1) || got.BaseVersion != p.BaseVersion || got.Version == p.Version {
		t.Fatal("unrelated change adopted or bytes lost", err)
	}
	again := p.Raw()
	again[0] = '!'
	if string(p.Raw()) != after {
		t.Fatal("mutated full candidate")
	}
	for _, ids := range [][]int{nil, {0}, {1, 4}} {
		if _, err := p.Select(ids...); !errors.Is(err, ErrSelection) {
			t.Error("invalid selection accepted")
		}
	}
	if len(mustCompare(t, before, before).Hunks) != 0 {
		t.Error("no-op should not have changes")
	}
}

func TestAdjacentPoliciesAndMoveAreSeparate(t *testing.T) {
	const a = "  - DOMAIN,a.example,DIRECT\n"
	const b = "  - DOMAIN,b.example,DIRECT\n"
	const broad = "  - DOMAIN-SUFFIX,example.org,DIRECT\n"
	const docs = "  - DOMAIN,docs.example.org,REJECT\n"
	const tail = "  - MATCH,DIRECT\n"
	before := "rules:\n" + a + b + broad + docs + tail
	after := "rules:\n" + strings.ReplaceAll(a+b, "DIRECT", "REJECT") + docs + broad + tail
	p := mustCompare(t, before, after)
	if len(p.Hunks) != 3 {
		t.Fatalf("expected 3 independent changes, got %+v", p.Hunks)
	}
	got, err := p.Select(3)
	if err != nil || string(got.Raw()) != "rules:\n"+a+b+docs+broad+tail {
		t.Fatal("failed to isolate a move", err)
	}
	if len(got.Hunks) != 1 {
		t.Error("move split into independent changes")
	}
	seen := map[int]bool{}
	for _, line := range got.Hunks[0].Lines {
		if line.OldLine == 0 {
			continue
		}
		if seen[line.OldLine] {
			t.Error("duplicated move context")
		}
		seen[line.OldLine] = true
	}
}

func TestSelectRevalidatesDependentEdits(t *testing.T) {
	before := "proxies: []\n# group\nproxy-groups: [{type: select, name: dev, proxies: [DIRECT]}]\n"
	after := "proxies: [{name: added, type: direct}]\n# group\nproxy-groups: [{type: select, name: dev, proxies: [added]}]\n"
	p := mustCompare(t, before, after)
	if _, err := p.Select(2); err == nil {
		t.Fatal("missing reference accepted")
	}
	if got, err := p.Select(1, 2); err != nil || string(got.Raw()) != after {
		t.Fatal("valid coordinated edits rejected", err)
	}
	if _, err := Compare([]byte(before), []byte("[")); err == nil {
		t.Fatal("invalid candidate accepted")
	}
	if _, err := Compare([]byte("["), []byte(after)); err == nil {
		t.Fatal("invalid base accepted")
	}
}

func TestPreviewNeverIncludesSensitiveValues(t *testing.T) {
	input := `# privateFixtureComment
mixed-port: 7890 # privateFixtureInline
authentication:
  - privateFixtureAccount:privateFixturePass
secret: privateFixtureSecret
token: &token privateFixtureToken
token-alias: *token
opaque:
  name: privateFixtureUnknown
  url: https://privateFixtureURL.invalid/
proxy-providers:
  privateFixtureProvider:
    type: http
    url: https://privateFixtureHost.invalid/api/key
    header: {Authorization: [privateFixtureHeader]}
proxies:
  - {name: Test, type: trojan, password: "privateFixturePW", server: privateFixtureServer, port: 443}
  - name: B
    type: vmess
    uuid: privateFixtureUUID
    ws-opts: {headers: {Cookie: privateFixtureCookie}}
tls:
  private-key: |
    privateFixtureMulti
    privateFixtureBody
rules:
  - MATCH,DIRECT
`
	p, err := Compare(nil, []byte(input))
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(p)
	if err != nil || bytes.Contains(data, []byte("privateFixture")) || !bytes.Contains(data, []byte("mixed-port: 7890")) || !bytes.Contains(data, []byte("MATCH,DIRECT")) {
		t.Fatal("preview hid safe fields or leaked a private value")
	}
	if len(p.Hunks) != 1 || p.BaseVersion != "" || string(p.Raw()) != input {
		t.Fatal("first import not exact")
	}
	after := strings.Replace(input, "privateFixturePW", "privateFixtureReplacement", 1)
	change := mustCompare(t, input, after)
	b, _ := json.Marshal(change)
	if len(change.Hunks) != 1 || bytes.Contains(b, []byte("privateFixture")) {
		t.Fatal("masked input should still show a change and safe context")
	}
}

func TestSensitiveAliasesDiagnosticsAndFormatting(t *testing.T) {
	const fixture = "name: &public privateFixtureAnchored\nsecret: *public\nmode: !secret privateFixtureTagged\n"
	d := mustParse(t, fixture)
	p, err := Compare(nil, []byte(fixture))
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(p)
	if err != nil || bytes.Contains(data, []byte("privateFixture")) {
		t.Fatal("public-looking field leaked a protected alias or tagged value")
	}
	for _, object := range []any{d, *d, p, *p} {
		s := fmt.Sprintf("%+v %#v", object, object)
		if strings.Contains(s, "privateFixture") || strings.Contains(s, "Raw:") || strings.Contains(s, "next:") {
			t.Fatal("logged private fields")
		}
	}
	_, err = Parse([]byte("proxy-providers:\n  'https://host.invalid/privateFixture': {type: http, proxy: absent}"))
	var problem *ValidationError
	if !errors.As(err, &problem) || strings.Contains(err.Error(), "privateFixture") || problem.Line != 2 {
		t.Fatal("unsafe or unlocated diagnostic")
	}
}

func TestLargeDiffAndDuplicatesRoundTrip(t *testing.T) {
	var b strings.Builder
	b.WriteString("rules:\n")
	for i := 0; i < 1000; i++ {
		fmt.Fprintf(&b, "  - DOMAIN,%d.example,DIRECT\n", i)
	}
	before := b.String()
	after := strings.ReplaceAll(before, "0.example,DIRECT", "0.example,REJECT")
	p := mustCompare(t, before, after)
	if len(p.Hunks) != 100 {
		t.Fatalf("got %d hunks", len(p.Hunks))
	}
	all := make([]int, len(p.Hunks))
	for i, h := range p.Hunks {
		all[i] = h.ID
	}
	got, err := p.Select(all...)
	if err != nil || string(got.Raw()) != after {
		t.Fatal("large edit did not round-trip", err)
	}

	random := rand.New(rand.NewPCG(8, 41))
	generate := func() []string {
		lines := make([]string, random.IntN(32))
		for i := range lines {
			lines[i] = fmt.Sprintf("  - MATCH,%d\n", random.IntN(5))
		}
		return lines
	}
	for i := 0; i < 500; i++ {
		old, next := generate(), generate()
		edits := changes(old, next)
		var rebuilt []string
		at := 0
		for _, e := range edits {
			rebuilt = append(rebuilt, old[at:e.a]...)
			rebuilt = append(rebuilt, next[e.b:e.endB]...)
			at = e.endA
		}
		rebuilt = append(rebuilt, old[at:]...)
		if !slices.Equal(rebuilt, next) {
			t.Fatal("order or duplicate lost")
		}
		p := &Preview{edits: edits}
		p.render(old, next)
	}
}
