// Package configsync compares upstream YAML and produces review candidates.
// It never reads or writes the active configuration or starts a background sync.
package configsync

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// MaxBytes bounds both the wire payload (before encryption) and the local draft.
const MaxBytes = 4 << 20

func parse(raw []byte) (*yaml.Node, error) {
	if len(raw) == 0 || len(raw) > MaxBytes || !utf8.Valid(raw) {
		return nil, errors.New("需要非空 UTF-8 YAML，最大 4 MiB")
	}
	var doc, extra yaml.Node
	d := yaml.NewDecoder(bytes.NewReader(raw))
	if err := d.Decode(&doc); err != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		// Decoder errors may contain a line from a subscription or a password.
		return nil, errors.New("YAML 无效，配置顶层应为映射")
	}
	if d.Decode(&extra) != io.EOF {
		return nil, errors.New("仅支持一份完整 YAML 文档")
	}
	budget := 200000
	if err := checkNode(doc.Content[0], 0, &budget); err != nil {
		return nil, err
	}
	for _, name := range []string{"rules", "proxy-groups", "proxies", "listeners"} {
		if n := field(doc.Content[0], name); n != nil && n.Kind != yaml.SequenceNode {
			return nil, fmt.Errorf("第 %d 行 %s 应为列表", n.Line, name)
		}
	}
	for _, name := range []string{"proxy-providers", "rule-providers", "sub-rules", "dns", "tun"} {
		if n := field(doc.Content[0], name); n != nil && n.Kind != yaml.MappingNode {
			return nil, fmt.Errorf("第 %d 行 %s 应为映射", n.Line, name)
		}
	}
	return doc.Content[0], nil
}

func checkNode(n *yaml.Node, depth int, budget *int) error {
	*budget--
	if *budget < 0 || depth > 80 {
		return errors.New("配置层级或条目过多，无法安全比较")
	}
	if n.Kind == yaml.AliasNode || n.Anchor != "" || n.ShortTag() == "!!merge" {
		return fmt.Errorf("第 %d 行包含锚点或合并引用，请先手动展开", n.Line)
	}
	if n.Kind == yaml.MappingNode {
		seen := make(map[string]bool, len(n.Content)/2)
		for i := 0; i < len(n.Content); i += 2 {
			k := n.Content[i]
			if k.Kind != yaml.ScalarNode || k.ShortTag() != "!!str" || k.Value == "" || seen[k.Value] {
				return fmt.Errorf("第 %d 行键名无效或重复，请先核对", k.Line)
			}
			if privateField(k.Value) {
				return fmt.Errorf("第 %d 行包含本机授权、设备身份或会话字段，不能同步", k.Line)
			}
			seen[k.Value] = true
		}
	}
	for _, child := range n.Content {
		if err := checkNode(child, depth+1, budget); err != nil {
			return err
		}
	}
	return nil
}

// Application credentials must never become part of the core's configuration.
// Core fields such as secret, password, uuid and provider URLs are valid YAML
// data and must stay intact, including in unencrypted backups.
var fieldSeparators = strings.NewReplacer("-", "", "_", "", ".", "")

func privateField(name string) bool {
	switch strings.ToLower(fieldSeparators.Replace(name)) {
	case "githubtoken", "githubpat", "githubcredentials", "githubaccesstoken", "githubauthorization", "githubauthtoken",
		"deviceidentity", "deviceprivatekey", "deviceauth", "tailscaleidentity", "tailscaleauthkey",
		"pluginsession", "pluginsessions", "localgrant", "localgrants", "localauthorization", "localauth",
		"nelanauth", "nelansecrets", "nelansync", "backupkey":
		return true
	}
	return false
}

func field(n *yaml.Node, name string) *yaml.Node {
	if n != nil && n.Kind == yaml.MappingNode {
		for i := 0; i < len(n.Content); i += 2 {
			if n.Content[i].Value == name {
				return n.Content[i+1]
			}
		}
	}
	return nil
}

func value(n *yaml.Node, name string) string {
	if v := field(n, name); v != nil && v.Kind == yaml.ScalarNode {
		return v.Value
	}
	return ""
}

func payloadFor(raw []byte, module string, replacing bool) ([]byte, error) {
	root, err := parse(raw)
	if err != nil || module == "" {
		return raw, err
	}
	name, group, one := strings.Cut(module, "/")
	v := field(root, name)
	if v == nil || one && (name != "proxy-groups" || group == "") {
		return nil, errors.New("文件中没有指定模块，请核对上传范围或另选文件")
	}
	if replacing && (len(root.Content) != 2 || one && len(v.Content) != 1) {
		return nil, errors.New("远端文件还包含其他模块或策略组，请为分段备份选择独立文件")
	}
	if one {
		var selected []*yaml.Node
		for _, item := range v.Content {
			if value(item, "name") == group {
				selected = append(selected, item)
			}
		}
		if len(selected) != 1 {
			return nil, errors.New("指定策略组缺失或重名，无法单独上传")
		}
		v = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: selected}
	}
	k := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: name}
	return encode(&yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{k, v}})
}

func encode(n *yaml.Node) ([]byte, error) {
	var buf bytes.Buffer
	e := yaml.NewEncoder(&buf)
	e.SetIndent(2)
	if err := e.Encode(n); err != nil || e.Close() != nil {
		return nil, errors.New("YAML 编码失败，请手动核对格式")
	}
	return buf.Bytes(), nil
}
