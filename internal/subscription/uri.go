package subscription

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

func isURIList(s string) bool {
	for line := range strings.Lines(s) {
		l := strings.TrimSpace(line)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		scheme, _, ok := strings.Cut(l, "://")
		return ok && len(scheme) <= 16 && !strings.ContainsAny(scheme, " \t:[]{}")
	}
	return false
}

func parseURIs(raw string) (feed, error) {
	out := feed{kind: URIList}
	lineNo := 0
	for line := range strings.Lines(raw) {
		lineNo++
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if len(out.nodes) >= maxNodes || len(line) > 65536 {
			return feed{}, errors.New("链接过长或节点过多")
		}
		n := parseURI(line)
		if n == nil || !validName(field(n, "name")) || !validName(field(n, "server")) {
			return feed{}, fmt.Errorf("第 %d 行的节点链接无效或含不支持的选项", lineNo)
		}
		out.nodes = append(out.nodes, n)
	}
	if len(out.nodes) == 0 {
		return feed{}, errors.New("没有可导入的节点链接")
	}
	return out, nil
}

func endpoint(typ, name, host, port string) *yaml.Node {
	p, err := strconv.Atoi(port)
	if err != nil || p < 1 || p > 65535 || host == "" {
		return nil
	}
	if name == "" {
		name = host + ":" + port
	}
	n := mapping()
	put(n, "name", name)
	put(n, "type", typ)
	put(n, "server", host)
	put(n, "port", p)
	return n
}

func parseURI(raw string) *yaml.Node {
	scheme, body, ok := strings.Cut(raw, "://")
	if !ok {
		return nil
	}
	typ := strings.ToLower(scheme)
	if typ == "vmess" {
		return vmess(body)
	}
	if typ == "ss" {
		data, frag, _ := strings.Cut(body, "#")
		if !strings.Contains(data, "@") {
			decoded, ok := unbase64(data)
			if !ok {
				return nil
			}
			creds, addr, ok := cutLast(decoded, "@")
			if !ok {
				return nil
			}
			method, pass, ok := strings.Cut(creds, ":")
			if !ok {
				return nil
			}
			raw = "ss://" + url.UserPassword(method, pass).String() + "@" + addr + "#" + frag
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.User == nil || (u.Path != "" && u.Path != "/") {
		return nil
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return nil
	}
	switch typ {
	case "hy2":
		typ = "hysteria2"
	case "socks":
		typ = "socks5"
	}
	n := endpoint(typ, u.Fragment, u.Hostname(), u.Port())
	if n == nil {
		return nil
	}
	user := u.User.Username()
	pass, hasPass := u.User.Password()
	if user == "" {
		return nil
	}
	switch typ {
	case "ss":
		if !hasPass {
			auth, ok := unbase64(user)
			if !ok {
				return nil
			}
			user, pass, _ = strings.Cut(auth, ":")
		}
		if user == "" || pass == "" {
			return nil
		}
		put(n, "cipher", user)
		put(n, "password", pass)
		if plugin := q.Get("plugin"); plugin != "" {
			kind, opts, _ := strings.Cut(plugin, ";")
			if kind == "obfs-local" {
				kind = "obfs"
			}
			if kind != "obfs" && kind != "v2ray-plugin" {
				return nil
			}
			put(n, "plugin", kind)
			settings := mapping()
			for opt := range strings.SplitSeq(opts, ";") {
				k, v, eq := strings.Cut(opt, "=")
				if k == "" {
					continue
				}
				if k == "obfs" {
					k = "mode"
				} else if k == "obfs-host" {
					k = "host"
				}
				if eq {
					put(settings, k, v)
				} else {
					put(settings, k, true)
				}
			}
			put(n, "plugin-opts", settings)
		}
		return n
	case "vless":
		if hasPass || (q.Get("encryption") != "" && q.Get("encryption") != "none") {
			return nil
		}
		put(n, "uuid", user)
		if flow := q.Get("flow"); flow != "" {
			put(n, "flow", flow)
		}
	case "trojan", "hysteria2":
		if hasPass {
			user += ":" + pass
		}
		put(n, "password", user)
		if typ == "hysteria2" {
			for _, key := range []string{"obfs", "obfs-password", "up", "down"} {
				if v := q.Get(key); v != "" {
					put(n, key, v)
				}
			}
		}
	case "socks5", "tuic":
		if typ == "tuic" {
			put(n, "uuid", user)
		} else {
			put(n, "username", user)
		}
		if hasPass {
			put(n, "password", pass)
		} else if typ == "tuic" {
			return nil
		}
	default:
		return nil
	}
	if !transport(n, q) {
		return nil
	}
	return n
}

func cutLast(s, sep string) (string, string, bool) {
	i := strings.LastIndex(s, sep)
	if i < 0 {
		return "", "", false
	}
	return s[:i], s[i+len(sep):], true
}

func vmess(body string) *yaml.Node {
	data, ok := unbase64(body)
	if !ok {
		return nil
	}
	var raw map[string]json.RawMessage
	if json.Unmarshal([]byte(data), &raw) != nil {
		return nil
	}
	get := func(k string) string {
		b := raw[k]
		var s string
		if json.Unmarshal(b, &s) == nil {
			return s
		}
		var num json.Number
		if json.Unmarshal(b, &num) == nil {
			return num.String()
		}
		return ""
	}
	n := endpoint("vmess", get("ps"), get("add"), get("port"))
	if n == nil || get("id") == "" {
		return nil
	}
	aid, err := strconv.Atoi(get("aid"))
	if (get("aid") != "" && err != nil) || aid < 0 {
		return nil
	}
	cipher := get("scy")
	if cipher == "" {
		cipher = "auto"
	}
	put(n, "uuid", get("id"))
	put(n, "alterId", aid)
	put(n, "cipher", cipher)
	q := url.Values{}
	for _, key := range []string{"sni", "host", "path", "fp", "alpn"} {
		q.Set(key, get(key))
	}
	q.Set("type", get("net"))
	q.Set("security", get("tls"))
	q.Set("serviceName", get("path"))
	if !transport(n, q) {
		return nil
	}
	return n
}

func transport(n *yaml.Node, q url.Values) bool {
	typ := field(n, "type")
	switch q.Get("security") {
	case "", "none":
	case "tls", "reality":
		if typ == "vless" || typ == "vmess" {
			put(n, "tls", true)
		}
		if q.Get("security") == "reality" {
			if typ != "vless" || q.Get("pbk") == "" {
				return false
			}
			r := mapping()
			put(r, "public-key", q.Get("pbk"))
			if id := q.Get("sid"); id != "" {
				put(r, "short-id", id)
			}
			put(n, "reality-opts", r)
		}
	default:
		return false
	}
	if sni := q.Get("sni"); sni != "" {
		if typ == "vless" || typ == "vmess" {
			put(n, "servername", sni)
		} else {
			put(n, "sni", sni)
		}
	}
	if fp := q.Get("fp"); fp != "" {
		put(n, "client-fingerprint", fp)
	}
	if alpn := q.Get("alpn"); alpn != "" {
		list := sequence()
		for v := range strings.SplitSeq(alpn, ",") {
			list.Content = append(list.Content, str(strings.TrimSpace(v)))
		}
		put(n, "alpn", list)
	}
	for _, k := range []string{"allowInsecure", "insecure", "skip-cert-verify"} {
		if q.Get(k) == "1" || strings.EqualFold(q.Get(k), "true") {
			put(n, "skip-cert-verify", true)
		}
	}
	switch network := q.Get("type"); network {
	case "", "tcp":
		if header := q.Get("headerType"); header != "" && header != "none" {
			return false
		}
	case "ws":
		put(n, "network", "ws")
		ws := mapping()
		if path := q.Get("path"); path != "" {
			put(ws, "path", path)
		}
		if host := q.Get("host"); host != "" {
			headers := mapping()
			put(headers, "Host", host)
			put(ws, "headers", headers)
		}
		put(n, "ws-opts", ws)
	case "grpc":
		put(n, "network", "grpc")
		grpc := mapping()
		put(grpc, "grpc-service-name", q.Get("serviceName"))
		put(n, "grpc-opts", grpc)
	default:
		return false
	}
	return true
}
