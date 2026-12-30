// Package profile edits the single Mihomo YAML file. Raw documents and
// metadata are private local data. Only the redacted diff is for display.
package profile

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// Document is a snapshot. Treat it as immutable, including Raw. Parse keeps the
// original bytes (including comments, unknown keys, BOM and line endings).
type Document struct {
	Raw          []byte `json:"-"`
	Version      string
	MixedPort    int
	Tun          bool
	Groups       []Group
	Proxies      []Proxy
	Rules        []Rule
	Dependencies []Dependency
	Listeners    []Listener

	source *yaml.Node
	fields map[string]field
}

// Formatting an entire snapshot must not dump Raw or private metadata.
func (d Document) String() string   { return "Mihomo YAML " + d.Version }
func (d Document) GoString() string { return d.String() }

type Group struct {
	Location
	Name, Type                                         string
	Members                                            []Member
	Use                                                []Member
	IncludeAll, IncludeAllProxies, IncludeAllProviders bool
}

type Member struct {
	Location
	Name string
}

type Proxy struct {
	Location
	Name, Type, Server, DialerProxy string
	Port                            int
}

type Rule struct {
	Location
	Raw, Type, Payload, Target string
	Params                     []string
}

// Location paths use zero-based indices (e.g. proxy-groups[0].proxies[1]).
// Lines and columns are one-based. Identity is independent of list position.
type Location struct {
	Path, Version string
	Line, Column  int
	Identity      string
	Ambiguous     bool
}

type field struct {
	Location
	value *yaml.Node
}

// Locate returns the key or list item's position in this exact version.
func (d *Document) Locate(path string) (Location, bool) {
	f, ok := d.fields[path]
	return f.Location, ok
}

// HasNameservers checks the explicit list after expanding aliases and merge
// keys. Keep the actual resolver strings private. Protocol and endpoint
// validation remain the responsibility of the core.
func (d *Document) HasNameservers() bool {
	n := d.node("dns.nameserver")
	if n == nil || n.Kind != yaml.SequenceNode || len(n.Content) == 0 {
		return false
	}
	for _, entry := range n.Content {
		if entry.Kind != yaml.ScalarNode || entry.Tag != "!!str" || strings.TrimSpace(entry.Value) == "" {
			return false
		}
	}
	return true
}

// PublicSetting is intentionally limited to scalar network options with
// finite domains. Arbitrary YAML keys and values must not reach diagnostics.
func (d *Document) PublicSetting(path string) string {
	n := d.node(path)
	if n == nil || n.Kind != yaml.ScalarNode {
		return ""
	}
	v := strings.ToLower(n.Value)
	switch path {
	case "port", "socks-port":
		if p, err := strconv.ParseUint(v, 10, 16); err == nil {
			return strconv.Itoa(int(p))
		}
	case "allow-lan", "dns.enable":
		if v == "true" || v == "false" {
			return v
		}
	case "mode":
		if v == "direct" || v == "rule" || v == "global" {
			return v
		}
	case "tun.stack":
		if v == "system" || v == "gvisor" || v == "mixed" {
			return v
		}
	case "dns.enhanced-mode":
		if v == "fake-ip" || v == "redir-host" {
			return v
		}
	}
	return ""
}

// At returns the closest key or list item on this line, never a key on a
// preceding line. The line and optional column use YAML's one-based units.
func (d *Document) At(line, column int) (Location, bool) {
	var best Location
	if d == nil || line <= 0 {
		return best, false
	}
	for _, f := range d.fields {
		if f.Line != line || column > 0 && f.Column > column {
			continue
		}
		if best.Line == 0 || column > 0 && f.Column > best.Column || column == 0 && f.Column < best.Column {
			best = f.Location
		} else if f.Column == best.Column && f.Path != best.Path {
			best.Ambiguous = true
		}
	}
	return best, best.Line > 0
}

// Resolve follows a moved rule, member or named object. It never guesses
// between duplicates or falls back to highlighting an unrelated old line.
func (d *Document) Resolve(old Location) (Location, bool) {
	if d.Version == old.Version {
		return d.Locate(old.Path)
	}
	if !old.Ambiguous && old.Identity != "" {
		for _, f := range d.fields {
			if f.Identity == old.Identity && !f.Ambiguous {
				return f.Location, true
			}
		}
	}
	return Location{}, false
}

// ValidationError deliberately omits YAML values and parser diagnostics,
// which can contain keys, credentials or subscription URLs.
type ValidationError struct {
	Line, Column  int
	Path, Message string
}

func (e *ValidationError) Error() string {
	if e.Line > 0 {
		return fmt.Sprintf("YAML 第 %d 行 %s %s", e.Line, e.Path, e.Message)
	}
	return "YAML " + e.Message
}

func invalid(n *yaml.Node, path, message string) error {
	// Mapping keys such as provider names can themselves be URLs. The
	// exact line and column remain available to the editor.
	for _, section := range []string{"proxy-providers", "rule-providers", "sub-rules", "dns.nameserver-policy", "dns.proxy-server-nameserver-policy"} {
		if strings.HasPrefix(path, section+".") || strings.HasPrefix(path, section+"[") {
			path = section
			break
		}
	}
	e := &ValidationError{Path: path, Message: message}
	if n != nil {
		e.Line, e.Column = n.Line, n.Column
	}
	return e
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

var parseLine = regexp.MustCompile(`line ([0-9]+)`)

func syntaxError(err error) error {
	e := &ValidationError{Message: "语法错误"}
	if m := parseLine.FindStringSubmatch(err.Error()); len(m) > 1 {
		e.Line, _ = strconv.Atoi(m[1])
	}
	return e
}

func decode(raw []byte) (*yaml.Node, error) {
	if !utf8.Valid(raw) {
		return nil, invalid(nil, "", "需要 UTF-8 编码")
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	var doc, extra yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, invalid(nil, "", "配置不能为空")
		}
		return nil, syntaxError(err)
	}
	if err := dec.Decode(&extra); err == nil {
		return nil, invalid(&extra, "", "仅支持一份 YAML 文档")
	} else if !errors.Is(err, io.EOF) {
		return nil, syntaxError(err)
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, invalid(root, "", "根节点必须是映射")
	}
	return root, nil
}

// Parse validates static references and structure without fetching providers,
// probing ports or invoking the core. Version identifies exact file contents.
func Parse(raw []byte) (*Document, error) {
	root, err := decode(raw)
	if err != nil {
		return nil, err
	}
	// Materialize YAML merge keys only for indexing. Editing uses source.
	b := expansion{active: make(map[*yaml.Node]bool), budget: 100000 + len(raw)}
	tree, err := b.expand(root, 0)
	if err != nil {
		return nil, err
	}
	d := &Document{Raw: bytes.Clone(raw), Version: digest(raw), source: root, fields: make(map[string]field)}
	d.index(tree, tree, "", "", make(map[string]string))
	if err := d.validate(); err != nil {
		return nil, err
	}
	d.analyze()
	return d, nil
}

func (d *Document) node(path string) *yaml.Node { return d.fields[path].value }

func (d *Document) index(key, n *yaml.Node, path, id string, seen map[string]string) {
	if n.Kind == yaml.ScalarNode {
		id += "=" + strconv.Quote(n.Value)
	}
	loc := Location{Path: path, Version: d.Version, Line: key.Line, Column: key.Column, Identity: digest([]byte(id))}
	if p, ok := seen[loc.Identity]; ok {
		prev := d.fields[p]
		prev.Ambiguous = true
		d.fields[p] = prev
		loc.Ambiguous = true
	}
	seen[loc.Identity] = path
	d.fields[path] = field{loc, n}
	switch n.Kind {
	case yaml.MappingNode:
		for i := 0; i < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			d.index(k, v, child(path, k.Value), child(id, k.Value), seen)
		}
	case yaml.SequenceNode:
		for i, v := range n.Content {
			// Named objects and scalar items are stable across reorderings.
			name := value(lookup(v, "name"))
			identity := id + "[" + strconv.Quote(name) + "]"
			d.index(v, v, item(path, i), identity, seen)
		}
	}
}

func child(path, key string) string {
	if key == "" || strings.ContainsAny(key, ".[]\"\\") {
		return path + "[" + strconv.Quote(key) + "]"
	}
	if path == "" {
		return key
	}
	return path + "." + key
}

func item(path string, i int) string { return path + "[" + strconv.Itoa(i) + "]" }

func lookup(n *yaml.Node, key string) *yaml.Node {
	if n != nil && n.Kind == yaml.MappingNode {
		for i := 0; i < len(n.Content); i += 2 {
			if n.Content[i].Value == key {
				return n.Content[i+1]
			}
		}
	}
	return nil
}

func value(n *yaml.Node) string {
	if n == nil || n.Tag == "!!null" {
		return ""
	}
	return n.Value
}

type expansion struct {
	active map[*yaml.Node]bool
	budget int
}

func (b *expansion) expand(n *yaml.Node, depth int) (*yaml.Node, error) {
	if b.active[n] {
		return nil, invalid(n, "", "存在 YAML 别名循环")
	}
	b.budget--
	if depth > 256 || b.budget < 0 {
		return nil, invalid(n, "", "嵌套或别名展开过多")
	}
	if n.Kind == yaml.ScalarNode {
		return n, nil
	}
	b.active[n] = true
	defer delete(b.active, n)
	if n.Kind == yaml.AliasNode {
		target, err := b.expand(n.Alias, depth+1)
		if err != nil {
			return nil, err
		}
		copyNode := *target
		copyNode.Line, copyNode.Column = n.Line, n.Column
		return &copyNode, nil
	}
	out := *n
	out.Content = make([]*yaml.Node, 0, len(n.Content))
	if n.Kind == yaml.SequenceNode {
		for _, v := range n.Content {
			v, err := b.expand(v, depth+1)
			if err != nil {
				return nil, err
			}
			out.Content = append(out.Content, v)
		}
		return &out, nil
	}
	seen := make(map[string]bool)
	var merged []*yaml.Node
	for i := 0; i < len(n.Content); i += 2 {
		k := n.Content[i]
		if k.Kind != yaml.ScalarNode {
			return nil, invalid(k, "", "需要标量键")
		}
		if seen[k.Value] {
			return nil, invalid(k, "", "映射键重复")
		}
		seen[k.Value] = true
		v, err := b.expand(n.Content[i+1], depth+1)
		if err != nil {
			return nil, err
		}
		if k.Tag == "!!merge" {
			if v.Kind == yaml.SequenceNode {
				merged = v.Content
			} else {
				merged = []*yaml.Node{v}
			}
			continue
		}
		out.Content = append(out.Content, k, v)
	}
	for _, m := range merged {
		if m.Kind != yaml.MappingNode {
			return nil, invalid(m, "", "合并源必须是映射")
		}
		for i := 0; i < len(m.Content); i += 2 {
			k := m.Content[i]
			if !seen[k.Value] {
				out.Content = append(out.Content, k, m.Content[i+1])
				seen[k.Value] = true
			}
		}
	}
	return &out, nil
}
