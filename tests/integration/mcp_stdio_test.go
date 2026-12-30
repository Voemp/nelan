package integration_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"nelan/internal/assist"
	"nelan/internal/profile"
	"nelan/internal/traffic"
	"nelan/internal/ui/assistview"
)

// A host must restart after the user changes the scope. Exercise both host
// versions with aliases from the visible review, including across tools.
func TestMCPStdioReviewedScopes(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and starts nelan-mcp")
	}
	binary := buildMCP(t)
	// Keep AF_UNIX paths short even when the test name is long on Windows.
	root, err := os.MkdirTemp("", "nm-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Remove(root); err != nil {
			t.Error("MCP left files in the temporary socket directory")
		}
	})
	for _, name := range []string{"TMPDIR", "TEMP", "TMP"} {
		t.Setenv(name, root)
	}
	for _, version := range []string{"2025-06-18", "2025-11-25"} {
		t.Run(version, func(t *testing.T) {
			testMCPGrantChange(t, binary, version)
		})
	}
}

func testMCPGrantChange(t *testing.T, binary, version string) {
	dir := t.TempDir()
	t.Setenv("NELAN_CONFIG_DIR", dir)
	selection := mcpEvidence(t, dir)
	var desktop assist.Controller
	t.Cleanup(desktop.Revoke)
	// Fit every row of these small JSON previews in the virtual list.
	tt := ui.NewTester(func() {
		assistview.Page(&desktop, func() assist.Selection { return selection })
	}, 1000, 1600)
	t.Cleanup(tt.Close)
	click := func(label string) {
		t.Helper()
		if tt.Click(label) != nil {
			t.Fatalf("cannot click %s", label)
		}
		tt.Advance(250 * time.Millisecond)
	}
	sections := assist.Prepare(selection).Sections() // catalog only, never reuse these aliases
	if len(sections) != 7 {
		t.Fatal("incomplete fixture")
	}
	start := func() mcpCall {
		t.Helper()
		return startMCP(t, binary, dir, version, desktop.Credential(), sections)
	}
	grant := func(items []assist.Section) map[string]string {
		t.Helper()
		click("预览所选证据")
		reviewed := make(map[string]string)
		for _, item := range items {
			click(item.Title)
			reviewed[item.Name] = displayedMCPJSON(t, tt)
			if !tt.HasExactText(item.Name) || strings.Contains(reviewed[item.Name], selection.Status.ConfigVersion) {
				t.Fatalf("wrong tool or unredacted version in %s preview", item.Name)
			}
			click("共享" + item.Title)
		}
		if desktop.Credential() != "" {
			t.Fatal("access granted before confirmation")
		}
		click("确认授权 15 分钟")
		shared := desktop.State().Shared
		if len(shared) != len(items) || desktop.Credential() == "" {
			t.Fatal("wrong scope after confirmation")
		}
		for _, item := range shared {
			if item.JSON != reviewed[item.Name] {
				t.Fatalf("%s changed between review and authorization", item.Name)
			}
		}
		return reviewed
	}

	partial := grant(sections[:2])
	old := start()
	old(assist.InspectConnection, nil, partial[assist.InspectConnection])
	old(assist.ExplainRoute, nil, "")
	tt.Advance(time.Second)
	click("调用记录")
	if !tt.HasExactText("已读取") || !tt.HasExactText("未授权") ||
		!tt.HasExactText(assist.InspectConnection) || !tt.HasExactText(assist.ExplainRoute) {
		t.Fatal("missing allowed or denied call in the desktop log")
	}
	click("撤销授权")
	old(assist.InspectConnection, nil, "")
	click("脱敏预览")

	full := grant(sections)
	old(assist.ExplainRoute, nil, "") // a running host cannot follow the new grant
	call := start()
	field := func(name, key string) string {
		t.Helper()
		var obj map[string]json.RawMessage
		var value string
		if json.Unmarshal([]byte(full[name]), &obj) != nil || json.Unmarshal(obj[key], &value) != nil || value == "" {
			t.Fatalf("missing %s in %s", key, name)
		}
		return value
	}
	id := field(assist.InspectConnection, "connection_id")
	base := field(assist.GetNetworkStatus, "config_version")
	if strings.Contains(partial[assist.InspectConnection], id) {
		t.Fatal("reused connection alias after reauthorization")
	}
	if change := full[assist.PreviewConfigChange]; !strings.Contains(change, `"state":"candidate"`) ||
		!strings.Contains(change, `"applied":false`) || !strings.Contains(change, `"requires_review":true`) {
		t.Fatal("the proposed change must still require approval")
	}
	if check := full[assist.VerifyChange]; !strings.Contains(check, `"rule_matched":true`) ||
		!strings.Contains(check, `"reachable":null`) {
		t.Fatal("a recorded rule match does not establish reachability")
	}
	connection := map[string]string{"connection_id": id}
	call(assist.GetNetworkStatus, nil, full[assist.GetNetworkStatus])
	call(assist.InspectConnection, connection, full[assist.InspectConnection])
	call(assist.ExplainRoute, connection, full[assist.ExplainRoute])
	call(assist.ExplainField, map[string]string{"field": field(assist.ExplainField, "field")}, full[assist.ExplainField])
	call(assist.DiagnoseConnection, connection, full[assist.DiagnoseConnection])
	call(assist.PreviewConfigChange, map[string]string{"base_version": base}, full[assist.PreviewConfigChange])
	call(assist.VerifyChange, map[string]string{"config_version": base}, full[assist.VerifyChange])
	click("撤销授权")
	call(assist.VerifyChange, nil, "")

	state := desktop.State()
	if desktop.Credential() != "" || len(state.Shared) != 0 || len(state.Calls) != 9 {
		t.Fatal("revocation retained access or changed the authenticated call count")
	}
	want := []string{assist.InspectConnection, assist.ExplainRoute}
	for _, item := range sections {
		want = append(want, item.Name)
	}
	for i, entry := range state.Calls {
		outcome := "allowed"
		if i == 1 {
			outcome = "denied"
		}
		if entry.ID != uint64(i+1) || entry.At.IsZero() || entry.Tool != want[i] || entry.Outcome != outcome {
			t.Fatalf("wrong audit entry #%d", i+1)
		}
	}
	assertCleanUI(t, tt)
}

// Read the numbered JSON rows before the user confirms the grant.
func displayedMCPJSON(t *testing.T, tt *ui.Tester) string {
	t.Helper()
	texts := tt.Texts()
	i := slices.Index(texts, "工具返回的完整脱敏内容") + 1
	var rows, compact bytes.Buffer
	for n := 1; i+1 < len(texts) && texts[i] == strconv.Itoa(n); n++ {
		rows.WriteString(texts[i+1])
		i += 2
	}
	if json.Compact(&compact, rows.Bytes()) != nil || bytes.Contains(compact.Bytes(), []byte("fixture-")) {
		t.Fatal("incomplete or unredacted desktop preview")
	}
	return compact.String()
}

func mcpEvidence(t *testing.T, dir string) assist.Selection {
	t.Helper()
	const raw = "# fixture-note\r\nmode: rule\r\nrules:\r\n  - DOMAIN,fixture-host.test,DIRECT\r\n"
	profiles := filepath.Join(dir, "mihomo")
	w, err := profile.Open(profiles)
	if err != nil {
		t.Fatal("cannot open synthetic workspace")
	}
	files := map[string]string{filepath.Join("mihomo", "config.yaml"): raw, "config.json": `{"label":"fixture-settings"}`}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	doc, err := w.Load()
	if err != nil || doc == nil || len(doc.Rules) != 1 {
		t.Fatal("cannot load synthetic profile")
	}
	rule := doc.Rules[0]
	at := time.Unix(1_000_000, 0)
	matched := true
	s := assist.Selection{
		Status: &assist.NetworkStatus{Role: "local", Scope: "off", Kernel: "running", KernelVersion: "v1.20.0", ConfigVersion: doc.Version},
		Connection: &traffic.Record{ID: "fixture-id", Device: "fixture-device", App: "fixture-app", Version: doc.Version,
			Host: rule.Payload, Rule: rule.Type, Payload: rule.Payload, Started: at, State: traffic.Failed, Reason: "timeout"},
		Route: &assist.Route{HistoricalSource: "yaml", HistoricalOrder: 1, HistoricalLine: rule.Line, CurrentVersion: doc.Version,
			Current: []assist.Rule{{Kind: rule.Type, Value: rule.Payload, Outbound: rule.Target, Order: 1, Source: "yaml", Line: rule.Line, Matched: &matched}}},
		Field:        &assist.Field{Name: "mode", Value: doc.PublicSetting("mode"), Source: "yaml", ConfigVersion: doc.Version, KernelVersion: "v1.20.0"},
		Diagnosis:    &assist.Diagnosis{Unknowns: []string{"cause"}, Next: []string{"check_scope"}},
		Change:       &assist.Change{Field: "mode", Before: doc.PublicSetting("mode"), After: "direct", BaseVersion: doc.Version},
		Verification: &assist.Verification{ConfigVersion: doc.Version, Device: "fixture-device", Target: rule.Payload, At: at.Add(time.Minute), RuleMatched: &matched},
	}
	before, err := json.Marshal(s)
	if err != nil {
		t.Fatal("cannot snapshot synthetic evidence")
	}
	t.Cleanup(func() {
		after, err := json.Marshal(s)
		if err != nil || !bytes.Equal(before, after) || string(doc.Raw) != raw {
			t.Error("sharing modified the source evidence")
		}
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != len(files) {
			t.Error("unexpected files in the configuration directory")
		}
		if entries, err := os.ReadDir(profiles); err != nil || len(entries) != 1 {
			t.Error("unexpected profile files or revisions")
		}
		for name, data := range files {
			if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != data {
				t.Errorf("sharing changed %s", name)
			}
		}
	})
	return s
}

func buildMCP(t *testing.T) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	binary := filepath.Join(t.TempDir(), "nelan-mcp.exe")
	cmd := exec.CommandContext(ctx, "go", "build", "-buildvcs=false", "-mod=readonly", "-o", binary, "./cmd/nelan-mcp")
	cmd.Dir = filepath.Join("..", "..")
	cmd.Env = []string{"CGO_ENABLED=0", "GOENV=off", "GOWORK=off", "GOPROXY=off"}
	for _, key := range []string{"PATH", "HOME", "USERPROFILE", "LOCALAPPDATA", "XDG_CACHE_HOME", "GOPATH", "GOMODCACHE", "GOCACHE", "TEMP", "TMP", "TMPDIR"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	if err := cmd.Run(); err != nil {
		t.Fatalf("build nelan-mcp: %v", err)
	}
	return binary
}

// An empty expected JSON string denotes a tool refusal.
type mcpCall func(name string, args map[string]string, want string)

// Only the fresh desktop grant and isolated test directories reach this child.
func startMCP(t *testing.T, binary, dir, version, key string, sections []assist.Section) mcpCall {
	t.Helper()
	// t.Context is canceled before cleanup. Allow a normal exit on stdin EOF.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, binary)
	cmd.Dir = dir
	root := os.TempDir()
	cmd.Env = []string{"TMPDIR=" + root, "TMP=" + root, "TEMP=" + root, "NELAN_CONFIG_DIR=" + dir, assist.SessionEnv + "=" + key}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewReader(out)
	t.Cleanup(func() {
		in.Close()
		if n, err := io.Copy(io.Discard, lines); err != nil || n != 0 {
			t.Error("unexpected MCP output on shutdown")
		}
		if err := cmd.Wait(); err != nil || stderr.Len() != 0 {
			t.Error("MCP did not exit cleanly on stdin EOF")
		}
	})
	enc := json.NewEncoder(in)
	id := 0
	request := func(method string, params, result any) {
		t.Helper()
		id++
		if enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}) != nil {
			t.Fatalf("failed to send %s", method)
		}
		line, err := lines.ReadBytes('\n')
		var reply struct {
			JSONRPC       string
			ID            int
			Result, Error json.RawMessage
		}
		if err != nil || !utf8.Valid(line) || bytes.Contains(line, []byte(key)) || bytes.Contains(line, []byte("fixture-")) ||
			json.Unmarshal(line, &reply) != nil || reply.JSONRPC != "2.0" || reply.ID != id || reply.Error != nil ||
			json.Unmarshal(reply.Result, result) != nil {
			t.Fatalf("invalid or unredacted reply to %s #%d", method, id)
		}
	}
	var init struct {
		ProtocolVersion string
		ServerInfo      struct{ Name string }
	}
	request("initialize", map[string]any{"protocolVersion": version, "capabilities": struct{}{},
		"clientInfo": map[string]string{"name": "integration", "version": "1"}}, &init)
	if init.ProtocolVersion != version || init.ServerInfo.Name != "nelan-mcp" {
		t.Fatal("unexpected MCP negotiation")
	}
	if enc.Encode(map[string]string{"jsonrpc": "2.0", "method": "notifications/initialized"}) != nil {
		t.Fatal("failed to announce initialization")
	}
	var list struct{ Tools []struct{ Name string } }
	request("tools/list", struct{}{}, &list)
	if len(list.Tools) != len(sections) {
		t.Fatal("incomplete MCP catalog")
	}
	for i, tool := range list.Tools {
		if tool.Name != sections[i].Name {
			t.Fatal("catalog differs from the desktop")
		}
	}
	return func(name string, args map[string]string, want string) {
		t.Helper()
		params := map[string]any{"name": name}
		if args != nil {
			params["arguments"] = args
		}
		var result struct {
			IsError           bool
			StructuredContent json.RawMessage
			Content           []struct{ Type, Text string }
		}
		request("tools/call", params, &result)
		if len(result.Content) != 1 || result.Content[0].Type != "text" {
			t.Fatalf("%s missing text response", name)
		}
		if want == "" {
			if !result.IsError || result.StructuredContent != nil || !strings.Contains(result.Content[0].Text, "未获授权") {
				t.Fatalf("%s did not report the missing grant", name)
			}
		} else if result.IsError || string(result.StructuredContent) != want || result.Content[0].Text != want {
			t.Fatalf("%s did not match the reviewed JSON", name)
		}
	}
}
