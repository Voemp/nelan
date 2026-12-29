package configsync

import (
	"bytes"
	"errors"
	"strings"

	"gopkg.in/yaml.v3"
)

// Re-encode only changed top-level sections when their boundaries are known.
// A full node encode is the fallback for flow documents or structural edits.
// In both cases reparse before returning so a textual splice can never change
// a different key, drop a scalar, or produce an ill-formed candidate.
func render(raw []byte, original, edited *yaml.Node) ([]byte, error) {
	if same(original, edited) {
		return bytes.Clone(raw), nil
	}
	if out, ok := splice(raw, original, edited); ok {
		if checked, err := parse(out); err == nil && same(checked, edited) {
			return out, nil
		}
	}
	out, err := encode(edited)
	if err != nil {
		return nil, err
	}
	if bytes.Contains(raw, []byte("\r\n")) {
		out = bytes.ReplaceAll(out, []byte("\n"), []byte("\r\n"))
	}
	if checked, err := parse(out); err != nil || !same(checked, edited) {
		return nil, errors.New("无法无损生成所选 YAML，请手动核对")
	}
	return out, nil
}

func splice(raw []byte, a, b *yaml.Node) ([]byte, bool) {
	if a.Style&yaml.FlowStyle != 0 || len(a.Content) != len(b.Content) {
		return nil, false
	}
	lines := bytes.SplitAfter(raw, []byte("\n"))
	var out bytes.Buffer
	at := 0
	for i := 0; i < len(a.Content); i += 2 {
		key := a.Content[i]
		if key.Value != b.Content[i].Value || key.Column != 1 {
			return nil, false
		}
		if same(a.Content[i+1], b.Content[i+1]) {
			continue
		}
		from, to := key.Line-1, len(lines)
		if i+2 < len(a.Content) {
			next := a.Content[i+2]
			to = next.Line - 1
			if next.HeadComment != "" {
				to -= strings.Count(next.HeadComment, "\n") + 1
			}
		}
		if from < at || to <= from || to > len(lines) {
			return nil, false
		}
		for _, line := range lines[at:from] {
			out.Write(line)
		}
		k := *key
		k.HeadComment = ""
		chunk, err := encode(&yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{&k, b.Content[i+1]}})
		if err != nil {
			return nil, false
		}
		if bytes.Contains(lines[from], []byte("\r\n")) {
			chunk = bytes.ReplaceAll(chunk, []byte("\n"), []byte("\r\n"))
		}
		out.Write(chunk)
		at = to
	}
	for _, line := range lines[at:] {
		out.Write(line)
	}
	return out.Bytes(), true
}
