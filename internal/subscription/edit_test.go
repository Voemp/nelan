package subscription

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func mustDoc(t *testing.T, raw string) *yaml.Node {
	t.Helper()
	n, err := document([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestLocalEditsPreserveOriginal(t *testing.T) {
	for _, raw := range []string{
		"# 注释\nproxies:\n  - {name: 北京, type: ss, password: 'before'} # 节点\n  - name: 手写\n    type: direct   # 不改\nproxy-groups:\n  - name: 备用\n    type: fallback\n    proxies: [北京, '手写'] # 顺序\nrules: [\"MATCH,备用\"]\n...",
		"\ufeffproxies:\r\n- name: 北京\r\n  type: ss\r\n  password: 'before'   # 行尾\r\n- {name: 手写, type: direct}\r\nproxy-groups: [{name: '备用', type: fallback, proxies: [ 北京, '手写' ]}]\r\ncustom: &test true\r\nfoo: *test\r\n",
		"proxies: [{name: 北京, type: ss, password: 'before'},   {name: 手写, type: direct}]\nproxy-groups:\n- name: 备用\n  type: fallback\n  proxies:\n    - 北京\n    - '手写'\n",
	} {
		orig := mustDoc(t, raw)
		want := clone(orig)
		proxy := value(want, "proxies").Content[0]
		put(proxy, "password", "after")
		put(proxy, "name", "新名称")
		value(value(want, "proxy-groups").Content[0], "proxies").Content[0].Value = "新名称"
		out, err := editYAML([]byte(raw), orig, want)
		if err != nil {
			t.Errorf("%s: %v", raw, err)
			continue
		}
		expected := strings.ReplaceAll(strings.Replace(raw, "'before'", `"after"`, 1), "北京", `"新名称"`)
		if string(out) != expected {
			t.Errorf("did not preserve tokens:\n%s\nwant:\n%s", out, expected)
		}
	}
}

func TestSequenceEdits(t *testing.T) {
	for _, raw := range []string{
		"proxies: [] # keep\nunknown: true\n",
		"proxies:\n  - {name: a, type: ss} # first\n  - {name: b, type: ss} # second\n# 保留\nunknown: true\n",
		"proxies: [{name: a, type: ss}, {name: b, type: ss}]\nunknown: true",
		"proxies:\n- name: a\n  type: ss\n- name: b\n  type: ss\nunknown: true",
		"unknown: true\n...",
		"{unknown: true}",
	} {
		orig := mustDoc(t, raw)
		want := clone(orig)
		nodes := value(want, "proxies")
		if nodes == nil {
			nodes = sequence()
			put(want, "proxies", nodes)
		}
		n := mapping()
		put(n, "name", "a: # '")
		put(n, "type", "ss")
		nodes.Content = append([]*yaml.Node{n}, nodes.Content...)
		if len(nodes.Content) > 2 {
			nodes.Content[1], nodes.Content[2] = nodes.Content[2], nodes.Content[1]
		}
		out, err := editYAML([]byte(raw), orig, want)
		if err != nil || !bytes.Contains(out, []byte("unknown: true")) || (strings.Contains(raw, "# 保留") && !bytes.Contains(out, []byte("# 保留"))) {
			t.Errorf("insert %q => %q %v", raw, out, err)
			continue
		}
		next := mustDoc(t, string(out))
		empty := clone(next)
		value(empty, "proxies").Content = nil
		out, err = editYAML(out, next, empty)
		if err != nil || !bytes.Contains(out, []byte("unknown: true")) {
			t.Errorf("delete %q => %q %v", raw, out, err)
		}
	}
}

func TestRefuseAliasedMutation(t *testing.T) {
	raw := "proxies: &all [{name: a, type: ss}]\nextra: *all\n"
	orig := mustDoc(t, raw)
	want := clone(orig)
	value(want, "proxies").Content = nil
	if out, err := editYAML([]byte(raw), orig, want); !errors.Is(err, errLayout) || out != nil {
		t.Fatalf("alias rewritten: %q %v", out, err)
	}
}
