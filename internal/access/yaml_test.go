package access

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
	"nelan/internal/app"
	"nelan/internal/network/routing"
)

const baseConfig = "# local-only fixture\nmode: rule\nproxies:\n  - {name: other, type: socks5, server: 127.0.0.1, port: 13579}\nproxy-groups:\n  - {name: group, type: select, proxies: [other, DIRECT]}\nrules:\n  # keep my rules\n  - DOMAIN,ordinary.test,group\n  - MATCH,REJECT\n"

func examplePolicy(t *testing.T) policy {
	t.Helper()
	site := resource("secret-id", "docs.corp.test")
	site.AppName = "never emit me\nproxy-groups:"
	p, err := compile(app.AccessScope{Profiles: []app.AccessProfile{
		{ID: "sensitive-profile", Key: [32]byte{4}, Online: true, Resources: []routing.Resource{
			site, resource("wild", "*.wild.test"),
			{AppID: "db", First: netip.MustParseAddr("192.0.2.3"), Last: netip.MustParseAddr("192.0.2.5"), FirstPort: 5000, LastPort: 5002, Protocol: "all"},
			{AppID: "v6", First: netip.MustParseAddr("2001:db8::"), Last: netip.MustParseAddr("2001:db8::f"), FirstPort: 1, LastPort: 65535, Protocol: "tcp"},
		}},
	}}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func renderFixture(t *testing.T, base []byte, p policy, uninstall bool) Draft {
	t.Helper()
	doc, err := readDocument(base)
	if err != nil {
		t.Fatal(err)
	}
	draft, err := doc.render(base, p, 15432, uninstall)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if draft.Changed == bytes.Equal(draft.YAML, base) {
		t.Fatal("incorrect Changed flag")
	}
	return draft
}

func TestYAMLDraftPreservesOtherFieldsAndOrder(t *testing.T) {
	p := examplePolicy(t)
	base := []byte(baseConfig + "x-note: 'verbatim' # keep this\nx-forward: &forward [a, b]\nx-copy: *forward\n")
	draft := renderFixture(t, base, p, false)
	raw := string(draft.YAML)
	for _, text := range []string{"# local-only fixture", "# keep my rules", "'verbatim' # keep this", "&forward", "*forward", "name: other", "[other, DIRECT]", "server: 127.0.0.1, port: 15432, udp: false"} {
		if !strings.Contains(raw, text) {
			t.Fatalf("lost %s\n%s", text, raw)
		}
	}
	for _, text := range []string{"secret-id", "sensitive-profile", "never emit me", "password:", "username:"} {
		if strings.Contains(raw, text) {
			t.Fatalf("leaked %q", text)
		}
	}
	if !draft.Changed || draft.Forwarded != 5 || draft.Blocked != 2 {
		t.Fatalf("wrong candidate totals %d %d", draft.Forwarded, draft.Blocked)
	}
	if strings.Index(raw, "- DOMAIN,ordinary.test,group") > strings.Index(raw, "- MATCH,REJECT") ||
		strings.Index(raw, marker+" scope") > strings.Index(raw, "- DOMAIN,ordinary.test,group") {
		t.Fatal("rules reordered")
	}
	again := renderFixture(t, draft.YAML, p, false)
	if again.Changed || !bytes.Equal(again.YAML, draft.YAML) {
		t.Fatal("unchanged policy churn")
	}
	refs, err := References(draft.YAML)
	if err != nil || len(refs) != draft.Forwarded+1 || !slices.Equal(again.References, refs) {
		t.Fatalf("refs: %+v, %v", refs, err)
	}
	for _, ref := range refs {
		if ref.Line <= 0 || ref.Path == "" {
			t.Fatalf("invalid location %+v", ref)
		}
	}
}

func TestYAMLUninstallBlocksAndRemovesReferences(t *testing.T) {
	p := examplePolicy(t)
	initial := renderFixture(t, []byte(baseConfig), p, false)
	raw := strings.Replace(string(initial.YAML), "[other, DIRECT]", "[other, NELAN-ACCESS, DIRECT]", 1) +
		"sub-rules:\n  private:\n    - 'AND,((DOMAIN,extra.test),(NETWORK,TCP)),NELAN-ACCESS'\n"
	raw = strings.Replace(raw, "- MATCH,REJECT", "- IP-CIDR,10.0.1.1/32,NELAN-ACCESS,no-resolve\n  - MATCH,NELAN-ACCESS", 1)
	doc, err := readDocument([]byte(raw))
	if err != nil || doc.check() == nil || len(doc.foreign) != 4 {
		t.Fatalf("unrecognized dependencies: %+v, %v", doc.foreign, err)
	}
	blocks, err := compile(app.AccessScope{}, p, true)
	if err != nil {
		t.Fatal(err)
	}
	draft := renderFixture(t, []byte(raw), blocks, true)
	if draft.Forwarded != 0 || draft.Blocked != len(p) || len(draft.References) != initial.Forwarded+5 {
		t.Fatalf("uninstall summary: %d %d, %+v", draft.Forwarded, draft.Blocked, draft.References)
	}
	for _, text := range []string{"[other, REJECT, DIRECT]", "IP-CIDR,10.0.1.1/32,REJECT,no-resolve", "(NETWORK,TCP)),REJECT", "MATCH,REJECT"} {
		if !bytes.Contains(draft.YAML, []byte(text)) {
			t.Fatalf("missing %s\n%s", text, draft.YAML)
		}
	}
	refs, err := References(draft.YAML)
	if err != nil || len(refs) != 0 || bytes.Contains(draft.YAML, []byte(ProxyName)) {
		t.Fatalf("dangling reference: %+v, %v", refs, err)
	}
	if renderFixture(t, draft.YAML, blocks, true).Changed {
		t.Fatal("uninstall is not idempotent")
	}
}

func TestYAMLPreflightAndRepair(t *testing.T) {
	p := examplePolicy(t)
	draft := renderFixture(t, []byte("mode: global\nproxies: []\nrules: ['MATCH,DIRECT']\n"), p, false)
	if !bytes.Contains(draft.YAML, []byte("mode: rule")) {
		t.Fatal("mode bypasses managed rules")
	}
	raw := string(draft.YAML)
	for _, changed := range []string{
		strings.Replace(raw, "mode: rule", "mode: direct", 1),
		strings.Replace(raw, "127.0.0.1", "192.0.2.1", 1),
		strings.Replace(raw, "udp: false", "udp: true", 1),
		strings.Replace(raw, "udp: false", "udp: false, username: x", 1),
		strings.Replace(raw, "15432", "0", 1),
		strings.Replace(raw, "rules:\n", "rules:\n  - MATCH,DIRECT\n", 1),
		strings.Replace(raw, marker, "# other", 1),
		strings.Replace(raw, ProxyName, "DIRECT", 1),
		raw + "listeners: [{name: bypass, type: socks, port: 19295, proxy: DIRECT}]\n",
		raw + "rules: []\n",
		raw + "---\nmode: direct\n",
		raw + "dns: {nameserver: ['https://resolver.test/query#NELAN-ACCESS']}\n",
		raw + "proxy-groups: [{name: NELAN-ACCESS, type: select, proxies: [DIRECT]}]\n",
	} {
		doc, err := readDocument([]byte(changed))
		if err == nil && doc.check() == nil {
			t.Fatalf("unsafe config accepted:\n%s", changed)
		}
	}
	moved := strings.Replace(raw, "rules:\n", "rules:\n  - DOMAIN,ordinary.test,DIRECT\n", 1)
	fixed := renderFixture(t, []byte(moved), p, false)
	if !fixed.Changed || bytes.Index(fixed.YAML, []byte("DOMAIN,ordinary.test")) < bytes.Index(fixed.YAML, []byte(marker+" scope")) {
		t.Fatal("did not repair priority")
	}
	collision := []byte("proxies: [{name: NELAN-ACCESS, type: socks5, server: 127.0.0.1, port: 1080}]\n")
	if _, err := readDocument(collision); !errors.Is(err, errProxy) {
		t.Fatalf("adopted foreign node: %v", err)
	}
	if refs, err := References(collision); err != nil || len(refs) != 1 {
		t.Fatalf("cannot locate collision: %v, %v", refs, err)
	}
}

func TestYAMLOutputsSingleMapping(t *testing.T) {
	for _, raw := range []string{"", "{}", "{rules: ['MATCH,REJECT'], proxies: []}", "rules:\n  - MATCH,REJECT\n"} {
		draft := renderFixture(t, []byte(raw), examplePolicy(t), false)
		var decoded map[string]any
		if err := yaml.Unmarshal(draft.YAML, &decoded); err != nil || len(decoded) < 2 {
			t.Fatalf("output: %s\n%v", draft.YAML, err)
		}
	}
}

// Optional local validation against the same executable as app's SOCKS tests.
// No provider, GeoIP, DNS, controller or externally reachable listener.
func TestYAMLMihomoCheck(t *testing.T) {
	exe := os.Getenv("NELAN_TEST_MIHOMO")
	if exe == "" {
		t.Skip("local Mihomo executable not set")
	}
	dir := t.TempDir()
	p := examplePolicy(t)
	live := renderFixture(t, []byte(baseConfig), p, false)
	blocks, err := compile(app.AccessScope{}, p, true)
	if err != nil {
		t.Fatal(err)
	}
	off := renderFixture(t, live.YAML, blocks, true)
	for _, draft := range []Draft{live, off} {
		path := filepath.Join(dir, "config.yaml")
		if err := os.WriteFile(path, draft.YAML, 0600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		out, err := exec.CommandContext(ctx, exe, "-t", "-d", dir, "-f", path).CombinedOutput()
		cancel()
		if err != nil {
			t.Fatalf("Mihomo -t: %v\n%s", err, out)
		}
	}
}

func TestDraftMinimizesReviewDiff(t *testing.T) {
	p := examplePolicy(t)
	base := strings.ReplaceAll("# preserve this file\nmode:    rule   # before\nx-unknown: [a,b,  'c']\nproxies: # my servers\n    - name:   \"usual\"\n      server:   127.0.0.1\n      type: socks5\n      port: 1234\n\n# original priority\nrules:\n  # first match\n  - 'DOMAIN,ordinary.test,usual'   # custom spacing\n  - 'MATCH,REJECT'\nx-record: |-\n    A:  raw\n    B:    raw\n", "\n", "\r\n")
	strip := func(raw []byte) string {
		var kept []string
		for _, line := range strings.Split(string(raw), "\r\n") {
			if !strings.Contains(line, marker) {
				kept = append(kept, line)
			}
		}
		return strings.Join(kept, "\r\n")
	}
	live := renderFixture(t, []byte(base), p, false)
	if strip(live.YAML) != base {
		t.Fatalf("editor changed unrelated bytes\n%s", live.YAML)
	}
	doc, err := readDocument(live.YAML)
	if err != nil {
		t.Fatal(err)
	}
	changed, err := doc.render(live.YAML, p, 14444, false)
	if err != nil || strip(changed.YAML) != base || bytes.Contains(changed.YAML, []byte("15432")) {
		t.Fatalf("port change churned unrelated data\n%s\n%v", changed.YAML, err)
	}
	off, err := compile(app.AccessScope{}, p, true)
	if err != nil {
		t.Fatal(err)
	}
	draft := renderFixture(t, changed.YAML, off, true)
	if strip(draft.YAML) != base {
		t.Fatalf("uninstall changed unrelated bytes\n%s", draft.YAML)
	}
}

func TestDraftPreservesEmptyListComments(t *testing.T) {
	p := examplePolicy(t)
	base := []byte("proxies: [] # keep proxies\nrules:   []  # keep rules\nx:    {key: a} # keep formatting")
	live := renderFixture(t, base, p, false)
	off, _ := compile(app.AccessScope{}, p, true)
	blocked := renderFixture(t, live.YAML, off, true)
	for _, raw := range [][]byte{live.YAML, blocked.YAML} {
		if !bytes.Contains(raw, []byte("# keep proxies")) || !bytes.Contains(raw, []byte("# keep rules")) || !bytes.HasSuffix(raw, []byte("x:    {key: a} # keep formatting")) {
			t.Fatalf("discarded comments or changed formatting: %s", raw)
		}
	}
}

func TestAliasReferencesCannotSurviveUninstall(t *testing.T) {
	p := examplePolicy(t)
	initial := renderFixture(t, []byte(baseConfig), p, false)
	for _, extension := range []string{
		"x-rule: &entry 'MATCH,NELAN-ACCESS'\nsub-rules: {other: [*entry]}\n",
		"x-group: &entries [DIRECT, NELAN-ACCESS]\nother: *entries\n",
		"x-rule: &group ['MATCH,NELAN-ACCESS']\nsub-rules: {other: *group}\n",
	} {
		raw := append(bytes.Clone(initial.YAML), extension...)
		refs, err := References(raw)
		if err != nil || !slices.ContainsFunc(refs, func(r Reference) bool { return r.Kind == "alias" && r.Line > 0 }) {
			t.Fatalf("unknown indirect reference %+v, %v", refs, err)
		}
		doc, err := readDocument(raw)
		if err != nil {
			t.Fatal(err)
		}
		if doc.check() == nil {
			t.Fatal("alias bypassed validation")
		}
		guards, err := compile(app.AccessScope{}, p, true)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = doc.render(raw, guards, 0, true); err == nil {
			t.Fatal("removed a proxy behind a shared anchor")
		}
	}
	for _, extension := range []string{
		"x-in: &direct {type: socks, name: other, proxy: DIRECT}\nlisteners: [*direct]\n",
		"x-in: &direct {type: socks, proxy: DIRECT}\nlisteners:\n  - <<: *direct\n    name: direct\n",
		"x-list: &list [{type: socks, name: other, proxy: DIRECT}]\nlisteners: *list\n",
	} {
		doc, err := readDocument(append(bytes.Clone(initial.YAML), extension...))
		if err == nil && doc.check() == nil {
			t.Fatal("inherited listener bypassed main rules")
		}
	}
}

func TestAutomaticGroupsExcludeAccessOnlyWhileInstalled(t *testing.T) {
	p := examplePolicy(t)
	base := []byte("mode: rule\nproxy-groups:\n  - {name: auto, type: select, include-all: true}\n  - name: existing\n    type: select\n    include-all-proxies: true\n    exclude-filter: 'original`second' # personal\n  - name: hand-edited\n    type: select\n    include-all: true\n    exclude-filter: '^NELAN-ACCESS$' # personal\n  - name: dynamic\n    type: select\n    include-all-providers: true\nrules: [\"MATCH,auto\"]\n")
	installed := renderFixture(t, base, p, false)
	doc, err := readDocument(installed.YAML)
	if err != nil {
		t.Fatal(err)
	}
	groups := field(doc.root, "proxy-groups").Content
	if field(groups[0], "exclude-filter").Value != excludeAccess || field(groups[1], "exclude-filter").Value != "original`second`"+excludeAccess || field(groups[3], "exclude-filter") != nil {
		t.Fatalf("bad group filters\n%s", installed.YAML)
	}
	unsafe := bytes.ReplaceAll(installed.YAML, []byte(excludeAccess), []byte("other"))
	if edited, err := readDocument(unsafe); err == nil && edited.check() == nil {
		t.Fatal("allowing an automatic group to take the VPN node")
	}
	off, _ := compile(app.AccessScope{}, p, true)
	blocked := renderFixture(t, installed.YAML, off, true)
	doc, err = readDocument(blocked.YAML)
	if err != nil {
		t.Fatal(err)
	}
	groups = field(doc.root, "proxy-groups").Content
	existing := field(groups[1], "exclude-filter")
	if field(groups[0], "exclude-filter") != nil || existing.Value != "original`second" || existing.LineComment != "# personal" || field(groups[2], "exclude-filter").Value != excludeAccess || field(groups[3], "exclude-filter") != nil {
		t.Fatalf("uninstall changed user's filters\n%s", blocked.YAML)
	}
}

func TestAutomaticGroupPreservesLaterFilterEdits(t *testing.T) {
	p := examplePolicy(t)
	base := []byte("proxy-groups:\n  - {name: auto, type: select, include-all: true}\nrules: ['MATCH,auto']\n")
	installed := renderFixture(t, base, p, false)
	edited := bytes.Replace(installed.YAML, []byte(excludeAccess), []byte("before`"+excludeAccess+"`after"), 1)
	off, err := compile(app.AccessScope{}, p, true)
	if err != nil {
		t.Fatal(err)
	}
	blocked := renderFixture(t, edited, off, true)
	if !bytes.Contains(blocked.YAML, []byte("before`after")) || bytes.Contains(blocked.YAML, []byte(ProxyName)) {
		t.Fatalf("lost user edits or left exclusion behind: %s", blocked.YAML)
	}
}
