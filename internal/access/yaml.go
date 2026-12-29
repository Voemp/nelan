package access

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Draft belongs to the caller's normal review/apply workflow. References
// describes the input, including any references that need manual attention.
type Draft struct {
	YAML               []byte
	Changed            bool
	Forwarded, Blocked int
	References         []Reference
}

// Reference contains a zero-based YAML path and a one-based source line.
// It deliberately omits the value: a surrounding node may contain secrets.
type Reference struct {
	Path string
	Line int
	Kind string
}

type reference struct {
	Reference
	node *yaml.Node
}

var (
	errDocument = errors.New("安全接入需要一份有效的 Mihomo YAML 映射")
	errProxy    = errors.New("安全接入出口重名或已被改写，请检查 NELAN-ACCESS")
)

type document struct {
	doc, root      *yaml.Node
	rules, proxies *yaml.Node
	proxy          *yaml.Node
	port           int
	policy         policy
	managed        map[*yaml.Node]bool
	foreign        []reference
	refs           []Reference
	moved          bool
}

func field(n *yaml.Node, name string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i < len(n.Content); i += 2 {
		if n.Content[i].Value == name {
			return n.Content[i+1]
		}
	}
	return nil
}

func scalar(value string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
}

func decode(raw []byte) (*yaml.Node, error) {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	doc := new(yaml.Node)
	err := dec.Decode(doc)
	if errors.Is(err, io.EOF) {
		doc.Kind = yaml.DocumentNode
		doc.Content = []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}
		return doc, nil
	}
	if err != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode || dec.Decode(new(yaml.Node)) != io.EOF {
		return nil, errDocument
	}
	return doc, nil
}

// Inspect decoded values so aliases or escaped scalar text cannot hide a
// reference. Plain configurations are not subject to the editor's restrictions
// on anchors, merges or complex keys. Their validation belongs to the core.
func mentionsAccess(n *yaml.Node) bool {
	if strings.HasPrefix(n.LineComment, "# nelan-access/") ||
		(n.Kind == yaml.ScalarNode && strings.Contains(n.Value, ProxyName)) {
		return true
	}
	return slices.ContainsFunc(n.Content, mentionsAccess)
}

func readDocument(raw []byte) (*document, error) {
	doc, err := decode(raw)
	if err != nil {
		return nil, err
	}
	root := doc.Content[0]
	d := &document{doc: doc, root: root, proxies: field(root, "proxies"), rules: field(root, "rules"), managed: make(map[*yaml.Node]bool)}
	if !mentionsAccess(root) {
		return d, nil
	}
	refs, err := scanReferences(root)
	if err != nil {
		return nil, err
	}
	for _, ref := range refs {
		d.refs = append(d.refs, ref.Reference)
	}
	if d.proxies != nil {
		for _, node := range d.proxies.Content {
			name := field(node, "name")
			if name == nil || name.Value != ProxyName {
				continue
			}
			if d.proxy != nil || node.LineComment != marker && name.LineComment != marker {
				return d, errProxy
			}
			port, err := proxyPort(node)
			if err != nil {
				return d, err
			}
			d.port, d.proxy = port, node
			d.managed[name] = true
		}
	}
	if d.rules != nil {
		seen := make(map[condition]bool)
		for i, node := range d.rules.Content {
			if !strings.HasPrefix(node.LineComment, "# nelan-access/") {
				continue
			}
			r, err := parseRule(node.Value, node.LineComment)
			if err != nil || seen[r.match] || node.Kind != yaml.ScalarNode || node.Anchor != "" {
				return d, fmt.Errorf("第 %d 行：%w", node.Line, ErrStale)
			}
			if i != len(d.policy) {
				d.moved = true
			}
			seen[r.match], d.managed[node] = true, true
			d.policy = append(d.policy, r)
		}
	}
	for _, ref := range refs {
		if !d.managed[ref.node] {
			d.foreign = append(d.foreign, ref)
		}
	}
	return d, nil
}

func proxyPort(node *yaml.Node) (int, error) {
	if node.Anchor != "" || len(node.Content) != 10 {
		return 0, errProxy
	}
	for key, want := range map[string]string{"name": ProxyName, "type": "socks5", "server": "127.0.0.1", "udp": "false"} {
		n := field(node, key)
		if n == nil || n.Kind != yaml.ScalarNode || n.Value != want || n.Anchor != "" {
			return 0, errProxy
		}
	}
	n := field(node, "port")
	if n == nil || n.Kind != yaml.ScalarNode || n.ShortTag() != "!!int" || n.Anchor != "" {
		return 0, errProxy
	}
	port, err := strconv.Atoi(n.Value)
	if err != nil || port < 1 || port > 65535 || strconv.Itoa(port) != n.Value {
		return 0, errProxy
	}
	return port, nil
}

func (d *document) editable() error {
	if field(d.root, "<<") != nil {
		return errors.New("安全接入不自动合并顶层 YAML 继承，请展开后审阅")
	}
	for _, seq := range []*yaml.Node{d.rules, d.proxies} {
		if seq != nil && (seq.Kind != yaml.SequenceNode || seq.Anchor != "") {
			return errors.New("安全接入要求 rules 和 proxies 是不含锚点的列表")
		}
	}
	if mode := field(d.root, "mode"); mode != nil && (mode.Kind != yaml.ScalarNode || mode.Anchor != "") {
		return errors.New("请直接设置 Mihomo 的 mode 字段")
	}
	if listeners := field(d.root, "listeners"); listeners != nil {
		if listeners.Kind != yaml.SequenceNode {
			return errors.New("请先展开独立入口列表，再检查安全接入规则")
		}
		for _, listener := range listeners.Content {
			if listener.Kind != yaml.MappingNode || field(listener, "<<") != nil {
				return fmt.Errorf("请在第 %d 行展开独立入口，确认它使用主规则", listener.Line)
			}
			for _, key := range []string{"proxy", "rule"} {
				if v := field(listener, key); v != nil && v.Value != "" {
					return fmt.Errorf("第 %d 行的独立入口绕过主规则，无法保证安全接入阻断", v.Line)
				}
			}
		}
	}
	return nil
}

func (d *document) check() error {
	if len(d.foreign) > 0 {
		return d.foreign[0].problem()
	}
	if d.port == 0 && len(d.policy) == 0 {
		return nil
	}
	if err := d.editable(); err != nil {
		return err
	}
	if mode := field(d.root, "mode"); mode != nil && !strings.EqualFold(mode.Value, "rule") {
		return errors.New("安全接入和卸载后的阻断规则需要 Mihomo 规则模式")
	}
	forward, _ := d.policy.counts()
	if (forward != 0) != (d.port != 0) || d.moved {
		return ErrStale
	}
	if forward != 0 {
		return d.isolateGroups(true, false)
	}
	return nil
}

func (d *document) sequence(name string) *yaml.Node {
	list := field(d.root, name)
	if list == nil {
		list = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		d.root.Content = append(d.root.Content, scalar(name), list)
	}
	list.Style = 0
	return list
}

func makeProxy(port int) *yaml.Node {
	return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Style: yaml.FlowStyle, LineComment: marker,
		Content: []*yaml.Node{
			scalar("name"), scalar(ProxyName),
			scalar("type"), scalar("socks5"),
			scalar("server"), scalar("127.0.0.1"),
			scalar("port"), {Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.Itoa(port)},
			scalar("udp"), {Kind: yaml.ScalarNode, Tag: "!!bool", Value: "false"},
		}}
}

func (d *document) render(raw []byte, p policy, port int, uninstall bool) (Draft, error) {
	draft := Draft{References: d.refs}
	draft.Forwarded, draft.Blocked = p.counts()
	if draft.Forwarded == 0 {
		port = 0
	}
	if port == d.port && slices.Equal(p, d.policy) && d.check() == nil {
		draft.YAML = bytes.Clone(raw)
		return draft, nil
	}
	if err := d.editable(); err != nil {
		return draft, err
	}
	minimal := d.splice(raw, p, port)
	for _, ref := range d.foreign {
		if !uninstall || !ref.block() {
			return draft, ref.problem()
		}
	}
	if d.port != 0 || port != 0 {
		if err := d.isolateGroups(port != 0, true); err != nil {
			return draft, err
		}
	}
	if len(p) != 0 {
		if mode := field(d.root, "mode"); mode != nil && !strings.EqualFold(mode.Value, "rule") {
			mode.Tag, mode.Value = "!!str", "rule"
		}
	}
	d.root.Style = 0
	if d.proxy != nil || port > 0 {
		seq := d.sequence("proxies")
		if d.proxy != nil {
			i := slices.Index(seq.Content, d.proxy)
			if port > 0 {
				seq.Content[i] = makeProxy(port)
			} else {
				seq.Content = slices.Delete(seq.Content, i, i+1)
			}
		} else {
			seq.Content = append(seq.Content, makeProxy(port))
		}
	}
	if len(d.policy) != 0 || len(p) != 0 {
		seq := d.sequence("rules")
		items := make([]*yaml.Node, 0, len(p)+len(seq.Content))
		for _, r := range p {
			node := scalar(r.value())
			node.LineComment = r.comment()
			node.Style = yaml.SingleQuotedStyle
			items = append(items, node)
		}
		for _, node := range seq.Content {
			if !d.managed[node] {
				items = append(items, node)
			}
		}
		seq.Content = items
	}
	if minimal != nil {
		written, err := readDocument(minimal)
		if err == nil && sameContent(d.root, written.root) && written.check() == nil &&
			written.port == port && slices.Equal(written.policy, p) {
			draft.YAML = minimal
			draft.Changed = !bytes.Equal(raw, minimal)
			return draft, nil
		}
	}
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if enc.Encode(d.doc) != nil || enc.Close() != nil {
		return draft, errDocument
	}
	written, err := readDocument(out.Bytes())
	if err != nil {
		return draft, err
	}
	if err := written.check(); err != nil {
		return draft, err
	}
	if written.port != port || !slices.Equal(written.policy, p) || !sameContent(d.root, written.root) {
		return draft, ErrStale
	}
	draft.YAML = out.Bytes()
	draft.Changed = !bytes.Equal(raw, draft.YAML)
	return draft, nil
}
