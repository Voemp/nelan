package assist

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Exercise each documented tool sequence against the actual stdio service,
// using only the corresponding scopes. No external model or host is needed.
func TestSkillExamplesUseOnlyReviewedTools(t *testing.T) {
	plans := map[string][]string{
		"nelan-explain-route":       {InspectConnection, ExplainRoute, GetNetworkStatus},
		"nelan-diagnose-connection": {InspectConnection, GetNetworkStatus, DiagnoseConnection, VerifyChange},
		"nelan-review-change":       {GetNetworkStatus, PreviewConfigChange, ExplainField, VerifyChange},
	}
	covered := map[string]bool{}
	for name, scopes := range plans {
		t.Run(name, func(t *testing.T) {
			controller := isolated(t)
			p := Prepare(selected())
			raw, err := os.ReadFile(filepath.Join("..", "..", "skills", name, "SKILL.md"))
			if err != nil {
				t.Fatal(err)
			}
			text := strings.ReplaceAll(string(raw), "\r\n", "\n")
			if !strings.HasPrefix(text, "---\nname: "+name+"\ndescription: ") {
				t.Fatal("invalid skill identity")
			}
			_, fence, ok := strings.Cut(text, "```jsonl\n")
			if !ok {
				t.Fatal("no tool examples")
			}
			sample, _, ok := strings.Cut(fence, "\n```")
			if !ok {
				t.Fatal("unclosed tool example")
			}
			steps := []string{}
			messages := []string{initRPC, readyRPC}
			for i, line := range strings.Split(sample, "\n") {
				var params struct{ Name string }
				if json.Unmarshal([]byte(line), &params) != nil {
					t.Fatal("invalid tool params", line)
				}
				steps = append(steps, params.Name)
				messages = append(messages, fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":%s}`, i+1, line))
			}
			if !slices.Equal(steps, scopes) {
				t.Fatalf("expected %v, got %v", scopes, steps)
			}
			if err := controller.Authorize(p, scopes); err != nil {
				t.Fatal(err)
			}
			key := controller.Credential()
			for i, msg := range rpc(t, key, messages...)[1:] {
				result := msg["result"].(object)
				if result["isError"] != false || result["content"].([]any)[0].(object)["text"] != p.results[steps[i]] {
					t.Fatalf("%s did not use the reviewed snapshot", steps[i])
				}
				covered[steps[i]] = true
			}
			if len(controller.State().Calls) != len(steps) {
				t.Fatal("missing audit")
			}
			controller.Revoke()
			for _, msg := range rpc(t, key, messages...)[1:] {
				if result := msg["result"].(object); result["isError"] != true || result["structuredContent"] != nil {
					t.Fatal("revoked skill still read evidence")
				}
			}
		})
	}
	if len(covered) != len(catalog) {
		t.Fatal("missing skill coverage", covered)
	}
}
