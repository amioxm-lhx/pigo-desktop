package repowikicmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// Regression guard for the desktop error "Cannot read properties of null
// (reading 'length')": Go's nil slices encode as `null`, while the renderer
// calls `.length` on every Repo Wiki collection. All command output goes
// through writeJSON, so every null must be normalized to `[]`.
func TestEmptyArraysReplacesNestedNulls(t *testing.T) {
	in := map[string]any{
		"graph": map[string]any{
			"nodes": nil,
			"edges": nil,
			"roots": []any{"root-a"},
		},
		"items": []any{map[string]any{"tags": nil}, nil},
		"count": json.Number("42"),
		"ok":    true,
	}
	got := emptyArrays(in).(map[string]any)
	g := got["graph"].(map[string]any)
	if nodes, ok := g["nodes"].([]any); !ok || len(nodes) != 0 {
		t.Fatalf("graph.nodes = %#v, want empty array", g["nodes"])
	}
	if edges, ok := g["edges"].([]any); !ok || len(edges) != 0 {
		t.Fatalf("graph.edges = %#v, want empty array", g["edges"])
	}
	if roots, ok := g["roots"].([]any); !ok || len(roots) != 1 {
		t.Fatalf("graph.roots was altered: %#v", g["roots"])
	}
	items := got["items"].([]any)
	if tags, ok := items[0].(map[string]any)["tags"].([]any); !ok || len(tags) != 0 {
		t.Fatalf("nested null was not normalized: %#v", items[0])
	}
	if _, ok := items[1].([]any); !ok {
		t.Fatalf("null element was not normalized: %#v", items[1])
	}
	if got["count"] != json.Number("42") || got["ok"] != true {
		t.Fatalf("scalars were altered: %#v", got)
	}
}

type jsonCommand struct {
	name  string
	extra []string
}

func TestCLIJSONHasNoNullCollections(t *testing.T) {
	root := fixtureRoot(t)
	commands := []jsonCommand{
		{name: "status"},
		{name: "list"},
		{name: "search", extra: []string{"--query", "会话摘要"}},
		{name: "guide"},
		{name: "graph"},
		{name: "jobs"},
		{name: "overlay", extra: []string{"--op", "list"}},
		{name: "overlay", extra: []string{"--op", "stale"}},
		{name: "brief"},
		{name: "card", extra: []string{"--unit", "dir:."}},
	}

	// Both states matter: an unbuilt repository returns the most nulls
	// (graph.nodes/edges, overlays, stale, guide pages, jobs), and a built
	// one can still have null edges/overlays when there are no relations.
	for _, built := range []bool{false, true} {
		data := t.TempDir()
		if built {
			var out, errOut bytes.Buffer
			args := []string{
				"build", "--root", root, "--data-dir", data,
				"--no-llm", "--events=ndjson",
			}
			if code := Run(args, strings.NewReader(""), &out, &errOut); code != ExitOK {
				t.Fatalf("build exit=%d stderr=%q", code, errOut.String())
			}
		}

		for _, cmd := range commands {
			args := []string{cmd.name}
			args = append(args, cmd.extra...)
			args = append(args, "--root", root, "--data-dir", data, "--json")

			var out, errOut bytes.Buffer
			Run(args, strings.NewReader(""), &out, &errOut)
			raw := strings.TrimSpace(out.String())
			if raw == "" {
				t.Fatalf("built=%v %s produced no JSON (stderr=%q)", built, cmd.name, errOut.String())
			}
			var tree any
			if err := json.Unmarshal([]byte(raw), &tree); err != nil {
				t.Fatalf("built=%v %s is not JSON: %q (%v)", built, cmd.name, raw, err)
			}
			assertNoNull(t, tree, fmt.Sprintf("built=%v/%s", built, cmd.name))
		}
	}
}

func assertNoNull(t *testing.T, v any, path string) {
	t.Helper()
	switch x := v.(type) {
	case nil:
		t.Errorf("null at %s — renderer would crash reading .length", path)
	case map[string]any:
		for k, child := range x {
			assertNoNull(t, child, path+"."+k)
		}
	case []any:
		for i, child := range x {
			assertNoNull(t, child, fmt.Sprintf("%s[%d]", path, i))
		}
	}
}
