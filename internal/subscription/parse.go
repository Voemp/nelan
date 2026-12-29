package subscription

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

const (
	FullConfig = "完整 YAML"
	NodeList   = "节点列表"
	URIList    = "节点链接"
)

type feed struct {
	kind   string
	raw    []byte
	nodes  []*yaml.Node
	noList bool
}

func parse(raw []byte) (feed, error) {
	if len(raw) > maxInput {
		return feed{}, errors.New("单个订阅不能超过 4 MiB")
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf")))
	if len(trimmed) == 0 || !utf8.Valid(trimmed) {
		return feed{}, errors.New("订阅为空或不是 UTF-8 文本")
	}
	plain := string(trimmed)
	if isURIList(plain) {
		return parseURIs(plain)
	}
	if !strings.ContainsAny(plain, ":{}[]") {
		decoded, ok := unbase64(strings.Join(strings.Fields(plain), ""))
		if ok && isURIList(decoded) {
			return parseURIs(decoded)
		}
	}
	root, err := document(raw)
	if err != nil {
		return feed{}, err
	}
	out := feed{kind: NodeList, raw: raw}
	list := root
	if root.Kind == yaml.MappingNode {
		list = value(root, "proxies")
		// Provider metadata alone never turns a node collection into a
		// complete runtime configuration.
		for i := 0; i < len(root.Content); i += 2 {
			switch root.Content[i].Value {
			case "proxies", "subscription-userinfo", "metadata", "script", "name", "update-time":
				continue
			default:
				// Preserve unknown top-level settings during first import.
				out.kind = FullConfig
			}
		}
		if list == nil && (value(root, "proxy-providers") != nil || value(root, "rules") != nil || value(root, "proxy-groups") != nil) {
			out.noList = true
			return out, nil
		}
	}
	if list == nil || list.Kind != yaml.SequenceNode {
		return feed{}, errors.New("没有找到 proxies 节点列表或可识别的节点链接")
	}
	if len(list.Content) > maxNodes {
		return feed{}, errors.New("订阅节点超过 10,000 个")
	}
	for i, n := range list.Content {
		if n.Kind != yaml.MappingNode || !validName(field(n, "name")) || !validName(field(n, "type")) {
			return feed{}, fmt.Errorf("第 %d 个节点缺少有效的 name 或 type", i+1)
		}
		out.nodes = append(out.nodes, n)
	}
	return out, nil
}

func document(raw []byte) (*yaml.Node, error) {
	if len(raw) > 16<<20 || !utf8.Valid(raw) {
		return nil, errors.New("YAML 过长或编码无效")
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	var doc, extra yaml.Node
	if dec.Decode(&doc) != nil || len(doc.Content) != 1 {
		return nil, errors.New("YAML 格式无效，请检查缩进或订阅内容")
	}
	if dec.Decode(&extra) != io.EOF {
		return nil, errors.New("只支持一份 YAML 文档")
	}
	count := 0
	var check func(*yaml.Node, int) error
	check = func(n *yaml.Node, depth int) error {
		count++
		if depth > 64 || count > 400000 {
			return errors.New("YAML 层级或字段数量过多")
		}
		if n.Kind == yaml.MappingNode {
			seen := make(map[string]bool, len(n.Content)/2)
			for i := 0; i < len(n.Content); i += 2 {
				key := n.Content[i]
				if key.Kind != yaml.ScalarNode || seen[key.Value] {
					return fmt.Errorf("第 %d 行有重复或复杂的 YAML 键", key.Line)
				}
				seen[key.Value] = true
			}
		}
		for _, child := range n.Content {
			if err := check(child, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	root := doc.Content[0]
	if err := check(root, 0); err != nil {
		return nil, err
	}
	return root, nil
}

func validName(s string) bool {
	return len(s) > 0 && len(s) <= maxName && strings.TrimSpace(s) != "" && utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}

func value(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

func field(n *yaml.Node, key string) string {
	if v := value(n, key); v != nil && v.Kind == yaml.ScalarNode && v.Tag != "!!null" {
		return v.Value
	}
	return ""
}

func str(s string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s} }
func mapping() *yaml.Node     { return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"} }
func sequence() *yaml.Node    { return &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"} }

func put(n *yaml.Node, key string, v any) {
	var node *yaml.Node
	switch x := v.(type) {
	case string:
		node = str(x)
	case bool:
		node = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(x)}
	case int:
		node = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.Itoa(x)}
	case *yaml.Node:
		node = x
	default:
		panic("unsupported node value")
	}
	for i := 0; i < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			n.Content[i+1] = node
			return
		}
	}
	n.Content = append(n.Content, str(key), node)
}

func clone(n *yaml.Node) *yaml.Node {
	c := *n
	c.Content = make([]*yaml.Node, len(n.Content))
	for i, child := range n.Content {
		c.Content[i] = clone(child)
	}
	return &c
}

// Do not expand aliases in untrusted input. In particular a copied alias
// could bind to an unrelated anchor in a different user's document.
func anchored(n *yaml.Node) bool {
	if n.Anchor != "" || n.Kind == yaml.AliasNode || n.Tag == "!!merge" {
		return true
	}
	for _, child := range n.Content {
		if anchored(child) {
			return true
		}
	}
	return false
}

func digest(raw []byte) string {
	d := sha256.Sum256(raw)
	return hex.EncodeToString(d[:])
}

// fingerprint excludes formatting and comments, without decoding or
// following aliases. Sequence order is always significant. Body comparison
// for deduplication and remote identity ignores mapping order. Local edits
// still include it so a manually reordered node receives protection.
func fingerprint(n *yaml.Node, omitName bool) string {
	h := sha256.New()
	writeNode(h, n, omitName, omitName)
	return hex.EncodeToString(h.Sum(nil))
}

func writeNode(h hash.Hash, n *yaml.Node, omitName, canonical bool) {
	fmt.Fprintf(h, "(%d:%q:%q", n.Kind, n.Tag, n.Value)
	if canonical && n.Kind == yaml.MappingNode {
		keys := make([]int, 0, len(n.Content)/2)
		for i := 0; i < len(n.Content); i += 2 {
			if omitName && n.Content[i].Value == "name" {
				continue
			}
			keys = append(keys, i)
		}
		slices.SortFunc(keys, func(a, b int) int { return strings.Compare(n.Content[a].Value, n.Content[b].Value) })
		for _, i := range keys {
			writeNode(h, n.Content[i], false, true)
			writeNode(h, n.Content[i+1], false, true)
		}
	} else {
		for _, child := range n.Content {
			writeNode(h, child, false, canonical)
		}
	}
	h.Write([]byte(")"))
}

func unbase64(s string) (string, bool) {
	s = strings.TrimRight(s, "=")
	enc := base64.RawStdEncoding
	if strings.ContainsAny(s, "-_") {
		enc = base64.RawURLEncoding
	}
	b, err := enc.DecodeString(s)
	if err != nil || !utf8.Valid(b) {
		return "", false
	}
	return string(b), true
}
