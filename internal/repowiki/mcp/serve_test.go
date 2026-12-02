package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smallnest/pigo/internal/repowiki"
)

type rpcResponse struct {
	ID     any             `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}

func runServer(t *testing.T, lines []string, roots []string, dataDir string) ([]rpcResponse, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Serve(
		context.Background(),
		strings.NewReader(strings.Join(lines, "\n")+"\n"),
		&out, &errOut, roots, dataDir,
	)
	if code != 0 {
		t.Fatalf("Serve exit = %d, stderr = %q", code, errOut.String())
	}
	var responses []rpcResponse
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if line == "" {
			continue
		}
		var r rpcResponse
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("invalid NDJSON response %q: %v (stderr %q)", line, err, errOut.String())
		}
		responses = append(responses, r)
	}
	return responses, errOut.String()
}

func TestServeInitializeToolsListAndShutdown(t *testing.T) {
	root := t.TempDir()
	responses, _ := runServer(t, []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":4,"method":"shutdown"}`,
	}, []string{root}, t.TempDir())
	if len(responses) != 4 {
		t.Fatalf("got %d responses, want 4", len(responses))
	}
	if !strings.Contains(string(responses[0].Result), "2024-11-05") {
		t.Fatalf("initialize result missing protocol version: %s", responses[0].Result)
	}
	var listed struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(responses[1].Result, &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Tools) != 6 {
		t.Fatalf("tools/list returned %d tools, want 6", len(listed.Tools))
	}
	want := map[string]bool{
		"repo_status": true, "search_knowledge": true,
		"get_unit_card": true, "get_change_impact": true, "get_guide": true,
		"get_dependency_graph": true,
	}
	for _, tool := range listed.Tools {
		if !want[tool.Name] {
			t.Fatalf("unexpected tool %q", tool.Name)
		}
		delete(want, tool.Name)
	}
	if len(want) != 0 {
		t.Fatalf("missing tools: %v", want)
	}
}

func TestServeNotBuiltAndUnknownTool(t *testing.T) {
	root := t.TempDir()
	// Build the request with json.Marshal: a Windows TempDir contains
	// backslashes and would break a hand-written JSON string literal.
	call, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{
			"name": "repo_status",
			"arguments": map[string]any{"root": root},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	responses, _ := runServer(t, []string{
		string(call),
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"no_such_tool","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"shutdown"}`,
	}, []string{root}, t.TempDir())
	if len(responses) != 3 {
		t.Fatalf("got %d responses, want 3", len(responses))
	}
	if !strings.Contains(string(responses[0].Result), "not_built") {
		t.Fatalf("repo_status on an unbuilt root must report not_built: %s", responses[0].Result)
	}
	if !strings.Contains(string(responses[1].Result), "unknown_tool") {
		t.Fatalf("unknown tool must be reported: %s", responses[1].Result)
	}
}

// P2: the 6th MCP tool returns a graph for a built root and degrades to an
// empty (but valid) graph for a root with no index.
func TestServeDependencyGraphTool(t *testing.T) {
	root := t.TempDir()
	// Minimal single-file Go fixture so BuildGraph has real nodes.
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n\nfunc Main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	if err := repowiki.Build(context.Background(), repowiki.BuildOptions{
		Roots: []string{root}, DataDir: data, NoLLM: true,
	}); err != nil {
		t.Fatal(err)
	}
	call, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{
			"name": "get_dependency_graph", "arguments": map[string]any{},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	responses, _ := runServer(t, []string{
		string(call),
		`{"jsonrpc":"2.0","id":2,"method":"shutdown"}`,
	}, []string{root}, data)
	if len(responses) != 2 {
		t.Fatalf("got %d responses, want 2", len(responses))
	}
	if !strings.Contains(string(responses[0].Result), "nodes") ||
		!strings.Contains(string(responses[0].Result), "stats") {
		t.Fatalf("get_dependency_graph result malformed: %s", responses[0].Result)
	}
	if strings.Contains(string(responses[0].Result), "not_built") {
		t.Fatalf("built root must not report not_built: %s", responses[0].Result)
	}
}

func TestServeParseErrorAndUnknownMethod(t *testing.T) {
	responses, _ := runServer(t, []string{
		`not-json`,
		`{"jsonrpc":"2.0","id":2,"method":"no/such/method"}`,
		`{"jsonrpc":"2.0","id":3,"method":"shutdown"}`,
	}, []string{t.TempDir()}, t.TempDir())
	if len(responses) != 3 {
		t.Fatalf("got %d responses, want 3", len(responses))
	}
	if len(responses[0].Error) == 0 {
		t.Fatal("parse error must produce a JSON-RPC error")
	}
	if len(responses[1].Error) == 0 {
		t.Fatal("unknown method must produce a JSON-RPC error")
	}
}
