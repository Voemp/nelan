package subscription

import (
	"strings"
	"testing"
)

func TestKeepUnrelatedCommentsOnRemoval(t *testing.T) {
	raw := "proxies:\n  - {name: a, type: ss}\n  # 不受管理\n  - {name: 手写, type: ss}\n"
	orig := mustDoc(t, raw)
	want := clone(orig)
	proxies := value(want, "proxies")
	proxies.Content = proxies.Content[1:]
	out, err := editYAML([]byte(raw), orig, want)
	if err != nil || string(out) != strings.Replace(raw, "  - {name: a, type: ss}\n", "", 1) {
		t.Fatalf("%s %v", out, err)
	}
}

func TestDropIndividualFieldsPreservesNeighbouringTokens(t *testing.T) {
	const incoming = "proxies: [{name: A, type: ss, server: host, port: 443}]"
	for _, tc := range []struct{ raw, removed string }{
		{"proxies: [{name: 'A', udp: true, type: ss, server: 'host', port: 443}] # keep\n", "udp: true, "},
		{"proxies:\n  - {name: A, type: ss, server: host, port: 443, udp: true, tfo: false}  # keep\n", ", udp: true, tfo: false"},
		{"proxies:\r\n- name: 'A' # keep\r\n  type: ss\r\n  udp: true\r\n  # host note\r\n  server: 'host'\r\n  port: 443\r\n", "\r\n  udp: true"},
		{"proxies:\n- name: A\n  type: ss\n  server: host\n  port: 443 # keep\n  ws-opts:\n    headers:\n      Host: example.org\n", "\n  ws-opts:\n    headers:\n      Host: example.org"},
	} {
		raw := tc.raw + "rules: [\"MATCH,DIRECT\"]\n"
		first := plan(t, prepare(t, local(raw)), "", nil, PlanOptions{})
		proposal := plan(t, prepare(t, local(incoming)), raw, first.Links, PlanOptions{})
		if want := strings.Replace(raw, tc.removed, "", 1); string(proposal.Raw) != want {
			t.Errorf("field removal changed unrelated text: got %q want %q", proposal.Raw, want)
		}
	}
}
