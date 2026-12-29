package profile

import (
	"bytes"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

var (
	ErrDraftConflict = errors.New("草稿冲突，请先检查或放弃草稿")
	ErrUnsafeEdit    = errors.New("无法仅修改目标字段，请在 YAML 编辑器中预览修改")
)

// SetTun only changes tun.enable. An absent flag is already disabled.
func SetTun(raw []byte, enabled bool) ([]byte, error) {
	return set(raw, "tun.enable", strconv.FormatBool(enabled))
}

// SetMixedPort changes the inbound port. Zero disables this listener.
func SetMixedPort(raw []byte, port int) ([]byte, error) {
	return set(raw, "mixed-port", strconv.Itoa(port))
}

// WithDNS returns a candidate only. Preserve existing (including inherited)
// DNS policies and never choose a resolver on the user's behalf. Both query
// and bootstrap traffic use the explicitly selected IPv4 endpoint.
func (d *Document) WithDNS(server netip.Addr) ([]byte, error) {
	if d == nil || d.node("dns") != nil || lookup(d.source, "dns") != nil {
		return nil, ErrUnsafeEdit
	}
	if !server.Is4() || !server.IsGlobalUnicast() || netip.MustParsePrefix("198.18.0.0/15").Contains(server) {
		return nil, errors.New("请填写可用的 DNS 服务器 IPv4 地址，不能使用本机回环或隧道保留地址")
	}
	entry := fmt.Sprintf("dns: {enable: true, ipv6: false, nameserver: [%s], default-nameserver: [%s]}", server, server)
	raw := insertField(d.Raw, d.source, entry)
	check, err := Parse(raw)
	if err != nil || check.PublicSetting("dns.enable") != "true" ||
		value(check.node("dns.nameserver[0]")) != server.String() ||
		value(check.node("dns.default-nameserver[0]")) != server.String() {
		return nil, ErrUnsafeEdit
	}
	return raw, nil
}

// MergeTun prepares separate live and editor changes. Pass nil for no draft.
// Only live should be applied. Publish the new draft after successful apply.
func MergeTun(live, draft []byte, enabled bool) (newLive, newDraft []byte, err error) {
	return merge(live, draft, "tun.enable", strconv.FormatBool(enabled))
}

func MergeMixedPort(live, draft []byte, port int) (newLive, newDraft []byte, err error) {
	return merge(live, draft, "mixed-port", strconv.Itoa(port))
}

func merge(live, draft []byte, path, replacement string) ([]byte, []byte, error) {
	d, err := Parse(live)
	if err != nil {
		return nil, nil, err
	}
	var edited []byte
	if draft != nil {
		editor, err := Parse(draft)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: %w", ErrDraftConflict, err)
		}
		if !sameField(d.node(path), editor.node(path)) || !sameField(d.original(path), editor.original(path)) {
			return nil, nil, fmt.Errorf("%w: %s", ErrDraftConflict, path)
		}
		edited, err = editor.patch(path, replacement)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: %w", ErrDraftConflict, err)
		}
	}
	next, err := d.patch(path, replacement)
	if err != nil {
		return nil, nil, err
	}
	return next, edited, nil
}

func sameField(a, b *yaml.Node) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Kind == b.Kind && a.Value == b.Value && a.Tag == b.Tag && a.Style == b.Style && a.Anchor == b.Anchor
}

func (d *Document) original(path string) *yaml.Node {
	if path == "tun.enable" {
		tun := lookup(d.source, "tun")
		if tun != nil && tun.Kind == yaml.AliasNode {
			return tun
		}
		return lookup(tun, "enable")
	}
	return lookup(d.source, path)
}

func set(raw []byte, path, replacement string) ([]byte, error) {
	d, err := Parse(raw)
	if err != nil {
		return nil, err
	}
	return d.patch(path, replacement)
}

func (d *Document) patch(path, replacement string) ([]byte, error) {
	if path == "mixed-port" {
		port, err := strconv.Atoi(replacement)
		if err != nil || port < 0 || port > 65535 {
			return nil, invalid(nil, path, "端口超出范围")
		}
		if port == d.MixedPort {
			return d.Raw, nil
		}
	} else if replacement == strconv.FormatBool(d.Tun) {
		return d.Raw, nil
	}
	raw := d.Raw
	root := d.source
	var out []byte
	if path == "mixed-port" {
		if old := lookup(root, path); old != nil {
			out = replaceScalar(raw, old, replacement)
		} else {
			out = insertField(raw, root, path+": "+replacement)
		}
	} else {
		tun := lookup(root, "tun")
		field := "enable: " + replacement
		switch {
		case tun == nil:
			// Shadowing a whole inherited map would silently lose its other options.
			if !absent(d.node("tun")) {
				return nil, ErrUnsafeEdit
			}
			entry := "tun: {" + field + "}"
			if root.Style&yaml.FlowStyle == 0 {
				entry = "tun:" + newline(raw) + string(bytes.Repeat([]byte(" "), root.Column+1)) + field
			}
			out = insertField(raw, root, entry)
		case tun.Kind == yaml.AliasNode && !absent(d.node("tun")):
			// Keep all inherited settings without changing the shared mapping.
			out = replaceScalar(raw, tun, "{<<: *"+tun.Value+", "+field+"}")
		case absent(tun) || tun.Kind == yaml.AliasNode:
			out = replaceScalar(raw, tun, "{"+field+"}")
		case tun.Anchor != "" && referenced(root, tun):
			return nil, ErrUnsafeEdit
		case lookup(tun, "enable") != nil:
			out = replaceScalar(raw, lookup(tun, "enable"), replacement)
		default:
			out = insertField(raw, tun, field)
		}
	}
	if out == nil {
		return nil, ErrUnsafeEdit
	}
	check, err := Parse(out)
	if err != nil || value(check.node(path)) != replacement {
		return nil, ErrUnsafeEdit
	}
	return out, nil
}

func referenced(n, anchor *yaml.Node) bool {
	if n.Alias == anchor {
		return true
	}
	for _, v := range n.Content {
		if referenced(v, anchor) {
			return true
		}
	}
	return false
}

func newline(raw []byte) string {
	if i := bytes.IndexByte(raw, '\n'); i > 0 && raw[i-1] == '\r' {
		return "\r\n"
	}
	return "\n"
}

// YAML columns count Unicode code points, excluding an initial BOM.
func position(raw []byte, n *yaml.Node) (start, offset int, ok bool) {
	start = len(raw) - len(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf")))
	for line := 1; line < n.Line; line++ {
		idx := bytes.IndexByte(raw[start:], '\n')
		if idx < 0 {
			return 0, 0, false
		}
		start += idx + 1
	}
	offset = start
	for col := 1; col < n.Column; col++ {
		if offset >= len(raw) || raw[offset] == '\n' || raw[offset] == '\r' {
			return 0, 0, false
		}
		_, size := utf8.DecodeRune(raw[offset:])
		offset += size
	}
	return start, offset, true
}

func splice(raw []byte, at, count int, s string) []byte {
	b := make([]byte, 0, len(raw)-count+len(s))
	b = append(b, raw[:at]...)
	b = append(b, s...)
	return append(b, raw[at+count:]...)
}

func replaceScalar(raw []byte, n *yaml.Node, replacement string) []byte {
	_, at, ok := position(raw, n)
	if !ok || n.Anchor != "" || n.Style != 0 {
		return nil
	}
	token := n.Value
	if n.Kind == yaml.AliasNode {
		token = "*" + token
	}
	if !bytes.HasPrefix(raw[at:], []byte(token)) {
		return nil
	}
	if token == "" && at > 0 && raw[at-1] == ':' {
		replacement = " " + replacement
	}
	return splice(raw, at, len(token), replacement)
}

func insertField(raw []byte, n *yaml.Node, field string) []byte {
	if n.Style&yaml.FlowStyle != 0 {
		_, at, ok := position(raw, n)
		if !ok || at == len(raw) || raw[at] != '{' {
			return nil
		}
		if len(n.Content) > 0 {
			field += ", "
		}
		return splice(raw, at+1, 0, field)
	}
	if len(n.Content) == 0 {
		return nil
	}
	start, at, ok := position(raw, n.Content[0])
	if !ok || len(bytes.TrimSpace(raw[start:at])) != 0 {
		return nil
	}
	return splice(raw, at, 0, field+newline(raw)+string(raw[start:at]))
}
