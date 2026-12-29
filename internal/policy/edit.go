package policy

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// Edit indexes refer to the original snapshot. Move's destination is the final
// index, Insert(len(p.Rules), ...) appends. Nothing below writes a file.
func (p *Policy) Insert(index int, raw string) ([]byte, error) { return p.edit(insert, index, 0, raw) }
func (p *Policy) Replace(index int, raw string) ([]byte, error) {
	return p.edit(replace, index, 0, raw)
}
func (p *Policy) Delete(index int) ([]byte, error)       { return p.edit(remove, index, 0, "") }
func (p *Policy) Move(from, to int) ([]byte, error)      { return p.edit(move, from, to, "") }
func (p *Policy) Swap(first, second int) ([]byte, error) { return p.edit(swap, first, second, "") }

// Retarget changes the destination alone, including for logical conditions
// containing commas. Keep the existing spelling, spacing and rule parameters.
func (p *Policy) Retarget(index int, target string) ([]byte, error) {
	if index < 0 || index >= len(p.Rules) {
		return nil, errPosition
	}
	r := p.Rules[index]
	if r.Type == "SUB-RULE" {
		return nil, errors.New("子规则名称不是策略组")
	}
	if strings.ContainsAny(target, ",\r\n") || strings.TrimSpace(target) != target || target == "" {
		return nil, errors.New("策略名称无效")
	}
	i := strings.IndexByte(r.Raw, ',') + 1
	if compoundPayload(r.Type) {
		i = strings.LastIndexByte(r.Raw, ',') + 1
	} else if r.Type != "MATCH" {
		i += strings.IndexByte(r.Raw[i:], ',') + 1
	}
	i += strings.Index(r.Raw[i:], r.Target)
	return p.Replace(index, r.Raw[:i]+target+r.Raw[i+len(r.Target):])
}

// RuleIndexes returns direct references in file order, without deduplication.
func (p *Policy) RuleIndexes(target string) []int {
	var out []int
	for _, r := range p.Rules {
		if r.Type != "SUB-RULE" && r.Target == target {
			out = append(out, r.Index)
		}
	}
	return out
}

type operation int

const (
	insert operation = iota
	replace
	remove
	move
	swap
)

var (
	errPosition = errors.New("规则位置超出范围")
	errLayout   = errors.New("无法安全定位这段 YAML，请在编辑器中修改")
)

func (p *Policy) edit(op operation, i, j int, raw string) ([]byte, error) {
	n := len(p.Rules)
	if i < 0 || i > n || op != insert && i == n || (op == move || op == swap) && (j < 0 || j >= n) {
		return nil, errPosition
	}
	if op == insert || op == replace {
		if strings.ContainsAny(raw, "\r\n\x00") || !utf8.ValidString(raw) {
			return nil, errors.New("一次只能编辑一条单行规则")
		}
		r, _, err := parseRule(raw)
		if err != nil {
			return nil, err
		}
		if r.Type != "SUB-RULE" && !builtin(r.Target) && p.DefinitionLine(r.Target) == 0 {
			return nil, fmt.Errorf("策略 %s 没有对应的组或节点", r.Target)
		}
	}
	if (op == move || op == swap) && i == j || op == replace && raw == p.Rules[i].Raw {
		return bytes.Clone(p.raw), nil
	}
	if p.sequence != nil && (p.sequence.Anchor != "" || p.sequence.Kind == yaml.AliasNode || p.RulesLine == 0) {
		return nil, errLayout
	}

	// Keep occurrence identities separate even if two rules have equal text.
	order := make([]int, n)
	for k := range order {
		order[k] = k
	}
	switch op {
	case insert:
		order = slices.Insert(order, i, -1)
	case replace:
		order[i] = -1
	case remove:
		order = slices.Delete(order, i, i+1)
	case swap:
		order[i], order[j] = order[j], order[i]
	case move:
		order = slices.Delete(order, i, i+1)
		order = slices.Insert(order, j, i)
	}
	src := newSource(p.raw)
	var data []byte
	var err error
	switch {
	case n == 0:
		data, err = src.first(p, raw)
	case p.sequence.Style&yaml.FlowStyle != 0:
		data, err = src.flow(p, op, i, order, raw)
	default:
		data, err = src.block(p, op, i, order, raw)
	}
	if err != nil {
		return nil, err
	}
	check, err := Parse(data)
	if err != nil || len(check.Rules) != len(order) {
		return nil, errLayout
	}
	for k, index := range order {
		want := raw
		if index >= 0 {
			want = p.Rules[index].Raw
		}
		if check.Rules[k].Raw != want {
			return nil, errLayout
		}
	}
	return data, nil
}

type source struct {
	data    string
	lines   []int
	newline string
	// Flow sequences can put thousands of Unicode scalars on one line.
	// Remember the last column so consecutive lookups scan each byte once.
	cursorLine, cursorColumn, cursorOffset int
}

func newSource(raw []byte) source {
	s := source{data: string(raw), lines: []int{0}, newline: "\n"}
	if i := strings.IndexByte(s.data, '\n'); i > 0 && s.data[i-1] == '\r' {
		s.newline = "\r\n"
	}
	for i, b := range raw {
		if b == '\n' {
			s.lines = append(s.lines, i+1)
		}
	}
	return s
}

func (s source) lineEnd(line int) int {
	if line >= len(s.lines) {
		return len(s.data)
	}
	i := s.lines[line] - 1
	if i > 0 && s.data[i-1] == '\r' {
		i--
	}
	return i
}

// YAML columns count Unicode characters. All edit spans are byte offsets.
func (s *source) offset(n *yaml.Node) (int, error) {
	if n.Line < 1 || n.Line > len(s.lines) || n.Column < 1 {
		return 0, errLayout
	}
	start, end := s.lines[n.Line-1], s.lineEnd(n.Line)
	col := 1
	if n.Line == s.cursorLine && n.Column >= s.cursorColumn {
		start, col = s.cursorOffset, s.cursorColumn
	} else if n.Line == 1 && strings.HasPrefix(s.data, "\uFEFF") {
		start += 3
	}
	for ; col < n.Column; col++ {
		if start >= end {
			return 0, errLayout
		}
		_, width := utf8.DecodeRuneInString(s.data[start:end])
		start += width
	}
	s.cursorLine, s.cursorColumn, s.cursorOffset = n.Line, n.Column, start
	return start, nil
}

func (s source) splice(start, end int, replacement string) []byte {
	return []byte(s.data[:start] + replacement + s.data[end:])
}

func quote(v string, style yaml.Style) string {
	if style&yaml.SingleQuotedStyle != 0 {
		return "'" + strings.ReplaceAll(v, "'", "''") + "'"
	}
	if style == 0 && !strings.Contains(v, " #") && !strings.Contains(v, ": ") && !strings.HasSuffix(v, ":") && strings.TrimSpace(v) == v && !strings.ContainsAny(v, "\t\u0085\u2028\u2029") && len(v) > 0 && isLetter(v[0]) {
		return v
	}
	return strconv.Quote(v)
}
func isLetter(b byte) bool { return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' }

func (s source) first(p *Policy, raw string) ([]byte, error) {
	one := "[" + strconv.Quote(raw) + "]"
	if p.sequence != nil {
		n := p.sequence
		if n.Tag == "!!null" && n.Value == "" {
			i, err := s.afterKey(p.RulesLine)
			if err != nil {
				return nil, err
			}
			return s.splice(i, i, " "+one), nil
		}
		i, err := s.offset(n)
		if err != nil {
			return nil, err
		}
		if n.Tag == "!!null" && strings.HasPrefix(s.data[i:], n.Value) {
			return s.splice(i, i+len(n.Value), one), nil
		}
		if n.Kind != yaml.SequenceNode || !strings.HasPrefix(s.data[i:], "[") {
			return nil, errLayout
		}
		return s.splice(i+1, i+1, strconv.Quote(raw)), nil
	}
	if p.root.Style&yaml.FlowStyle != 0 {
		i, err := s.offset(p.root)
		if err != nil || !strings.HasPrefix(s.data[i:], "{") {
			return nil, errLayout
		}
		entry := "rules: " + one
		if len(p.root.Content) > 0 {
			entry += ", "
		}
		return s.splice(i+1, i+1, entry), nil
	}
	i := len(s.data)
	for k := len(s.lines) - 1; k >= 0; k-- {
		line := strings.TrimSpace(s.data[s.lines[k]:s.lineEnd(k+1)])
		if line == "..." || strings.HasPrefix(line, "... #") {
			i = s.lines[k]
			break
		}
		if line != "" && !strings.HasPrefix(line, "#") {
			break
		}
	}
	text := strings.Repeat(" ", p.root.Column-1) + "rules:" + s.newline + strings.Repeat(" ", p.root.Column+1) + "- " + quote(raw, 0)
	if i > 0 && s.data[i-1] != '\n' {
		text = s.newline + text
	}
	if i < len(s.data) || strings.HasSuffix(s.data, "\n") {
		text += s.newline
	}
	return s.splice(i, i, text), nil
}

func (s source) afterKey(line int) (int, error) {
	if line <= 0 || line > len(s.lines) {
		return 0, errLayout
	}
	start := s.lines[line-1]
	colon := strings.IndexByte(s.data[start:s.lineEnd(line)], ':')
	if colon < 0 {
		return 0, errLayout
	}
	return start + colon + 1, nil
}
