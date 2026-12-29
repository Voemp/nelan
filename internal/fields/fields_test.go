package fields

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCatalog(t *testing.T) {
	for path := range catalog {
		f, ok := Lookup(path)
		if !ok || f.Path != path || f.Title == "" || f.Summary == "" || f.Scope == "" ||
			f.Values == "" || f.Impact == "" || f.Verify == "" || !strings.HasPrefix(f.Source, docs) {
			t.Errorf("incomplete field %q", path)
		}
		if f.Sensitive && f.Example != "" {
			t.Errorf("sensitive field %q has an example", path)
		}
	}
	for path, want := range defaults {
		i := Explain(path, "1.19.36")
		if !i.Known || !i.VersionKnown || i.Version != "v1.19.36" || i.Default != want ||
			!strings.Contains(i.DefaultSource, "/v1.19.36/") || i.Note == "" {
			t.Errorf("unverified default %q", path)
		}
	}
}

func TestSchemaPath(t *testing.T) {
	for path, want := range map[string]string{
		"port":                       "port",
		"proxies.0.port":             "proxies[].port",
		"proxies[2].port":            "proxies[].port",
		"proxy-groups[10].proxies.1": "proxy-groups[].proxies[]",
		"proxy-groups.0.type":        "proxy-groups[].type",
		"proxy-providers.自定义名称.url":  "proxy-providers.*.url",
		"rule-providers.0.behavior":  "rule-providers.*.behavior",
		"rules[0]":                   "rules[]",
		"dns.nameserver.2":           "dns.nameserver[]",
		"listeners[0].port":          "listeners[].port",
	} {
		f, ok := Lookup(path)
		if !ok || f.Path != want {
			t.Errorf("Lookup(%q) returned %q, want %q", path, f.Path, want)
		}
	}
	for _, path := range []string{"", "DNS.enable", "bogus.port", "proxy-groups.0.port", "proxies[-1].port", "proxies..port", "unknown", strings.Repeat("x", 2048)} {
		if i := Explain(path, "v1.19.36"); i.Known || !i.Sensitive || i.Path != "" || i.Default != "" || i.Note == "" || i.Source != "" {
			t.Error("unknown path should return a safe fallback")
		}
	}
	if Explain("port", "").Title == Explain("proxies[0].port", "").Title {
		t.Error("local and remote ports need distinct explanations")
	}
}

func TestNoUnverifiedDefaults(t *testing.T) {
	for _, v := range []string{"", "unknown", "1.19.35", "v1.19.37", "v1.19.36+vendor", "v1.19.36-beta", "v1.19.36\n"} {
		i := Explain("tun.stack", v)
		if i.VersionKnown || !i.Known || i.Summary == "" || i.Default != "" || i.DefaultSource != "" || !strings.Contains(i.Note, "未知") {
			t.Errorf("default guessed for %q", v)
		}
	}
	if i := Explain("proxies.0.udp", "v1.19.36"); !i.VersionKnown || i.Default != "" || i.DefaultSource != "" || i.Note == "" {
		t.Error("protocol-dependent defaults must stay absent")
	}
	if i := Explain("tun.stack", "v1.19.36"); i.Default != "mips" || i.Example == "" || strings.Contains(i.Example, i.Default) {
		t.Error("example and default were conflated")
	}
}

func TestExplanationsNeverEchoUntrustedInput(t *testing.T) {
	const marker = "not-for-output"
	for _, path := range []string{"proxies[0].password", "secret", "proxies.0.private-key", "proxies.0.uuid", "authentication.1", "proxy-providers." + marker + ".url", "rule-providers." + marker + ".url", marker} {
		i := Explain(path, "v1.19.36-"+marker)
		out, err := json.Marshal(i)
		if err != nil || strings.Contains(string(out), marker) || !i.Sensitive || i.Version != "" {
			t.Error("unexpected field disclosure")
		}
	}
	for kind := range ruleKinds {
		i := ExplainRule(kind, "")
		if !i.Known || i.RuleType != kind || i.Path != "rules[]" || !strings.Contains(i.Example, kind+",") || i.Source != docs+"rules/" {
			t.Errorf("incomplete rule explanation for %q", kind)
		}
	}
	if ExplainRule("DOMAIN,"+marker+",DIRECT", "") != Explain("rules[]", "") {
		t.Error("rule payload must not be copied to explanation")
	}
}
