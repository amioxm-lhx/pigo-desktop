// Package mcp implements `pigo repowiki serve --mcp`: a read-only, zero-
// credential JSON-RPC 2.0 server over NDJSON stdio. It reuses the transport
// conventions of internal/cli/headless/subagent_rpc.go (bufio.Scanner with a
// 16 MiB line cap, json.Encoder, all diagnostics on stderr) because
// internal/jsonrpc only provides the client side (plan §2.2, §8.2).
//
// stdout is reserved exclusively for protocol output. The desktop Tauri host
// is the MCP client and process launcher; this server never starts children.
package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/smallnest/pigo/internal/jsonrpc"
	"github.com/smallnest/pigo/internal/repowiki"
	"github.com/smallnest/pigo/internal/repowiki/store"
)

const ProtocolVersion = "2024-11-05"

type server struct {
	roots   []string
	dataDir string
	enc     *json.Encoder
	errOut  io.Writer
}

// Serve blocks until stdin closes or a shutdown request arrives.
func Serve(ctx context.Context, in io.Reader, out, errOut io.Writer, roots []string, dataDir string) int {
	s := &server{roots: roots, dataDir: dataDir, enc: json.NewEncoder(out), errOut: errOut}
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var req jsonrpc.Request
		if err := json.Unmarshal(line, &req); err != nil {
			s.respond(nil, nil, rpcError(-32700, "parse error: "+err.Error()))
			continue
		}
		if stop := s.handle(ctx, &req); stop {
			return 0
		}
	}
	if err := scanner.Err(); err != nil {
		fmt.Fprintf(errOut, "pigo: repowiki mcp stdin: %v\n", err)
		return 1
	}
	return 0
}

func (s *server) handle(ctx context.Context, req *jsonrpc.Request) bool {
	switch req.Method {
	case "initialize":
		s.respond(req.ID, map[string]any{
			"protocolVersion": ProtocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "pigo-repowiki", "version": "0.1.0"},
		}, nil)
	case "notifications/initialized", "notifications/cancelled", "initialized":
		// Notification: no id, no response.
	case "ping":
		s.respond(req.ID, map[string]any{}, nil)
	case "shutdown":
		s.respond(req.ID, map[string]any{}, nil)
		return true
	case "tools/list":
		s.respond(req.ID, map[string]any{"tools": toolDefinitions()}, nil)
	case "tools/call":
		result, rpcErr := s.call(ctx, req.Params)
		s.respond(req.ID, result, rpcErr)
	default:
		s.respond(req.ID, nil, rpcError(-32601, "method not found: "+req.Method))
	}
	return false
}

func (s *server) call(ctx context.Context, raw json.RawMessage) (any, *rpcErr) {
	var p struct {
		Name      string         `json:"name"`
		Arguments map[string]any  `json:"arguments"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, rpcError(-32602, "invalid params: "+err.Error())
		}
	}
	if p.Arguments == nil {
		p.Arguments = map[string]any{}
	}
	root := strArg(p.Arguments, "root")
	roots, unavailable := s.resolveRoots(root)

	var payload any
	var err error
	switch p.Name {
	case "repo_status":
		payload, err = s.status(roots, unavailable)
	case "search_knowledge":
		payload, err = s.search(roots, unavailable, p.Arguments)
	case "get_unit_card":
		payload, err = s.card(roots, unavailable, p.Arguments)
	case "get_change_impact":
		payload, err = s.impact(roots, unavailable, p.Arguments)
	case "get_guide":
		payload, err = s.guide(roots, unavailable, p.Arguments)
	case "get_dependency_graph":
		payload, err = s.graph(roots, unavailable)
	default:
		return toolError("unknown_tool", "unknown tool: "+p.Name)
	}
	if err != nil {
		if isNotBuilt(err) {
			return toolError("not_built", "no knowledge base built for this root")
		}
		return toolError("query_failed", err.Error())
	}
	b, e := json.Marshal(payload)
	if e != nil {
		return toolError("encode_failed", e.Error())
	}
	return map[string]any{"content": []any{map[string]any{"type": "text", "text": string(b)}}}, nil
}

func (s *server) status(roots, unavailable []string) (any, error) {
	out := make([]any, 0, len(roots))
	built := 0
	for _, r := range roots {
		st, err := repowiki.Status(r, s.dataDir)
		if err != nil {
			return nil, err
		}
		if st.Built {
			built++
		}
		out = append(out, st)
	}
	if built == 0 {
		return nil, store.ErrNotBuilt
	}
	return map[string]any{
		"roots": out, "partial": len(unavailable) > 0,
		"unavailable_roots": unavailable,
		"tool_count": len(toolDefinitions()),
	}, nil
}

func (s *server) search(roots, unavailable []string, args map[string]any) (any, error) {
	q := strArg(args, "query")
	if q == "" {
		return map[string]any{"error": "query is required"}, nil
	}
	topK := intArg(args, "top_k", 10)
	types := strSliceArg(args, "types")
	hits := make([]repowiki.SearchHit, 0)
	for _, r := range roots {
		h, err := repowiki.Search(r, s.dataDir, q, topK, types)
		if err != nil {
			if isNotBuilt(err) {
				continue
			}
			return nil, err
		}
		hits = append(hits, h...)
	}
	if len(hits) == 0 {
		return nil, store.ErrNotBuilt
	}
	if len(hits) > topK {
		hits = hits[:topK]
	}
	return map[string]any{"hits": hits, "partial": len(unavailable) > 0, "unavailable_roots": unavailable}, nil
}

func (s *server) card(roots, unavailable []string, args map[string]any) (any, error) {
	key := strArg(args, "unit_key")
	if key == "" {
		key = strArg(args, "unitKey")
	}
	if key == "" {
		return map[string]any{"error": "unit_key is required"}, nil
	}
	for _, r := range roots {
		c, err := repowiki.GetCard(r, s.dataDir, key)
		if err == nil {
			return map[string]any{"card": c, "root": r, "partial": len(unavailable) > 0}, nil
		}
		if !isNotBuilt(err) && !strings.Contains(err.Error(), "card_not_found") {
			return nil, err
		}
	}
	return nil, store.ErrNotBuilt
}

func (s *server) impact(roots, unavailable []string, args map[string]any) (any, error) {
	files := strSliceArg(args, "changed_files")
	if len(files) == 0 {
		files = strSliceArg(args, "changedFiles")
	}
	var cardIDs, unitIDs []string
	for _, r := range roots {
		c, u, err := repowiki.ChangeImpact(r, s.dataDir, files)
		if err != nil {
			if isNotBuilt(err) {
				continue
			}
			return nil, err
		}
		cardIDs = append(cardIDs, c...)
		unitIDs = append(unitIDs, u...)
	}
	return map[string]any{
		"cards": cardIDs, "units": unitIDs,
		"partial": len(unavailable) > 0, "unavailable_roots": unavailable,
	}, nil
}

func (s *server) guide(roots, unavailable []string, args map[string]any) (any, error) {
	slug := strArg(args, "slug")
	for _, r := range roots {
		body, err := repowiki.Guide(r, s.dataDir, slug)
		if err == nil {
			return map[string]any{"slug": slug, "body": body, "root": r}, nil
		}
	}
	return map[string]any{"error": "guide_not_found", "slug": slug}, nil
}

// graph exposes the P2 cross-root unit graph. It is read-only and degrades to
// an empty graph (never an error) when a root has no built index.
func (s *server) graph(roots, unavailable []string) (any, error) {
	g, err := repowiki.BuildGraph(roots, s.dataDir)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"roots": g.Roots, "nodes": g.Nodes, "edges": g.Edges,
		"stats": repowiki.GraphStats(g),
		"partial": len(unavailable) > 0, "unavailable_roots": unavailable,
	}, nil
}

// resolveRoots applies the optional root filter and tracks roots that have no
// built DB (partial semantics, plan §4.2/§8.2).
func (s *server) resolveRoots(filter string) (roots, unavailable []string) {
	for _, r := range s.roots {
		if filter != "" {
			canon, _ := store.CanonicalRoot(r)
			want, _ := store.CanonicalRoot(filter)
			if canon != want {
				continue
			}
		}
		st, err := repowiki.Status(r, s.dataDir)
		if err != nil || !st.Built {
			unavailable = append(unavailable, r)
			continue
		}
		roots = append(roots, r)
	}
	return roots, unavailable
}

func (s *server) respond(id *jsonrpc.ID, result any, rpcErr *rpcErr) {
	if id == nil && rpcErr == nil {
		return // notification
	}
	resp := jsonrpc.Response{JSONRPC: jsonrpc.Version, ID: id}
	if rpcErr != nil {
		resp.Error = &jsonrpc.Error{Code: rpcErr.code, Message: rpcErr.message}
	} else {
		b, err := json.Marshal(result)
		if err != nil {
			resp.Error = &jsonrpc.Error{Code: -32603, Message: err.Error()}
		} else {
			resp.Result = b
		}
	}
	if err := s.enc.Encode(resp); err != nil {
		fmt.Fprintf(s.errOut, "pigo: repowiki mcp write: %v\n", err)
	}
}

type rpcErr struct {
	code    int
	message string
}

func rpcError(code int, msg string) *rpcErr { return &rpcErr{code: code, message: msg} }

// toolError returns an MCP tool result (not a JSON-RPC error) so the desktop's
// plugins.execute path surfaces a readable message to the agent (mcp.rs:324).
func toolError(code, msg string) (any, *rpcErr) {
	b, _ := json.Marshal(map[string]any{"error": code, "message": msg})
	return map[string]any{
		"content": []any{map[string]any{"type": "text", "text": string(b)}},
		"isError": true,
	}, nil
}

func isNotBuilt(err error) bool {
	return err == store.ErrNotBuilt || strings.Contains(err.Error(), "not_built")
}

func strArg(m map[string]any, key string) string {
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

func intArg(m map[string]any, key string, def int) int {
	switch v := m[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return def
}

func strSliceArg(m map[string]any, key string) []string {
	v, ok := m[key]
	if !ok {
		return nil
	}
	switch a := v.(type) {
	case []string:
		return a
	case []any:
		out := make([]string, 0, len(a))
		for _, x := range a {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func toolDefinitions() []any {
	obj := func(props map[string]any, required ...string) map[string]any {
		m := map[string]any{"type": "object", "properties": props}
		if len(required) > 0 {
			m["required"] = required
		}
		return m
	}
	str := map[string]any{"type": "string"}
	arr := map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
	rootProp := map[string]any{"type": "string", "description": "optional root path; defaults to all roots"}
	return []any{
		map[string]any{"name": "repo_status", "description": "Whether the knowledge base is built, coverage, stale units, capability level and roots.",
			"inputSchema": obj(map[string]any{})},
		map[string]any{"name": "search_knowledge", "description": "Search repository knowledge cards (symbol-exact + BM25 full-text).",
			"inputSchema": obj(map[string]any{"query": str, "top_k": map[string]any{"type": "integer"}, "types": arr, "root": rootProp}, "query")},
		map[string]any{"name": "get_unit_card", "description": "Fetch one knowledge card by unit key or card id, including overlay when present.",
			"inputSchema": obj(map[string]any{"unit_key": str, "root": rootProp}, "unit_key")},
		map[string]any{"name": "get_change_impact", "description": "Find units/cards affected by a list of changed files.",
			"inputSchema": obj(map[string]any{"changed_files": arr, "root": rootProp}, "changed_files")},
		map[string]any{"name": "get_guide", "description": "Read a human-facing guide page by slug.",
			"inputSchema": obj(map[string]any{"slug": str, "root": rootProp}, "slug")},
		map[string]any{"name": "get_dependency_graph", "description": "P2: cross-root unit graph (imports + shared-file relations).",
			"inputSchema": obj(map[string]any{"root": rootProp})},
	}
}
