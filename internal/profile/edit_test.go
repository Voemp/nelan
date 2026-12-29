package profile

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestSetTunExactBytes(t *testing.T) {
	for _, test := range []struct{ before, after string }{
		{"tun:\n  enable: false   # 设置\n  stack: mixed\n", "tun:\n  enable: true   # 设置\n  stack: mixed\n"},
		{"\ufeff{中文: 2, tun: {enable: FALSE, stack: mixed}} # 末尾", "\ufeff{中文: 2, tun: {enable: true, stack: mixed}} # 末尾"},
		{"---\r\n# 说明\r\nmode: rule\r\n...\r\n", "---\r\n# 说明\r\ntun:\r\n  enable: true\r\nmode: rule\r\n...\r\n"},
		{"tun: # 保留\r\n    stack: system", "tun: # 保留\r\n    enable: true\r\n    stack: system"},
		{"tun: {stack: system}", "tun: {enable: true, stack: system}"},
		{"tun: {} # 说明", "tun: {enable: true} # 说明"},
		{"tun: null # 注释", "tun: {enable: true} # 注释"},
		{"tun: # 注释\nmode: rule", "tun: {enable: true} # 注释\nmode: rule"},
		{"tun: {enable: , stack: mixed}", "tun: {enable: true, stack: mixed}"},
		{"{}", "{tun: {enable: true}}"},
		{"{mode: rule}", "{tun: {enable: true}, mode: rule}"},
		{"\ufeffmode: rule", "\ufefftun:\n  enable: true\nmode: rule"},
		{"  mode: rule", "  tun:\n    enable: true\n  mode: rule"},
		{"tun: {enable: off}", "tun: {enable: true}"},
		{"base: &opts {enable: false, stack: gvisor}\ntun: *opts", "base: &opts {enable: false, stack: gvisor}\ntun: {<<: *opts, enable: true}"},
		{"base: &opts {enable: false, stack: gvisor}\ntun: {<<: *opts}", "base: &opts {enable: false, stack: gvisor}\ntun: {enable: true, <<: *opts}"},
		{"base: &off false\ntun: {enable: *off}", "base: &off false\ntun: {enable: true}"},
		{"literal: |\n  tun:\n    enable: false\ndns: {enable: false}\ntun: {enable: false}", "literal: |\n  tun:\n    enable: false\ndns: {enable: false}\ntun: {enable: true}"},
		{"# tun: {enable: false}\ntun: {enable: true}", "# tun: {enable: false}\ntun: {enable: true}"},
	} {
		t.Run(test.before, func(t *testing.T) {
			before := []byte(test.before)
			got, err := SetTun(before, true)
			if err != nil || string(got) != test.after {
				t.Fatalf("got %q (%v), want %q", got, err, test.after)
			}
			if string(before) != test.before {
				t.Fatal("modified input")
			}
			if !mustParse(t, string(got)).Tun {
				t.Error("target field unchanged")
			}
		})
	}
	for _, raw := range []string{"mode: rule", "tun: {enable: false}", "tun: {}"} {
		got, err := SetTun([]byte(raw), false)
		if err != nil || string(got) != raw {
			t.Fatal("disabled TUN should not need a write")
		}
	}
}

func TestSetMixedPortExactBytes(t *testing.T) {
	for before, after := range map[string]string{
		"\ufeffmixed-port: 1 # 说明\r\n":                  "\ufeffmixed-port: 7891 # 说明\r\n",
		"tun: {enable: true}":                           "mixed-port: 7891\ntun: {enable: true}",
		"{混合: 7890, mixed-port: 7890}":                  "{混合: 7890, mixed-port: 7891}",
		"mixed-port: # comment":                         "mixed-port: 7891 # comment",
		"base: &port 7890\nmixed-port: *port":           "base: &port 7890\nmixed-port: 7891",
		"defaults: &base {mixed-port: 7890}\n<<: *base": "mixed-port: 7891\ndefaults: &base {mixed-port: 7890}\n<<: *base",
	} {
		got, err := SetMixedPort([]byte(before), 7891)
		if err != nil || string(got) != after {
			t.Errorf("%q -> got %q (%v), want %q", before, got, err, after)
		}
	}
	for _, bad := range []int{-1, 65536} {
		if got, err := SetMixedPort([]byte("{}"), bad); got != nil || err == nil {
			t.Fatal("accepted invalid port")
		}
	}
}

func TestUnsafeEditsLeaveAliasesAlone(t *testing.T) {
	for _, raw := range []string{
		"tun: &t {enable: false}\ndns: *t",
		"tun: {enable: &off false}\ndns: {enable: *off}",
		"base: &base {tun: {stack: mixed}}\n<<: *base",
	} {
		input := []byte(raw)
		got, err := SetTun(input, true)
		if got != nil || !errors.Is(err, ErrUnsafeEdit) || string(input) != raw {
			t.Error("unsafe edit to shared source")
		}
	}
}

func TestDraftChangesStayInEditor(t *testing.T) {
	live := []byte("mixed-port: 7890\ntun: {enable: false}\nmode: rule")
	draft := []byte("# new comment\nmixed-port: 9091\ntun: {stack: mixed, enable: false}\nmode: global")
	next, edited, err := MergeTun(live, draft, true)
	if err != nil || string(next) != strings.Replace(string(live), "false", "true", 1) || string(edited) != strings.Replace(string(draft), "false", "true", 1) {
		t.Fatal("draft leak or unrelated edit lost", err)
	}
	reverted, restored, err := MergeTun(next, edited, false)
	if err != nil || !bytes.Equal(reverted, live) || !bytes.Equal(restored, draft) {
		t.Fatal("undo modified unrelated fields")
	}
	if next, edited, err = MergeTun(live, nil, true); err != nil || edited != nil || !mustParse(t, string(next)).Tun {
		t.Error("nil draft")
	}
	_, edited, err = MergeMixedPort(live, []byte(string(live)+"\nother: true"), 7999)
	if err != nil || string(edited) != "mixed-port: 7999\ntun: {enable: false}\nmode: rule\nother: true" {
		t.Error("lost port draft")
	}
	for _, bad := range [][]byte{[]byte(""), []byte("tun: ["), []byte("tun: {enable: true}"), []byte("tun: {stack: mixed}"), []byte("rules: ['MATCH,bad']")} {
		next, edited, err := MergeTun(live, bad, true)
		if !errors.Is(err, ErrDraftConflict) || next != nil || edited != nil {
			t.Error("conflicting edit must not produce partial results")
		}
	}
	if _, _, err := MergeMixedPort(live, draft, 9001); !errors.Is(err, ErrDraftConflict) {
		t.Error("same-field port conflict")
	}
}
