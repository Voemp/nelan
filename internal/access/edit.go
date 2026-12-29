package access

import (
	"strings"

	"gopkg.in/yaml.v3"
)

// splice edits only generated lines in ordinary block lists. It is an
// optimization for reviewability: the parsed result must equal the entire
// intended node tree. Flow collections and manual repairs use the encoder.
func (d *document) splice(raw []byte, p policy, port int) []byte {
	if len(raw) == 0 || d.root.Style&yaml.FlowStyle != 0 || len(d.foreign) > 0 {
		return nil
	}
	source := string(raw)
	eol := "\n"
	if strings.Contains(source, "\r\n") {
		eol = "\r\n"
	}
	lines := strings.Split(source, eol)
	end := len(lines)
	if lines[end-1] == "" {
		end--
	}
	if end > 0 && strings.TrimSpace(lines[end-1]) == "..." {
		end--
	}
	before := make(map[int][]string)
	remove := make(map[int]bool)
	for _, name := range []string{"proxies", "rules"} {
		isProxy := name == "proxies"
		if isProxy && d.port == port || !isProxy && len(d.policy) == 0 && len(p) == 0 {
			continue
		}
		seq := field(d.root, name)
		pos, indent := end, 2
		if seq == nil {
			before[pos] = append(before[pos], name+":")
		} else {
			var header int
			for i := 0; i < len(d.root.Content); i += 2 {
				if d.root.Content[i].Value != name {
					continue
				}
				header = d.root.Content[i].Line - 1
				if i+2 < len(d.root.Content) {
					pos = d.root.Content[i+2].Line - 1
				}
				break
			}
			if header < 0 || header >= end || pos <= header || pos > end {
				return nil
			}
			key, tail, ok := strings.Cut(lines[header], ":")
			if !ok || key != name {
				return nil
			}
			text, comment, hasComment := strings.Cut(tail, "#")
			if seq.Style&yaml.FlowStyle != 0 {
				if len(seq.Content) != 0 || strings.TrimSpace(text) != "[]" {
					return nil
				}
				lines[header] = name + ":"
				if hasComment {
					lines[header] += " #" + comment
				}
			} else {
				if strings.TrimSpace(text) != "" || seq.Column < 1 {
					return nil
				}
				indent = seq.Column - 1
			}
			if isProxy {
				// Append after existing proxies, before any comments that
				// introduce the next section. Reuse the old slot on rebinding.
				for pos > header+1 {
					line := strings.TrimSpace(lines[pos-1])
					if line != "" && !strings.HasPrefix(line, "#") {
						break
					}
					pos--
				}
				if d.proxy != nil {
					pos = d.proxy.Line - 1
					if pos <= header || pos >= end || !strings.HasSuffix(lines[pos], marker) {
						return nil
					}
					for _, part := range d.proxy.Content {
						if part.Line != d.proxy.Line {
							return nil
						}
					}
					remove[pos] = true
					if port == 0 && len(seq.Content) == 1 {
						lines[header] = name + ": []" + tail
					}
				}
			} else {
				pos = header + 1
				for _, n := range seq.Content {
					if !d.managed[n] {
						continue
					}
					line := n.Line - 1
					if line <= header || line >= end || strings.TrimSpace(lines[line]) != "- '"+n.Value+"' "+n.LineComment {
						return nil
					}
					remove[line] = true
				}
			}
		}
		prefix := strings.Repeat(" ", indent) + "- "
		if isProxy && port != 0 {
			item, err := yaml.Marshal(makeProxy(port))
			if err != nil {
				return nil
			}
			before[pos] = append(before[pos], prefix+strings.TrimSpace(string(item)))
		} else if !isProxy {
			for _, r := range p {
				before[pos] = append(before[pos], prefix+"'"+r.value()+"' "+r.comment())
			}
		}
	}
	out := make([]string, 0, len(lines)+len(p)+3)
	for i, line := range lines {
		out = append(out, before[i]...)
		if !remove[i] {
			out = append(out, line)
		}
	}
	out = append(out, before[len(lines)]...)
	return []byte(strings.Join(out, eol))
}

func sameContent(a, b *yaml.Node) bool {
	if a.Kind != b.Kind || a.Tag != b.Tag || a.Anchor != b.Anchor || a.Value != b.Value || len(a.Content) != len(b.Content) {
		return false
	}
	for i, n := range a.Content {
		if !sameContent(n, b.Content[i]) {
			return false
		}
	}
	return true
}
