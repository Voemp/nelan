package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"nelan/internal/assist"
	"nelan/internal/traffic"
	"nelan/internal/ui/assistview"
)

func assertCleanUI(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if len(tt.Untracked())+len(tt.StaticEffects())+len(tt.OwnedWrites()) != 0 {
		t.Errorf("unexpected reactive graph reads %v, effects %v, writes %v", tt.Untracked(), tt.StaticEffects(), tt.OwnedWrites())
	}
}

// Build and talk to the actual executable, with a real local bridge and
// isolated synthetic evidence. No desktop config, credentials or live peers.
func TestStdioDesktopLifecycle(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	binary := filepath.Join(t.TempDir(), "nelan-mcp.exe")
	build := exec.CommandContext(ctx, "go", "build", "-o", binary, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	root, err := os.MkdirTemp("", "nc-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Remove(root); err != nil {
			t.Error(err)
		}
	}()
	for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(key, root)
	}
	cfg := filepath.Join(root, "isolated")
	if err := os.Mkdir(cfg, 0700); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(cfg)
	t.Setenv("NELAN_CONFIG_DIR", cfg)
	t.Setenv(assist.SessionEnv, "")
	yes, no := true, false
	selection := assist.Selection{
		Status:       &assist.NetworkStatus{Role: "local", Scope: "off", Kernel: "running", ConfigVersion: "private-version"},
		Connection:   &traffic.Record{ID: "private-id", Host: "private.test", Version: "private-version", App: "private.exe", Rule: "Domain", Payload: "private.test", State: traffic.Failed, Reason: "timeout"},
		Field:        &assist.Field{Name: "mode", Value: "rule"},
		Change:       &assist.Change{BaseVersion: "private-version", Field: "rules", From: 2, To: 1},
		Verification: &assist.Verification{ConfigVersion: "private-next", RuleMatched: &yes, Reachable: &no},
	}
	names := []string{"get_network_status", "inspect_connection", "explain_route", "explain_field", "diagnose_connection", "preview_config_change", "verify_change"}
	var desktop assist.Controller
	defer desktop.Revoke()
	tt := ui.NewTester(func() {
		assistview.Page(&desktop, func() assist.Selection { return selection })
	}, 900, 620)
	defer tt.Close()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Advance(250 * time.Millisecond)
	}
	click("预览所选证据")
	for _, item := range assist.Prepare(selection).Sections() {
		click(item.Title)
		click("共享" + item.Title)
	}
	if desktop.Credential() != "" {
		t.Fatal("preview gave access before confirmation")
	}
	click("确认授权 15 分钟")
	shared := desktop.State().Shared
	if len(shared) != 7 {
		t.Fatal("incomplete grant")
	}
	// Simulate the host's private input without touching the system clipboard.
	key := desktop.Credential()
	cmd := exec.CommandContext(ctx, binary)
	cmd.Dir = cfg
	cmd.Env = append(os.Environ(), assist.SessionEnv+"="+key)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		in.Close()
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
		if stderr.Len() != 0 {
			t.Error("unexpected stderr")
		}
	}()
	lines := bufio.NewReader(out)
	run := func(id int, method, params string) json.RawMessage {
		t.Helper()
		if _, err := fmt.Fprintf(in, `{"jsonrpc":"2.0","id":%d,"method":%q,"params":%s}`+"\n", id, method, params); err != nil {
			t.Fatal(err)
		}
		line, err := lines.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		var msg struct {
			JSONRPC string
			ID      int
			Result  json.RawMessage
		}
		if json.Unmarshal([]byte(line), &msg) != nil || msg.JSONRPC != "2.0" || msg.ID != id || msg.Result == nil ||
			strings.Contains(line, key) || strings.Contains(line, "private") {
			t.Fatalf("invalid or non-redacted reply #%d", id)
		}
		return msg.Result
	}
	init := run(1, "initialize", `{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"1.0"}}`)
	if !bytes.Contains(init, []byte("nelan-mcp")) {
		t.Fatal("not initialized")
	}
	if _, err := io.WriteString(in, `{"jsonrpc":"2.0","method":"notifications/initialized"}`+"\n"); err != nil {
		t.Fatal(err)
	}
	var list struct{ Tools []struct{ Name string } }
	if json.Unmarshal(run(2, "tools/list", "{}"), &list) != nil || len(list.Tools) != 7 {
		t.Fatal("missing tools")
	}
	for i, section := range shared {
		if section.Name != names[i] || section.Name != list.Tools[i].Name {
			t.Fatal("catalog mismatch")
		}
		var reply struct {
			IsError           bool
			StructuredContent json.RawMessage
			Content           []struct{ Type, Text string }
		}
		raw := run(i+3, "tools/call", fmt.Sprintf(`{"name":%q,"arguments":{}}`, section.Name))
		if json.Unmarshal(raw, &reply) != nil || reply.IsError || len(reply.Content) != 1 || reply.Content[0].Type != "text" ||
			reply.Content[0].Text != section.JSON || string(reply.StructuredContent) != section.JSON {
			t.Fatalf("%s did not return the exact preview", section.Name)
		}
	}
	tt.Advance(time.Second)
	click("调用记录")
	if len(desktop.State().Calls) != 7 || !tt.HasText("verify_change") || !tt.HasText("已读取") {
		t.Fatal("missing audit")
	}
	click("撤销授权")
	rejected := run(10, "tools/call", `{"name":"get_network_status"}`)
	if !bytes.Contains(rejected, []byte(`"isError":true`)) || bytes.Contains(rejected, []byte("structuredContent")) {
		t.Fatal("same process kept access after revocation")
	}
	if files, err := os.ReadDir(cfg); err != nil || len(files) != 0 {
		t.Fatal("command touched config", err)
	}
	assertCleanUI(t, tt)
}
