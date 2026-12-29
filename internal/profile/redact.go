package profile

import (
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

const hidden = "•••"

var simpleKey = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,48}$`)

// Reconstruct display lines solely from selected YAML tokens. This is
// intentionally not a regexp substitution on the source: comments, unknown
// fields, block scalar bodies, tags and aliases can all carry credentials.
func redact(d *Document, source []string) []string {
	out := make([]string, len(source))
	if d == nil {
		for i := range out {
			out[i] = hidden
		}
		return out
	}
	texts := make([]strings.Builder, len(out))
	write := func(line int, s string) {
		if line < 1 || line > len(out) {
			return
		}
		b := &texts[line-1]
		old := b.String()
		if old != "" && !strings.HasSuffix(old, "{") && !strings.HasSuffix(old, "[") && s != "," && s != "}" && s != "]" {
			b.WriteByte(' ')
		}
		b.WriteString(s)
	}
	var walk func(*yaml.Node, string) int
	walk = func(n *yaml.Node, key string) int {
		line := n.Line
		if n.Kind == yaml.ScalarNode {
			// An anchor in an otherwise public field can also supply a
			// password elsewhere, and application tags can denote secrets.
			if n.Anchor != "" || n.Style&(yaml.TaggedStyle|yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
				write(line, hidden)
				return line
			}
			s := hidden
			switch key {
			case "mixed-port", "port", "socks-port", "redir-port", "tproxy-port", "interval", "timeout", "enable", "allow-lan", "ipv6", "auto-route", "udp", "include-all":
				if n.Tag == "!!int" || n.Tag == "!!bool" {
					s = n.Value
				}
			case "mode", "log-level", "stack", "type", "network", "name", "proxies", "use", "rules", "dialer-proxy":
				if !strings.ContainsAny(n.Value, "\r\n@?#=") && !strings.Contains(n.Value, "://") {
					s = n.Value
				}
			}
			write(line, s)
			return line
		}
		switch key {
		case "", "tun", "dns", "proxy-groups", "proxies", "use", "rules", "sub-rules", "proxy-providers", "rule-providers", "provider", "listeners", "health-check", "tls":
		default:
			write(line, hidden)
			return line
		}
		flow := n.Style&yaml.FlowStyle != 0
		switch n.Kind {
		case yaml.MappingNode:
			if flow {
				write(line, "{")
			}
			for i := 0; i < len(n.Content); i += 2 {
				k, v := n.Content[i], n.Content[i+1]
				name, next := k.Value, k.Value
				if !simpleKey.MatchString(name) {
					name = hidden
				}
				switch key {
				case "proxy-providers", "rule-providers":
					name, next = hidden, "provider"
				case "sub-rules":
					name, next = hidden, "rules"
				}
				if flow && i > 0 {
					write(line, ",")
				}
				write(k.Line, name+":")
				line = walk(v, next)
			}
			if flow {
				write(line, "}")
			}
		case yaml.SequenceNode:
			if flow {
				write(line, "[")
			}
			for i, v := range n.Content {
				if !flow {
					write(v.Line, "-")
				} else if i > 0 {
					write(line, ",")
				}
				line = walk(v, key)
			}
			if flow {
				write(line, "]")
			}
		default:
			write(line, hidden)
		}
		return line
	}
	walk(d.source, "")
	for i, line := range source {
		out[i] = texts[i].String()
		text := strings.TrimLeft(line, " \t")
		indent := line[:len(line)-len(text)]
		if out[i] == "" && strings.TrimSpace(text) != "" {
			if strings.HasPrefix(text, "#") {
				out[i] = "# " + hidden
			} else {
				out[i] = hidden
			}
		}
		out[i] = indent + out[i]
	}
	return out
}
