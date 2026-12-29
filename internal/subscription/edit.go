package subscription

import (
	"bytes"
	"errors"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

var errLayout = errors.New("无法安全地局部编辑这种 YAML 写法，请在编辑器中检查锚点、别名或多行值")

// Preserve the order of local fields when a publisher merely reordered
// their mapping. New fields append in source order. Never reorder arrays.
func alignMappingOrder(local, next *yaml.Node) {
	if local.Kind != next.Kind {
		return
	}
	switch local.Kind {
	case yaml.MappingNode:
		index := make(map[string]int, len(next.Content)/2)
		for i := 0; i < len(next.Content); i += 2 {
			index[next.Content[i].Value] = i
		}
		aligned := make([]*yaml.Node, 0, len(next.Content))
		for i := 0; i < len(local.Content); i += 2 {
			key := local.Content[i].Value
			if j, ok := index[key]; ok {
				alignMappingOrder(local.Content[i+1], next.Content[j+1])
				aligned = append(aligned, next.Content[j], next.Content[j+1])
				delete(index, key)
			}
		}
		for j := 0; j < len(next.Content); j += 2 {
			if _, ok := index[next.Content[j].Value]; ok {
				aligned = append(aligned, next.Content[j], next.Content[j+1])
			}
		}
		next.Content = aligned
	case yaml.SequenceNode:
		for i := range min(len(local.Content), len(next.Content)) {
			alignMappingOrder(local.Content[i], next.Content[i])
		}
	}
}

// A desired sequence entry keeps the coordinates of its local counterpart.
// A new entry has zero coordinates. Only changed tokens or changed sequence
// spans are emitted. Everything else comes directly from the original bytes.
type editor struct {
	raw     []byte
	lines   []int
	eol     string
	columns map[int][]int
}

type edit struct {
	start, end int
	text       string
}

func editYAML(raw []byte, orig, want *yaml.Node) ([]byte, error) {
	if equal(orig, want) {
		return bytes.Clone(raw), nil
	}
	e := editor{raw: raw, lines: []int{0}, eol: "\n", columns: map[int][]int{}}
	if bytes.Contains(raw, []byte("\r\n")) {
		e.eol = "\r\n"
	}
	if bytes.HasPrefix(raw, []byte("\xef\xbb\xbf")) {
		e.lines[0] = 3
	}
	for i, b := range raw {
		if b == '\n' {
			e.lines = append(e.lines, i+1)
		}
	}
	changes, err := e.diff(orig, want)
	if err != nil {
		return nil, err
	}
	text, err := e.apply(0, len(raw), changes)
	if err != nil {
		return nil, err
	}
	out := []byte(text)
	check, err := document(out)
	if err != nil || !equal(want, check) {
		return nil, errLayout
	}
	return out, nil
}

func equal(a, b *yaml.Node) bool {
	if a == b {
		return true
	}
	if a == nil || b == nil || a.Kind != b.Kind || a.Tag != b.Tag || a.Value != b.Value || len(a.Content) != len(b.Content) {
		return false
	}
	for i, v := range a.Content {
		if !equal(v, b.Content[i]) {
			return false
		}
	}
	return true
}

func (e editor) apply(from, to int, changes []edit) (string, error) {
	var out strings.Builder
	if from < 0 || to > len(e.raw) || from > to {
		return "", errLayout
	}
	for _, change := range changes {
		if change.start < from || change.end < change.start || change.end > to {
			return "", errLayout
		}
		out.Write(e.raw[from:change.start])
		out.WriteString(change.text)
		from = change.end
	}
	out.Write(e.raw[from:to])
	return out.String(), nil
}

func (e editor) offset(n *yaml.Node) (int, error) {
	if n.Line <= 0 || n.Line > len(e.lines) || n.Column < 1 {
		return 0, errLayout
	}
	i := e.lines[n.Line-1]
	// yaml.v3 columns count Unicode code points, not bytes.
	// A flow sequence can occupy a single very long line.
	const stride = 128
	col := 1
	if block := (n.Column - 1) / stride; block > 0 {
		index := e.columns[n.Line]
		if index == nil {
			for j, c := i, 0; j < len(e.raw) && e.raw[j] != '\n'; c++ {
				if c%stride == 0 {
					index = append(index, j)
				}
				_, size := utf8.DecodeRune(e.raw[j:])
				j += size
			}
			e.columns[n.Line] = index
		}
		if block >= len(index) {
			return 0, errLayout
		}
		i = index[block]
		col += block * stride
	}
	for ; col < n.Column; col++ {
		if i >= len(e.raw) || e.raw[i] == '\n' {
			return 0, errLayout
		}
		_, size := utf8.DecodeRune(e.raw[i:])
		i += size
	}
	return i, nil
}

func (e editor) tokenEnd(n *yaml.Node) (int, error) {
	start, err := e.offset(n)
	if err != nil || start >= len(e.raw) || n.Style&yaml.TaggedStyle != 0 || n.Anchor != "" {
		return 0, errLayout
	}
	if n.Kind == yaml.ScalarNode {
		switch e.raw[start] {
		case '"', '\'':
			quote := e.raw[start]
			for i := start + 1; i < len(e.raw); i++ {
				c := e.raw[i]
				if c == '\\' && quote == '"' {
					i++
					continue
				}
				if c == quote {
					if c == '\'' && i+1 < len(e.raw) && e.raw[i+1] == c {
						i++
						continue
					}
					return i + 1, nil
				}
			}
		default:
			if n.Value != "" && bytes.HasPrefix(e.raw[start:], []byte(n.Value)) {
				return start + len(n.Value), nil
			}
		}
		return 0, errLayout
	}
	if n.Style&yaml.FlowStyle == 0 {
		return 0, errLayout
	}
	end := start + 1
	if len(n.Content) > 0 {
		end, err = e.tokenEnd(n.Content[len(n.Content)-1])
		if err != nil {
			return 0, err
		}
	}
	for end < len(e.raw) {
		switch e.raw[end] {
		case '#':
			for end < len(e.raw) && e.raw[end] != '\n' {
				end++
			}
		case ' ', '\r', '\n', '\t', ',':
			end++
		case ']', '}':
			return end + 1, nil
		default:
			return 0, errLayout
		}
	}
	return 0, errLayout
}

// blockEnd excludes trailing comments, blank lines and the final newline.
func (e editor) blockEnd(line, indent int) int {
	end := e.lines[line]
	for row := line; row < len(e.lines); row++ {
		start, stop := e.lines[row], len(e.raw)
		if row+1 < len(e.lines) {
			stop = e.lines[row+1] - 1
		}
		if stop > start && e.raw[stop-1] == '\r' {
			stop--
		}
		b := e.raw[start:stop]
		text := bytes.TrimLeft(b, " ")
		if len(text) == 0 || text[0] == '#' {
			continue
		}
		if row > line && len(b)-len(text) <= indent {
			break
		}
		if bytes.Equal(text, []byte("...")) {
			break
		}
		end = stop
	}
	return end
}

func (e editor) diff(a, b *yaml.Node) ([]edit, error) {
	if equal(a, b) {
		return nil, nil
	}
	if a.Anchor != "" || a.Kind == yaml.AliasNode {
		return nil, errLayout
	}
	if a.Kind != b.Kind {
		from, err := e.offset(a)
		if err != nil {
			return nil, err
		}
		to, err := e.tokenEnd(a)
		if err != nil {
			return nil, err
		}
		text, err := encode(b, true)
		if err != nil {
			return nil, err
		}
		return []edit{{from, to, text}}, nil
	}
	switch a.Kind {
	case yaml.MappingNode:
		var edits []edit
		next := 0
		for i := 0; i < len(a.Content); {
			if next >= len(b.Content) || !equal(a.Content[i], b.Content[next]) {
				start := i
				for i < len(a.Content) && (next >= len(b.Content) || !equal(a.Content[i], b.Content[next])) {
					i += 2
				}
				cuts, err := e.removeFields(a, start, i)
				if err != nil {
					return nil, err
				}
				edits = append(edits, cuts...)
				continue
			}
			nested, err := e.diff(a.Content[i+1], b.Content[next+1])
			if err != nil {
				return nil, err
			}
			edits = append(edits, nested...)
			i += 2
			next += 2
		}
		if next < len(b.Content) {
			add := mapping()
			add.Content = b.Content[next:]
			flow := a.Style&yaml.FlowStyle != 0
			text, err := encode(add, flow)
			if err != nil {
				return nil, err
			}
			var at int
			if flow {
				end, err := e.tokenEnd(a)
				if err != nil {
					return nil, err
				}
				at = end - 1
				text = strings.TrimSuffix(strings.TrimPrefix(text, "{"), "}")
				if len(a.Content) > 0 && !bytes.HasSuffix(bytes.TrimSpace(e.raw[:at]), []byte(",")) {
					text = ", " + text
				}
			} else {
				at = e.blockEnd(a.Line-1, a.Column-2)
				pad := strings.Repeat(" ", a.Column-1)
				text = e.eol + pad + strings.ReplaceAll(text, "\n", e.eol+pad)
			}
			edits = append(edits, edit{at, at, text})
		}
		return edits, nil
	case yaml.SequenceNode:
		return e.sequence(a, b)
	case yaml.ScalarNode:
		start, err := e.offset(a)
		if err != nil {
			return nil, err
		}
		end, err := e.tokenEnd(a)
		if err != nil {
			return nil, err
		}
		next := *b
		if next.Tag == "!!str" {
			next.Style = yaml.DoubleQuotedStyle
		}
		text, err := encode(&next, true)
		if err != nil {
			return nil, err
		}
		return []edit{{start, end, text}}, nil
	}
	return nil, errLayout
}

// removeFields removes complete key/value pairs, preserving the neighbouring
// fields' tokens and comments. In flow style exactly one adjacent comma is
// consumed. In block style a leading sequence dash stays on its own line.
func (e editor) removeFields(a *yaml.Node, start, end int) ([]edit, error) {
	if start == 0 && end == len(a.Content) {
		return nil, errLayout
	}
	if a.Style&yaml.FlowStyle != 0 {
		var from, to int
		var err error
		if end < len(a.Content) {
			from, err = e.offset(a.Content[start])
			if err != nil {
				return nil, err
			}
			to, err = e.offset(a.Content[end])
		} else {
			from, err = e.tokenEnd(a.Content[start-1])
			if err != nil {
				return nil, err
			}
			to, err = e.tokenEnd(a.Content[end-1])
		}
		if err != nil {
			return nil, err
		}
		return []edit{{start: from, end: to}}, nil
	}
	var cuts []edit
	for i := start; i < end; i += 2 {
		key := a.Content[i]
		at, err := e.offset(key)
		if err != nil {
			return nil, err
		}
		from := e.lines[key.Line-1]
		switch string(bytes.TrimSpace(e.raw[from:at])) {
		case "-":
			from = at
		case "":
			if from > 0 && e.raw[from-1] == '\n' {
				from--
				if from > 0 && e.raw[from-1] == '\r' {
					from--
				}
			}
		default:
			return nil, errLayout
		}
		cuts = append(cuts, edit{start: from, end: e.blockEnd(key.Line-1, key.Column-1)})
	}
	return cuts, nil
}

func (e editor) sequence(a, b *yaml.Node) ([]edit, error) {
	flow := a.Style&yaml.FlowStyle != 0
	indent := a.Column - 1
	start, end := 0, 0
	if flow {
		var err error
		start, err = e.offset(a)
		if err != nil {
			return nil, err
		}
		end, err = e.tokenEnd(a)
		if err != nil {
			return nil, err
		}
		start++
		end--
	}
	type span struct{ from, to, index int }
	type pos struct{ line, col int }
	old := make(map[pos]span, len(a.Content))
	var separators []string
	for i, child := range a.Content {
		var from, to int
		if flow {
			var err error
			from, err = e.offset(child)
			if err != nil {
				return nil, err
			}
			to, err = e.tokenEnd(child)
			if err != nil {
				return nil, err
			}
		} else {
			row := child.Line - 1
			for ; row >= a.Line-1; row-- {
				offset := e.lines[row]
				dash := offset + indent
				if dash < len(e.raw) && e.raw[dash] == '-' && len(bytes.TrimSpace(e.raw[offset:dash])) == 0 {
					break
				}
			}
			if row < a.Line-1 {
				return nil, errLayout
			}
			from, to = e.lines[row], e.blockEnd(row, indent)
		}
		if i == 0 {
			start = from
		} else {
			if from < end {
				return nil, errLayout
			}
			if !flow {
				// Keep preceding standalone comments with the original row
				// during insertion, movement or deletion of its neighbours.
				if nl := bytes.IndexByte(e.raw[end:from], '\n'); nl >= 0 {
					from = end + nl + 1
				}
			}
			separators = append(separators, string(e.raw[end:from]))
		}
		end = to
		old[pos{child.Line, child.Column}] = span{from, to, i}
	}
	if !flow && len(b.Content) == 0 {
		return []edit{{start, end, strings.Repeat(" ", indent+2) + "[]"}}, nil
	}
	var text strings.Builder
	for i, child := range b.Content {
		if i > 0 {
			switch {
			case i <= len(separators):
				text.WriteString(separators[i-1])
			case flow:
				text.WriteString(", ")
			default:
				text.WriteString(e.eol)
			}
		}
		if s, ok := old[pos{child.Line, child.Column}]; ok {
			orig := a.Content[s.index]
			nested, err := e.diff(orig, child)
			if err != nil {
				return nil, err
			}
			piece, err := e.apply(s.from, s.to, nested)
			if err != nil {
				return nil, err
			}
			text.WriteString(piece)
			continue
		}
		piece, err := encode(child, flow)
		if err != nil {
			return nil, err
		}
		if !flow {
			pad := strings.Repeat(" ", indent)
			piece = pad + "- " + strings.ReplaceAll(piece, "\n", e.eol+pad+"  ")
		}
		text.WriteString(piece)
	}
	return []edit{{start, end, text.String()}}, nil
}

func encode(n *yaml.Node, flow bool) (string, error) {
	if anchored(n) {
		return "", errLayout
	}
	c := clone(n)
	var prepare func(*yaml.Node)
	prepare = func(x *yaml.Node) {
		// Never transplant source comments, anchors or presentation tags into
		// a user's unrelated document.
		x.HeadComment, x.FootComment, x.LineComment = "", "", ""
		if flow {
			if x.Kind != yaml.ScalarNode {
				x.Style = yaml.FlowStyle
			} else if x.Tag == "!!str" && strings.ContainsAny(x.Value, "\r\n") {
				x.Style = yaml.DoubleQuotedStyle
			}
		}
		for _, child := range x.Content {
			prepare(child)
		}
	}
	prepare(c)
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if enc.Encode(c) != nil || enc.Close() != nil {
		return "", errLayout
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}
