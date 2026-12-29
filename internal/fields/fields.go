// Package fields provides offline, read-only descriptions of Mihomo settings.
// It has no UI, configuration, or network dependencies. Answers contain only
// catalog text, never the caller's YAML, map keys, rule payloads or comments.
package fields

import (
	"regexp"
	"strings"
)

// Field describes a schema path. [] denotes a sequence item and * a named
// provider. Examples are illustrative and must never be applied as defaults.
type Field struct {
	Path      string `json:"path"`
	Title     string `json:"title"`
	Summary   string `json:"summary"`
	Values    string `json:"values,omitempty"`
	Scope     string `json:"scope,omitempty"`
	Impact    string `json:"impact,omitempty"`
	Example   string `json:"example,omitempty"`
	Verify    string `json:"verify,omitempty"`
	Source    string `json:"source,omitempty"`
	Sensitive bool   `json:"sensitive"`
}

// Info separates general documentation from verified, version-specific
// defaults. Neither one describes the value currently used by a running core.
type Info struct {
	Field
	Known         bool   `json:"known"`
	RuleType      string `json:"rule_type,omitempty"`
	Version       string `json:"version,omitempty"`
	VersionKnown  bool   `json:"version_known"`
	Default       string `json:"default,omitempty"`
	DefaultSource string `json:"default_source,omitempty"`
	Note          string `json:"note,omitempty"`
}

var (
	indexSuffix = regexp.MustCompile(`\[[0-9]*\]`)
	digits      = regexp.MustCompile(`^[0-9]+$`)
	release     = regexp.MustCompile(`^v?[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}$`)
)

// Lookup accepts both dotted (proxies.0.port) and bracketed (proxies[0].port)
// indices. YAML names are case-sensitive. Never match on just the last key.
func Lookup(path string) (Field, bool) {
	if len(path) > 1024 {
		return Field{}, false
	}
	parts := strings.Split(path, ".")
	for i, p := range parts {
		switch {
		case p == "":
			return Field{}, false
		case i == 1 && (parts[0] == "proxy-providers" || parts[0] == "rule-providers"):
			parts[i] = "*"
		case i > 0 && digits.MatchString(p):
			parts[i] = "[]"
		default:
			parts[i] = indexSuffix.ReplaceAllString(p, "[]")
		}
	}
	key := strings.ReplaceAll(strings.Join(parts, "."), ".[]", "[]")
	f, ok := catalog[key]
	if ok {
		f.Path = key
	}
	return f, ok
}

// Explain returns a safe, serializable answer even for unknown keys, missing
// versions and vendor builds. No version ranges are inferred from examples.
func Explain(path, version string) Info {
	f, known := Lookup(path)
	info := Info{Field: f, Known: known}
	if release.MatchString(version) {
		info.Version = "v" + strings.TrimPrefix(version, "v")
	}
	info.VersionKnown = info.Version == verifiedVersion
	switch {
	case !known:
		info.Title = "未知字段"
		info.Summary = "尚未收录此字段。保留原文，核对字段路径、协议和内核版本。"
		info.Sensitive = true
		info.Note = "无法确认合法值或默认行为。"
	case !info.VersionKnown:
		info.Note = "内核版本未知或尚未核对，仅提供通用说明，默认值未知。"
	case defaults[f.Path] != "":
		info.Default = defaults[f.Path]
		info.DefaultSource = defaultsSource
		info.Note = "默认值仅指该版本省略此项时的初始配置，实际状态需另行确认。"
	default:
		info.Note = "此字段尚无已核实的通用默认值，请核对对应协议或配置。"
	}
	return info
}

// ExplainRule refines a rule item by its leading keyword only. Unrecognized
// types receive the ordinary ordering explanation without echoing any input.
func ExplainRule(kind, version string) Info {
	info := Explain("rules[]", version)
	if r, ok := ruleKinds[kind]; ok {
		info.RuleType = kind
		info.Title, info.Summary, info.Example = r.title, r.summary, r.example
	}
	return info
}

// Verified against DefaultRawConfig and the associated enum definitions.
// Keep defaults out of the general documentation and tie each to a release.
const (
	verifiedVersion = "v1.19.36"
	defaultsSource  = "https://github.com/MetaCubeX/mihomo/blob/" + verifiedVersion + "/config/config.go#L486-L608"
)

var defaults = map[string]string{
	"allow-lan": "false", "bind-address": "*", "ipv6": "true", "mode": "rule",
	"log-level": "info", "tcp-concurrent": "false", "find-process-mode": "strict",
	"tun.enable": "false", "tun.stack": "mips", "tun.auto-route": "true",
	"tun.auto-detect-interface": "true", "tun.dns-hijack": "[0.0.0.0:53]",
	"dns.enable": "false", "dns.ipv6": "false", "dns.enhanced-mode": "redir-host",
	"dns.fake-ip-range": "198.18.0.1/16", "profile.store-selected": "true",
	"sniffer.enable": "false",
}
