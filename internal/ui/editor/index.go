package editor

import (
	"hash/maphash"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"nelan/internal/fields"
)

// The index is for navigation only. It never rewrites YAML or decides if a
// configuration can be applied. In particular it does not resolve aliases.
type outline struct {
	points   []point
	sections []point
	problem  string
	line     int
}

type point struct {
	line, column int    // one-based, column counts Unicode code points
	path         string // catalog keys and one-based ordinals only
	rule         string // a recognized rule kind, never its payload
	ref          Reference
}

// Reference identifies a setting within this process. Its zero value, a
// missing item or an ambiguous match cannot be used for navigation.
type Reference struct{ id uint64 }

var (
	referenceSeed = maphash.MakeSeed()
	errorLine     = regexp.MustCompile(`^yaml: line ([0-9]+):`)
	fieldName     = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
)

func indexYAML(text string) *outline {
	d := &outline{}
	dec := yaml.NewDecoder(strings.NewReader(text))
	var root yaml.Node
	if err := dec.Decode(&root); err == io.EOF {
		return d
	} else if err != nil {
		// Parser errors may quote a key, scalar or comment. Only extract a
		// numeric position from the standard prefix.
		d.problem = "YAML 语法需要检查，草稿已保留。"
		if m := errorLine.FindStringSubmatch(err.Error()); m != nil {
			d.line, _ = strconv.Atoi(m[1])
		}
		return d
	}
	if len(root.Content) != 1 || root.Content[0].Kind != yaml.MappingNode {
		d.problem = "配置顶层应为字段映射。"
		return d
	}
	var next yaml.Node
	if err := dec.Decode(&next); err != io.EOF {
		d.problem = "请检查 YAML 文档分隔符，配置应为单份文档。"
		d.line = next.Line
		return d
	}
	d.walk(root.Content[0], "", 0)
	return d
}

func (d *outline) walk(n *yaml.Node, path string, owner uint64) {
	switch n.Kind {
	case yaml.MappingNode:
		seen := make(map[string]bool, len(n.Content)/2)
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			child, scope := "?", owner
			switch {
			case k.Kind != yaml.ScalarNode:
				// Complex keys do not denote Mihomo fields.
			case path == "proxy-providers" || path == "rule-providers":
				child, scope = path+".*", maphash.String(referenceSeed, k.Value)
			case fieldName.MatchString(k.Value):
				child = k.Value
				if path != "" {
					child = path + "." + child
				}
			}
			if seen[k.Value] && k.Kind == yaml.ScalarNode && d.problem == "" {
				d.problem, d.line = "同一映射中有重复字段，请核对后预览。", k.Line
			}
			seen[k.Value] = true
			p := d.add(k, v, child, scope)
			if path == "" {
				d.sections = append(d.sections, p)
			}
			d.walk(v, p.path, scope)
		}
	case yaml.SequenceNode:
		for i, item := range n.Content {
			scope := owner
			if item.Kind == yaml.MappingNode {
				for j := 0; j+1 < len(item.Content); j += 2 {
					if item.Content[j].Value == "name" {
						scope = maphash.String(referenceSeed, item.Content[j+1].Value)
						break
					}
				}
			}
			child := path + "[" + strconv.Itoa(i+1) + "]"
			p := d.add(item, item, child, scope)
			d.walk(item, p.path, scope)
		}
	}
}

func (d *outline) add(at, value *yaml.Node, path string, owner uint64) point {
	p := point{line: at.Line, column: at.Column, path: path}
	f, ok := fields.Lookup(path)
	if !ok {
		p.path = "?"
	} else if !f.Sensitive {
		// Ignore list indices so an unambiguous moved rule still resolves.
		// A node's name distinguishes identical fields on different nodes.
		if content, ok := contentID(value); ok {
			p.ref.id = maphash.Comparable(referenceSeed, struct {
				Path           string
				Content, Owner uint64
			}{f.Path, content, owner})
		}
		if f.Path == "rules[]" {
			kind, _, _ := strings.Cut(value.Value, ",")
			p.rule = strings.Clone(fields.ExplainRule(strings.TrimSpace(kind), "").RuleType)
		}
	}
	d.points = append(d.points, p)
	return p
}

// Collections have an empty Value. Include their ordered children and YAML
// types, but ignore formatting, comments and source positions. An alias may
// refer to different content in a different version, so decline to resolve it.
func contentID(n *yaml.Node) (uint64, bool) {
	if n.Kind == yaml.AliasNode {
		return 0, false
	}
	id := maphash.Comparable(referenceSeed, struct {
		Kind       yaml.Kind
		Tag, Value string
	}{n.Kind, n.Tag, n.Value})
	for _, child := range n.Content {
		v, ok := contentID(child)
		if !ok {
			return 0, false
		}
		id = maphash.Comparable(referenceSeed, [2]uint64{id, v})
	}
	return id, true
}

// at also handles flow maps and lists on a single line. Indentation and the
// list dash before the first key belong to the first field on that line.
func (d *outline) at(line, col int) (point, bool) {
	i := sort.Search(len(d.points), func(i int) bool {
		p := d.points[i]
		return p.line > line || p.line == line && p.column > col
	})
	if i > 0 && d.points[i-1].line == line {
		return d.points[i-1], true
	}
	if i < len(d.points) && d.points[i].line == line {
		return d.points[i], true
	}
	return point{}, false
}

func (d *outline) resolve(ref Reference) (point, bool) {
	if ref.id == 0 || d.problem != "" {
		return point{}, false
	}
	var match point
	for _, p := range d.points {
		if p.ref == ref {
			if match.line != 0 {
				return point{}, false
			}
			match = p
		}
	}
	return match, match.line != 0
}

func (p point) explain(version string) fields.Info {
	if p.rule != "" {
		return fields.ExplainRule(p.rule, version)
	}
	return fields.Explain(p.path, version)
}
