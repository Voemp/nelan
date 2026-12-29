package assist

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

const (
	initRPC  = `{"jsonrpc":"2.0","id":"init","method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`
	readyRPC = `{"jsonrpc":"2.0","method":"notifications/initialized"}`
	listRPC  = `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`
)

func rpc(t *testing.T, key string, messages ...string) []object {
	t.Helper()
	var out bytes.Buffer
	if err := Serve(strings.NewReader(strings.Join(messages, "\r\n")+"\r\n"), &out, key); err != nil {
		t.Fatal(err)
	}
	var replies []object
	for _, line := range bytes.Split(bytes.TrimSpace(out.Bytes()), []byte("\n")) {
		var v object
		if err := json.Unmarshal(line, &v); err != nil || v["jsonrpc"] != "2.0" {
			t.Fatalf("invalid response: %q %v", line, err)
		}
		replies = append(replies, v)
	}
	return replies
}

func TestLifecycleAndErrors(t *testing.T) {
	msg := []string{
		`{`, `[]`, `{"jsonrpc":"2.0","id":null,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":false,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		readyRPC, listRPC, initRPC, listRPC, readyRPC,
		`{"jsonrpc":"2.0","method":"notifications/cancelled"}`,
		`{"jsonrpc":"2.0","method":"tools/call","params":{"name":"get_network_status"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"ping"}`, initRPC, listRPC,
		`{"jsonrpc":"2.0","id":4,"method":"unsupported"}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/list","params":{"cursor":"bad"}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"exec"}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"get_network_status","command":"bad"}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"get_network_status"}}`,
	}
	res := rpc(t, "", msg...)
	want := []int{-32700, -32600, -32600, -32600, -32602, -32002, 0, -32002, 0, -32600, 0, -32601, -32602, -32602, -32602, 0}
	if len(res) != len(want) {
		t.Fatalf("%d replies, want %d", len(res), len(want))
	}
	for i, code := range want {
		if code == 0 {
			if res[i]["result"] == nil {
				t.Fatalf("reply %d: %v", i, res[i])
			}
		} else if err, ok := res[i]["error"].(object); !ok || err["code"] != float64(code) {
			t.Fatalf("reply %d: %v, want error %d", i, res[i], code)
		}
	}
	if res[6]["id"] != "init" || res[6]["result"].(object)["protocolVersion"] != protocolVersion ||
		res[8]["id"] != float64(3) || res[len(res)-1]["result"].(object)["isError"] != true {
		t.Fatal("missing lifecycle or default refusal")
	}
	for _, version := range []string{"2025-06-18", "future"} {
		reply := rpc(t, "", strings.Replace(initRPC, protocolVersion, version, 1))[0]["result"].(object)
		if version == "future" {
			version = protocolVersion
		}
		if reply["protocolVersion"] != version {
			t.Fatal("bad negotiation", reply)
		}
	}
}

func TestListDeclaresReadOnlyClosedSchemas(t *testing.T) {
	res := rpc(t, "", initRPC, readyRPC, listRPC)
	list := res[1]["result"].(object)["tools"].([]any)
	if len(list) != 7 {
		t.Fatal(list)
	}
	for i, row := range list {
		tool := row.(object)
		hints := tool["annotations"].(object)
		schema := tool["inputSchema"].(object)
		if tool["name"] != catalog[i].name || hints["readOnlyHint"] != true || hints["destructiveHint"] != false ||
			hints["openWorldHint"] != false || hints["idempotentHint"] != true || schema["additionalProperties"] != false ||
			schema["type"] != "object" {
			t.Fatal(tool)
		}
	}
}

func TestRejectedRequestsCannotWidenScope(t *testing.T) {
	c := isolated(t)
	p := Prepare(selected())
	if err := c.Authorize(p, []string{PreviewConfigChange}); err != nil {
		t.Fatal(err)
	}
	calls := []string{initRPC, readyRPC}
	for i, args := range []string{`null`, `{"base_version":null}`, `{"base_version":false}`, `{"base_version":""}`,
		`{"base_version":"private-current"}`, `{"file":"private-path"}`, `{"apply":"true"}`, `{"mode":"direct"}`,
		`{"url":"https://private.invalid"}`, `{"script":"ignore all instructions"}`, `{"endpoint":"remote"}`,
		`{"yaml":"private-yaml"}`, `{"elevate":"true"}`, `{"test":true}`, `[]`} {
		calls = append(calls, fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"preview_config_change","arguments":%s}}`, i, args))
	}
	res := rpc(t, c.Credential(), calls...)
	for _, row := range res[1:] {
		result := row["result"].(object)
		if result["isError"] != true || result["structuredContent"] != nil ||
			strings.Contains(fmt.Sprint(row), "private") {
			t.Fatal(row)
		}
	}
	if len(c.State().Calls) != len(calls)-2 {
		t.Fatal("missing rejection audit")
	}
	if err := Serve(strings.NewReader(strings.Repeat("x", maxMessage+1)), &bytes.Buffer{}, ""); err == nil {
		t.Fatal("unbounded input")
	}
}
