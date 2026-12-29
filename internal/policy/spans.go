package policy

import (
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// A span includes attached comments on block rows, but only the quoted scalar
// in a flow sequence. Whitespace and separators outside the spans stay put.
type span struct{ start, end int }

func (s *source) scalar(n *yaml.Node) (span, error) {
	if n.Kind != yaml.ScalarNode || n.Anchor != "" || n.Style & ^(yaml.SingleQuotedStyle|yaml.DoubleQuotedStyle) != 0 {
		return span{}, errLayout
	}
	start, err := s.offset(n)
	if err != nil {
		return span{}, err
	}
	line := s.data[start:s.lineEnd(n.Line)]
	if n.Style == 0 {
		if !strings.HasPrefix(line, n.Value) {
			return span{}, errLayout
		}
		return span{start, start + len(n.Value)}, nil
	}
	if len(line) < 2 || line[0] != '\'' && line[0] != '"' {
		return span{}, errLayout
	}
	for i := 1; i < len(line); i++ {
		if line[0] == '"' && line[i] == '\\' {
			i++
			continue
		}
		if line[i] != line[0] {
			continue
		}
		if line[0] == '\'' && i+1 < len(line) && line[i+1] == '\'' {
			i++
			continue
		}
		return span{start, start + i + 1}, nil
	}
	return span{}, errLayout
}

func (s source) reordered(spans []span, order []int) []byte {
	var b strings.Builder
	b.Grow(len(s.data))
	pos := 0
	for i, slot := range spans {
		b.WriteString(s.data[pos:slot.start])
		item := spans[order[i]]
		b.WriteString(s.data[item.start:item.end])
		pos = slot.end
	}
	b.WriteString(s.data[pos:])
	return []byte(b.String())
}

func (s source) block(p *Policy, op operation, i int, order []int, raw string) ([]byte, error) {
	items := p.sequence.Content
	rows := make([]span, len(items))
	var prefix string
	for k, n := range items {
		token, err := s.scalar(n)
		if err != nil {
			return nil, err
		}
		start, end := s.lines[n.Line-1], s.lineEnd(n.Line)
		if k > 0 && start <= rows[k-1].end {
			return nil, errLayout
		}
		before := s.data[start:token.start]
		after := strings.TrimSpace(s.data[token.end:end])
		if strings.TrimSpace(before) != "-" || after != "" && !strings.HasPrefix(after, "#") {
			return nil, errLayout
		}
		if op == replace && k == i {
			return s.splice(token.start, token.end, quote(raw, n.Style)), nil
		}
		// yaml.v3 associates comments differently under CRLF. Attach only
		// consecutive comments aligned with the dash, never a section header.
		indent := strings.IndexByte(before, '-')
		for line := n.Line - 1; line > p.RulesLine; line-- {
			pos := s.lines[line-1]
			comment := s.data[pos:s.lineEnd(line)]
			if !strings.HasPrefix(strings.TrimSpace(comment), "#") || strings.IndexByte(comment, '#') != indent {
				break
			}
			start = pos
		}
		rows[k] = span{start, end}
		if k == 0 || k == i {
			prefix = before
		}
	}
	switch op {
	case insert:
		row := prefix + quote(raw, 0)
		if i == len(rows) {
			pos := rows[i-1].end
			return s.splice(pos, pos, s.newline+row), nil
		}
		pos := rows[i].start
		return s.splice(pos, pos, row+s.newline), nil
	case remove:
		start, end := rows[i].start, rows[i].end
		if end < len(s.data) {
			end = s.lines[items[i].Line]
		} else if start > 0 && s.data[start-1] == '\n' {
			start--
			if start > 0 && s.data[start-1] == '\r' {
				start--
			}
		}
		if len(rows) == 1 {
			pos, err := s.afterKey(p.RulesLine)
			if err != nil || pos > start {
				return nil, errLayout
			}
			return []byte(s.data[:pos] + " []" + s.data[pos:start] + s.data[end:]), nil
		}
		return s.splice(start, end, ""), nil
	default:
		return s.reordered(rows, order), nil
	}
}

func (s source) flow(p *Policy, op operation, i int, order []int, raw string) ([]byte, error) {
	rows := make([]span, len(p.Rules))
	for k, n := range p.sequence.Content {
		row, err := s.scalar(n)
		if err != nil || n.Style == 0 {
			return nil, errLayout
		}
		if op == replace && k == i {
			return s.splice(row.start, row.end, quote(raw, n.Style)), nil
		}
		if k > 0 && (row.start <= rows[k-1].end || strings.TrimSpace(s.data[rows[k-1].end:row.start]) != ",") {
			return nil, errLayout
		}
		rows[k] = row
	}
	switch op {
	case insert:
		if i == len(rows) {
			pos := rows[i-1].end
			return s.splice(pos, pos, ", "+strconv.Quote(raw)), nil
		}
		pos := rows[i].start
		return s.splice(pos, pos, strconv.Quote(raw)+", "), nil
	case remove:
		start, end := rows[i].start, rows[i].end
		if i+1 < len(rows) {
			end = rows[i+1].start
		} else if i > 0 {
			start = rows[i-1].end
		} else {
			rest := s.data[end:]
			ws := len(rest) - len(strings.TrimLeft(rest, " \r\n\t"))
			if strings.HasPrefix(rest[ws:], ",") {
				end += ws + 1
			}
		}
		return s.splice(start, end, ""), nil
	default:
		return s.reordered(rows, order), nil
	}
}
