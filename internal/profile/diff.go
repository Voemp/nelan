package profile

import (
	"bytes"
	"errors"
	"os"
	"slices"
	"strings"
)

var ErrSelection = errors.New("请选择本次预览中的有效变更")

// Preview holds safe display data separately from the exact bytes it was
// generated from. Select creates another preview that must itself be confirmed.
type Preview struct {
	BaseVersion, Version string
	Hunks                []Hunk
	// InvalidBase signals an externally damaged file. Its old lines are
	// completely masked. Only a valid replacement can be confirmed.
	InvalidBase bool

	base, next []byte
	edits      []edit
	stamp      os.FileInfo
}

// IDs are one-based and local to this preview. The two sides of a move
// share a single ID to avoid silently duplicating or dropping a rule.
type Hunk struct {
	ID    int
	Lines []DiffLine
}

type DiffLine struct {
	Kind             string // "-", "+", or " " for context
	OldLine, NewLine int    // zero if absent on that side
	Text             string
}

// Raw returns a private copy for the editor or core. Never log this data.
func (p *Preview) Raw() []byte { return bytes.Clone(p.next) }

func (p Preview) String() string   { return "Mihomo YAML " + p.BaseVersion + " → " + p.Version }
func (p Preview) GoString() string { return p.String() }

// Compare validates the candidate and computes an ordered line diff.
// A nil base represents a first import.
func Compare(base, candidate []byte) (*Preview, error) {
	return compare(base, candidate, false)
}

func compare(base, candidate []byte, allowDamaged bool) (*Preview, error) {
	next, err := Parse(candidate)
	if err != nil {
		return nil, err
	}
	var old *Document
	if base != nil {
		old, err = Parse(base)
		if err != nil && !allowDamaged {
			return nil, err
		}
	}
	p := &Preview{Version: next.Version, next: next.Raw}
	if old != nil {
		p.BaseVersion = old.Version
		p.base = old.Raw
	} else if base != nil {
		p.InvalidBase = true
		p.BaseVersion = digest(base)
		p.base = bytes.Clone(base)
	}
	before, after := lines(p.base), lines(p.next)
	p.edits = changes(before, after)
	if len(p.edits) > 0 {
		p.render(redact(old, before), redact(next, after))
	}
	return p, nil
}

// Select adopts only the requested edits, then reruns all local validation.
// Private raw lines, including their original terminators, are copied verbatim.
func (p *Preview) Select(ids ...int) (*Preview, error) {
	if len(ids) == 0 {
		return nil, ErrSelection
	}
	wanted := make(map[int]bool)
	for _, id := range ids {
		wanted[id] = true
	}
	before, after := lines(p.base), lines(p.next)
	var b strings.Builder
	at := 0
	for _, e := range p.edits {
		if !wanted[e.id] {
			continue
		}
		for _, line := range before[at:e.a] {
			b.WriteString(line)
		}
		for _, line := range after[e.b:e.endB] {
			b.WriteString(line)
		}
		at = e.endA
	}
	for id := range wanted {
		if id < 1 || id > len(p.Hunks) {
			return nil, ErrSelection
		}
	}
	for _, line := range before[at:] {
		b.WriteString(line)
	}
	selected, err := compare(p.base, []byte(b.String()), p.InvalidBase)
	if err != nil {
		return nil, err
	}
	selected.stamp = p.stamp
	return selected, nil
}

func lines(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	out := strings.SplitAfter(string(raw), "\n")
	if out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}

type edit struct{ a, endA, b, endB, id int }

func (p *Preview) render(before, after []string) {
	const contextLines = 2
	for i, e := range p.edits {
		if e.id > len(p.Hunks) {
			p.Hunks = append(p.Hunks, Hunk{ID: e.id})
		}
		h := &p.Hunks[e.id-1]
		add := func(kind string, old, new int, text string) {
			if kind == " " && text != after[new-1] {
				text = hidden
			}
			h.Lines = append(h.Lines, DiffLine{kind, old, new, text})
		}
		prev, limit := 0, len(before)
		if i > 0 {
			prev = p.edits[i-1].endA
			if p.edits[i-1].id == e.id {
				prev += contextLines
			}
		}
		if i+1 < len(p.edits) {
			limit = p.edits[i+1].a
		}
		for j := max(prev, e.a-contextLines); j < e.a; j++ {
			add(" ", j+1, e.b-(e.a-j)+1, before[j])
		}
		for j := e.a; j < e.endA; j++ {
			add("-", j+1, 0, before[j])
		}
		for j := e.b; j < e.endB; j++ {
			add("+", 0, j+1, after[j])
		}
		for j := e.endA; j < min(limit, e.endA+contextLines); j++ {
			add(" ", j+1, e.endB+(j-e.endA)+1, before[j])
		}
	}
}

// Align lines by content and occurrence, never by a set. Large files are
// partitioned using unique common lines and an increasing subsequence. Tiny
// intervals also match duplicates with an exact longest common subsequence.
func changes(a, b []string) []edit {
	var edits []edit
	var diff func(int, int, int, int, int)
	diff = func(i, m, j, n, depth int) {
		for i < m && j < n && a[i] == b[j] {
			i++
			j++
		}
		for i < m && j < n && a[m-1] == b[n-1] {
			m--
			n--
		}
		if i == m && j == n {
			return
		}
		if i < m && j < n && depth < 32 {
			anchors := matches(a[i:m], b[j:n])
			if len(anchors) > 0 {
				x, y := i, j
				for _, pair := range anchors {
					diff(x, i+pair[0], y, j+pair[1], depth+1)
					x, y = i+pair[0]+1, j+pair[1]+1
				}
				diff(x, m, y, n, depth+1)
				return
			}
		}
		// Split independent field or policy replacements from adjacent moves.
		for i < m && j < n && sameLineField(a[i], b[j]) {
			edits = append(edits, edit{a: i, endA: i + 1, b: j, endB: j + 1})
			i++
			j++
		}
		x, y := m, n
		for i < x && j < y && sameLineField(a[x-1], b[y-1]) {
			x--
			y--
		}
		if i != x || j != y {
			edits = append(edits, edit{a: i, endA: x, b: j, endB: y})
		}
		for x < m {
			edits = append(edits, edit{a: x, endA: x + 1, b: y, endB: y + 1})
			x++
			y++
		}
	}
	diff(0, len(a), 0, len(b), 0)
	deletions, insertions := make(map[string][]int), make(map[string][]int)
	for i, e := range edits {
		if e.b == e.endB {
			key := strings.Join(a[e.a:e.endA], "")
			deletions[key] = append(deletions[key], i)
		} else if e.a == e.endA {
			key := strings.Join(b[e.b:e.endB], "")
			insertions[key] = append(insertions[key], i)
		}
	}
	pairs := make(map[int]int)
	for key, from := range deletions {
		if to := insertions[key]; len(from) == 1 && len(to) == 1 {
			pairs[min(from[0], to[0])] = max(from[0], to[0])
		}
	}
	id := 0
	for i := range edits {
		if edits[i].id != 0 {
			continue
		}
		id++
		edits[i].id = id
		if other, ok := pairs[i]; ok {
			edits[other].id = id
		}
	}
	return edits
}

func sameLineField(a, b string) bool {
	if key, _, ok := strings.Cut(a, ": "); ok && simpleKey.MatchString(strings.TrimSpace(key)) {
		return strings.HasPrefix(b, key+": ")
	}
	if strings.HasPrefix(strings.TrimSpace(a), "- ") {
		if end := strings.LastIndexByte(a, ','); end > 0 {
			return strings.HasPrefix(b, a[:end+1])
		}
	}
	return false
}

func matches(a, b []string) [][2]int {
	m, n := len(a), len(b)
	if m <= 65536/n {
		grid := make([]int, (m+1)*(n+1))
		for i := m - 1; i >= 0; i-- {
			for j := n - 1; j >= 0; j-- {
				k := i*(n+1) + j
				if a[i] == b[j] {
					grid[k] = 1 + grid[k+n+2]
				} else {
					grid[k] = max(grid[k+n+1], grid[k+1])
				}
			}
		}
		var out [][2]int
		for i, j := 0, 0; i < m && j < n; {
			k := i*(n+1) + j
			if a[i] == b[j] {
				out = append(out, [2]int{i, j})
				i++
				j++
			} else if grid[k+n+1] >= grid[k+1] {
				i++
			} else {
				j++
			}
		}
		return out
	}
	unique := func(lines []string) map[string]int {
		pos := make(map[string]int, len(lines))
		for i, s := range lines {
			if _, ok := pos[s]; ok {
				pos[s] = -1
			} else {
				pos[s] = i
			}
		}
		return pos
	}
	left, right := unique(a), unique(b)
	var tails, last []int
	prev := make([]int, m)
	for i, s := range a {
		j, ok := right[s]
		if !ok || j < 0 || left[s] < 0 {
			continue
		}
		k, _ := slices.BinarySearch(tails, j)
		if k == len(tails) {
			tails = append(tails, j)
			last = append(last, i)
		} else {
			tails[k], last[k] = j, i
		}
		if k > 0 {
			prev[i] = last[k-1]
		}
	}
	out := make([][2]int, len(tails))
	if len(out) > 0 {
		i := last[len(last)-1]
		for k := len(out) - 1; k >= 0; k-- {
			out[k] = [2]int{i, right[a[i]]}
			i = prev[i]
		}
	}
	return out
}
