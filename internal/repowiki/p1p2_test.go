package repowiki

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smallnest/pigo/internal/providercfg"
	"github.com/smallnest/pigo/internal/repowiki/analyzer"
	"github.com/smallnest/pigo/internal/repowiki/analyzer/golang"
	"github.com/smallnest/pigo/internal/repowiki/cards"
	"github.com/smallnest/pigo/internal/repowiki/ingest"
	"github.com/smallnest/pigo/internal/repowiki/model"
	"github.com/smallnest/pigo/internal/repowiki/store"
)

func goMiniRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", "testdata", "go-mini"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("fixture missing: %v", err)
	}
	return root
}

func buildStructure(t *testing.T, root, data string) {
	t.Helper()
	if err := Build(context.Background(), BuildOptions{Roots: []string{root}, DataDir: data, NoLLM: true}); err != nil {
		t.Fatalf("structure build: %v", err)
	}
}

// ── P1: Guide pages ───────────────────────────────────────────────────────

func TestGuidesWrittenWithBuildGeneration(t *testing.T) {
	root, data := goMiniRoot(t), t.TempDir()
	buildStructure(t, root, data)

	for _, slug := range []string{"overview", "architecture", "onboarding"} {
		body, err := Guide(root, data, slug)
		if err != nil {
			t.Fatalf("Guide(%q): %v", slug, err)
		}
		if !strings.Contains(body, "# ") {
			t.Fatalf("Guide(%q) is not markdown: %q", slug, body)
		}
	}
	if _, err := Guide(root, data, "does-not-exist"); err == nil {
		t.Fatal("missing guide slug must return an error")
	}
	// Guides are exported as files (plan §4.3).
	out := t.TempDir()
	if n, err := Export(root, data, out); err != nil || n == 0 {
		t.Fatalf("Export = %d, %v", n, err)
	}
	if _, err := os.Stat(filepath.Join(out, "guide", "overview.md")); err != nil {
		t.Fatal("exported guide/overview.md missing")
	}
}

func TestGuidesRollbackOnAbort(t *testing.T) {
	root, data := goMiniRoot(t), t.TempDir()
	buildStructure(t, root, data)
	canonical, _ := store.CanonicalRoot(root)
	s, err := store.Open(canonical, data, store.ModeReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	id, ok, err := s.ActiveBuildID()
	if err != nil || !ok {
		t.Fatal("no active build")
	}
	// A staging build that is aborted must not leak guide rows.
	staging, err := s.BeginBuild("staging-hash")
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteGuides(s, staging, GenerateGuides(root, nil, nil)); err != nil {
		t.Fatal(err)
	}
	if err := s.AbortBuild(staging); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.DB().QueryRow(`SELECT COUNT(*) FROM guides WHERE build_id = ?`, staging).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("aborted build left %d guide rows (cascade missing)", n)
	}
	// The active generation's guides are untouched.
	if _, err := Guide(root, data, "overview"); err != nil {
		t.Fatalf("active guides damaged by abort: %v", err)
	}
	_ = id
}

// ── P1: exact dependency edges ────────────────────────────────────────────

func TestExactDependenciesUnitIdsMatchIngest(t *testing.T) {
	root := goMiniRoot(t)
	files, _, err := ingest.Scan(root)
	if err != nil {
		t.Fatal(err)
	}
	units, err := ingest.Units(files)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, u := range units {
		ids[u.ID] = true
	}
	if !ids["dir:."] {
		t.Fatalf("ingest root unit is not dir:. : %v", ids)
	}
	deps, err := golang.ExactDependencies(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range deps {
		if !ids[d.FromUnit] || !ids[d.ToUnit] {
			t.Fatalf("exact dep references unknown unit %q -> %q; known=%v", d.FromUnit, d.ToUnit, ids)
		}
	}
	// go-mini has a service package importing nothing internal, so zero edges
	// is a valid degraded result; the important part is no id mismatch.
}

func TestBuildWithExactDepsWritesEdges(t *testing.T) {
	root, data := goMiniRoot(t), t.TempDir()
	if err := Build(context.Background(), BuildOptions{
		Roots: []string{root}, DataDir: data, NoLLM: true, ExactDeps: true,
	}); err != nil {
		t.Fatalf("exact build: %v", err)
	}
	// Structure-only build must still pass every P0 invariant.
	st, err := Status(root, data)
	if err != nil || !st.Built || st.Cards == 0 {
		t.Fatalf("status = %+v, %v", st, err)
	}
	for _, q := range []string{"会话摘要", "workspace", "brief"} {
		hits, err := Search(root, data, q, 10, nil)
		if err != nil || len(hits) == 0 {
			t.Fatalf("Search(%q) = %d hits, %v", q, len(hits), err)
		}
	}
}

// ── P2: multilang analyzer ────────────────────────────────────────────────

func TestAnalyzeAllCoversNonGoLanguages(t *testing.T) {
	root := t.TempDir()
	src := map[string]string{
		"main.go":    "package main\n\nfunc Init() {}\n",
		"app.py":     "def compute(x):\n    return x\n\nclass Widget:\n    pass\n",
		"Thing.java": "public class Thing {\n  public void run() {}\n}\n",
		"Widget.vue": "<template><div/></template>\n<script>\nexport default {}\n</script>\n",
		"util.ts":    "export function helper(a: number) { return a }\n",
	}
	for name, body := range src {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	files, _, err := ingest.Scan(root)
	if err != nil {
		t.Fatal(err)
	}
	units, err := ingest.Units(files)
	if err != nil {
		t.Fatal(err)
	}
	syms, err := analyzer.AnalyzeAll(root, units, files)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]bool{}
	seenIDs := map[int64]bool{}
	for _, s := range syms {
		kinds[s.Kind] = true
		if seenIDs[s.ID] {
			t.Fatalf("duplicate symbol id %d", s.ID)
		}
		seenIDs[s.ID] = true
	}
	for _, want := range []string{"func", "function", "class", "component", "method"} {
		if !kinds[want] {
			t.Fatalf("missing symbol kind %q; got %v", want, kinds)
		}
	}
	// Every symbol must attach to a real unit produced by ingest.
	valid := map[string]bool{}
	for _, u := range units {
		valid[u.ID] = true
	}
	for _, s := range syms {
		if !valid[s.UnitID] {
			t.Fatalf("symbol %s attached to unknown unit %q", s.Name, s.UnitID)
		}
	}
}

// ── P1: overlay ───────────────────────────────────────────────────────────

func TestOverlayRoundTripAndStale(t *testing.T) {
	root, data := goMiniRoot(t), t.TempDir()
	buildStructure(t, root, data)
	c, err := GetCard(root, data, "dir:.")
	if err != nil {
		t.Fatal(err)
	}
	if err := SetOverlay(root, data, "dir:.", "user note: this is the entry point", c.InputHash); err != nil {
		t.Fatal(err)
	}
	got, err := GetCard(root, data, "dir:.")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Overlay, "user note") {
		t.Fatalf("GetCard did not merge overlay: %+v", got)
	}
	if got.OverlayStale {
		t.Fatal("fresh overlay must not be stale")
	}
	items, err := ListOverlays(root, data)
	if err != nil || len(items) != 1 {
		t.Fatalf("ListOverlays = %v, %v", items, err)
	}
	// A changed source hash makes the overlay stale.
	if err := SetOverlay(root, data, "dir:.", "updated note", "deadbeef"); err != nil {
		t.Fatal(err)
	}
	stale, err := StaleOverlays(root, data)
	if err != nil {
		t.Fatal(err)
	}
	if len(stale) != 1 || stale[0] != "dir:." {
		t.Fatalf("StaleOverlays = %v, want [dir:.]", stale)
	}
	if err := DeleteOverlay(root, data, "dir:."); err != nil {
		t.Fatal(err)
	}
	got, err = GetCard(root, data, "dir:.")
	if err != nil {
		t.Fatal(err)
	}
	if got.Overlay != "" {
		t.Fatal("overlay survived delete")
	}
}

// ── P1: jobs ──────────────────────────────────────────────────────────────

func TestJobLifecycle(t *testing.T) {
	root, data := goMiniRoot(t), t.TempDir()
	buildStructure(t, root, data)
	canonical, _ := store.CanonicalRoot(root)
	s, err := store.Open(canonical, data, store.ModeReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := StartJob(s, "job-test", "semantic", 3, 5000); err != nil {
		t.Fatal(err)
	}
	j, err := GetJob(s, "job-test")
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != "running" || j.Total != 3 || j.TokenBudget != 5000 {
		t.Fatalf("GetJob = %+v", j)
	}
	if err := UpdateJob(s, "job-test", "ok", 3, 123); err != nil {
		t.Fatal(err)
	}
	j, err = GetJob(s, "job-test")
	if err != nil || j.Status != "ok" || j.Done != 3 || j.TokenUsed != 123 {
		t.Fatalf("GetJob after update = %+v, %v", j, err)
	}
}

// ── P2: cross-root graph ──────────────────────────────────────────────────

func TestBuildGraphAndExport(t *testing.T) {
	root, data := goMiniRoot(t), t.TempDir()
	buildStructure(t, root, data)
	g, err := BuildGraph([]string{root}, data)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Nodes) == 0 {
		t.Fatal("graph has no nodes")
	}
	if GraphStats(g) == "" {
		t.Fatal("GraphStats empty")
	}
	out := t.TempDir()
	path, err := ExportGraph([]string{root}, data, out)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Graph
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatalf("graph.json invalid: %v", err)
	}
	if len(decoded.Nodes) != len(g.Nodes) {
		t.Fatalf("exported graph has %d nodes, want %d", len(decoded.Nodes), len(g.Nodes))
	}
	// An unbuilt root must degrade, not fail (partial semantics).
	g2, err := BuildGraph([]string{root, t.TempDir()}, data)
	if err != nil {
		t.Fatalf("unbuilt root must not fail graph: %v", err)
	}
	if len(g2.Nodes) == 0 {
		t.Fatal("built root disappeared from partial graph")
	}
	// Every edge endpoint must resolve to a node: otherwise the visual graph
	// renders lines to nowhere. This also guards the card_snippets prefix bug.
	nodeIDs := map[string]bool{}
	for _, n := range g.Nodes {
		nodeIDs[n.ID] = true
	}
	for _, e := range g.Edges {
		if !nodeIDs[e.From] || !nodeIDs[e.To] {
			t.Fatalf("edge %s -> %s has an unresolved endpoint", e.From, e.To)
		}
	}
}

// Two roots containing the same relative file paths must produce shared_file
// edges whose endpoints are real graph nodes (P2 cross-root visualization).
func TestGraphSharedFileEdgesResolveToNodes(t *testing.T) {
	src := goMiniRoot(t)
	rootA := t.TempDir() + "-a"
	rootB := t.TempDir() + "-b"
	copyGoMini(t, src, rootA)
	copyGoMini(t, src, rootB)

	data := t.TempDir()
	buildStructure(t, rootA, data)
	buildStructure(t, rootB, data)

	g, err := BuildGraph([]string{rootA, rootB}, data)
	if err != nil {
		t.Fatal(err)
	}
	nodeIDs := map[string]bool{}
	for _, n := range g.Nodes {
		nodeIDs[n.ID] = true
	}
	shared := 0
	for _, e := range g.Edges {
		if !nodeIDs[e.From] || !nodeIDs[e.To] {
			t.Fatalf("edge %s -> %s has an unresolved endpoint", e.From, e.To)
		}
		if e.Type == "shared_file" {
			shared++
			if strings.Contains(e.From, "card:") || strings.Contains(e.To, "card:") {
				t.Fatalf("shared_file edge still carries a card id prefix: %s -> %s", e.From, e.To)
			}
		}
	}
	if shared == 0 {
		t.Fatal("two roots sharing the same files produced no shared_file edges")
	}
}

func copyGoMini(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o644)
	})
	if err != nil {
		t.Fatalf("copy fixture: %v", err)
	}
}

// ── P1: semantic stage gate + end-to-end with a fake OpenAI endpoint ───────

func TestSemanticGateRequiresConsent(t *testing.T) {
	cfg := providercfg.Config{ModelID: "fake", APIStyle: "openai", BaseURL: "http://127.0.0.1:1/v1", APIKey: "k"}
	noConsent := SemanticRequest{Provider: &cfg, Budget: Budget{PrivacyConsent: false}}
	if noConsent.ShouldRun(true, false) {
		t.Fatal("semantic stage must not run without privacyConsent")
	}
	if noConsent.ShouldRun(true, true) {
		t.Fatal("semantic stage must not run with --no-llm")
	}
	consent := SemanticRequest{Provider: &cfg, Budget: Budget{PrivacyConsent: true}}
	if !consent.ShouldRun(true, false) {
		t.Fatal("semantic stage should run with provider + consent")
	}
	if consent.ShouldRun(false, false) {
		t.Fatal("semantic stage must not run without a provider")
	}
}

func TestExtractJSONObject(t *testing.T) {
	cases := []string{
		`{"summary":"a","responsibilities":[],"constraints":[]}`,
		"```json\n{\"summary\":\"a\",\"responsibilities\":[],\"constraints\":[]}\n```",
		`Here you go: {"summary":"a} brace","responsibilities":[],"constraints":[]} done`,
	}
	for _, in := range cases {
		raw := extractJSONObject(in)
		if raw == "" {
			t.Fatalf("extractJSONObject(%q) returned empty", in)
		}
		var p cardPatch
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			t.Fatalf("extractJSONObject(%q) -> invalid JSON %q: %v", in, raw, err)
		}
	}
}

// fakeOpenAISSE serves one Chat Completions SSE response carrying a semantic
// card patch. It also records the request body so the structured-output
// contract can be asserted (plan §13 provider contract).
func fakeOpenAISSE(t *testing.T, patchJSON string) (*httptest.Server, *map[string]any) {
	t.Helper()
	var captured map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		payload := map[string]any{
			"id": "chatcmpl-repowiki", "model": "fake",
			"choices": []any{map[string]any{
				"index": 0, "delta": map[string]any{"role": "assistant", "content": patchJSON},
			}},
		}
		b, _ := json.Marshal(payload)
		fmt.Fprintf(w, "data: %s\n\n", b)
		usage := map[string]any{
			"id": "chatcmpl-repowiki", "model": "fake", "choices": []any{},
			"usage": map[string]any{"prompt_tokens": 120, "completion_tokens": 30},
		}
		ub, _ := json.Marshal(usage)
		fmt.Fprintf(w, "data: %s\n\n", ub)
		done := map[string]any{
			"id": "chatcmpl-repowiki", "model": "fake",
			"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
		}
		db, _ := json.Marshal(done)
		fmt.Fprintf(w, "data: %s\n\n", db)
		fmt.Fprint(w, "data: [DONE]\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}))
	return srv, &captured
}

func TestSemanticCardsEndToEnd(t *testing.T) {
	root, data := goMiniRoot(t), t.TempDir()
	patch := `{"summary":"入口单元负责初始化与配置加载","responsibilities":["Init","WorkspaceBrief"],"constraints":["仅使用标准库"]}`
	srv, captured := fakeOpenAISSE(t, patch)
	defer srv.Close()

	cfg := providercfg.Config{
		ModelID: "fake-model", APIStyle: "openai",
		BaseURL: srv.URL + "/v1", APIKey: "test-key",
	}
	req := SemanticRequest{
		Provider: &cfg, Budget: Budget{PrivacyConsent: true, MaxTokens: 100000},
		StructuredOutput: "native", JobID: "job-semantic",
	}
	var events []Event
	err := Build(context.Background(), BuildOptions{
		Roots: []string{root}, DataDir: data, NoLLM: false, Semantic: &req,
		Emit: func(e Event) { events = append(events, e) },
	})
	if err != nil {
		t.Fatalf("semantic build: %v", err)
	}
	// The outbound request must carry the native structured-output schema.
	if *captured == nil {
		t.Fatal("no request reached the fake endpoint")
	}
	if _, ok := (*captured)["response_format"]; !ok {
		t.Fatalf("request missing response_format: %v", *captured)
	}

	card, err := GetCard(root, data, "dir:.")
	if err != nil {
		t.Fatal(err)
	}
	// Confidence keeps the plan's enum (exact|partial|overview); semantic
	// enrichment must not invent a "semantic" value.
	if card.Confidence != "overview" {
		t.Fatalf("card confidence = %q, want overview", card.Confidence)
	}
	if !strings.Contains(card.Summary, "入口单元") {
		t.Fatalf("summary not enriched: %q", card.Summary)
	}
	body, err := cards.LoadBody(card)
	if err != nil {
		t.Fatal(err)
	}
	// Evidence must survive enrichment unchanged and stay valid.
	if len(body.Evidence) == 0 {
		t.Fatal("enriched card lost its evidence")
	}
	for _, ev := range body.Evidence {
		if err := cards.ValidateEvidence(root, ev); err != nil {
			t.Fatalf("enriched evidence invalid: %v", err)
		}
	}
	// Enriched prose must be searchable with the same CJK rules.
	hits, err := Search(root, data, "初始化", 10, nil)
	if err != nil || len(hits) == 0 {
		t.Fatalf("enriched CJK search = %d hits, %v", len(hits), err)
	}
	// Ledger recorded the call.
	canonical, _ := store.CanonicalRoot(root)
	s, err := store.Open(canonical, data, store.ModeReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	n, err := LLMCallCount(s)
	if err != nil || n == 0 {
		t.Fatalf("LLMCallCount = %d, %v; want >=1", n, err)
	}
	var semanticEvent bool
	for _, e := range events {
		if e.Stage == "semantic" {
			semanticEvent = true
		}
	}
	if !semanticEvent {
		t.Fatal("no semantic progress events emitted")
	}
}

func TestSemanticBudgetExceededYieldsPartial(t *testing.T) {
	// Build a 3-unit repository so the budget check actually runs between
	// calls (go-mini has a single unit and would stop on completion, not budget).
	root := t.TempDir()
	for _, d := range []string{"alpha", "beta", "gamma"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
		body := "package " + d + "\n\n// Exported does one thing.\nfunc Exported() {}\n"
		if err := os.WriteFile(filepath.Join(root, d, "x.go"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	data := t.TempDir()
	buildStructure(t, root, data)

	srv, _ := fakeOpenAISSE(t, `{"summary":"x","responsibilities":[],"constraints":[]}`)
	defer srv.Close()
	cfg := providercfg.Config{
		ModelID: "fake-model", APIStyle: "openai",
		BaseURL: srv.URL + "/v1", APIKey: "test-key",
	}
	// MaxTokens=1: the first call records usage, so the second iteration's
	// budget check trips and the outcome becomes partial.
	req := SemanticRequest{
		Provider: &cfg, Budget: Budget{PrivacyConsent: true, MaxTokens: 1},
		StructuredOutput: "prompt",
	}
	built := buildCardsForSemanticTest(t, root)
	canonical, _ := store.CanonicalRoot(root)
	s, err := store.Open(canonical, data, store.ModeReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	out, err := EnrichCards(context.Background(), s, 1, root,
		unitsForSemanticTest(t, root), built, req, func(Event) {})
	if err != nil {
		t.Fatal(err)
	}
	if !out.Partial || out.Reason != "budget_exceeded" {
		t.Fatalf("outcome = %+v, want partial/budget_exceeded", out)
	}
	if out.Calls == 0 || out.Calls >= len(built) {
		t.Fatalf("calls = %d, want a partial run (1..%d)", out.Calls, len(built)-1)
	}
}

// helpers for the budget test: build structural cards without a DB build.
func buildCardsForSemanticTest(t *testing.T, root string) []model.Card {
	t.Helper()
	files, _, err := ingest.Scan(root)
	if err != nil {
		t.Fatal(err)
	}
	units, err := ingest.Units(files)
	if err != nil {
		t.Fatal(err)
	}
	syms, err := analyzer.AnalyzeAll(root, units, files)
	if err != nil {
		t.Fatal(err)
	}
	built, err := cards.BuildStructureCards(root, units, syms, files)
	if err != nil {
		t.Fatal(err)
	}
	return built
}

func unitsForSemanticTest(t *testing.T, root string) []model.Unit {
	t.Helper()
	files, _, err := ingest.Scan(root)
	if err != nil {
		t.Fatal(err)
	}
	units, err := ingest.Units(files)
	if err != nil {
		t.Fatal(err)
	}
	return units
}

func TestEffectiveStructuredMode(t *testing.T) {
	cases := []struct {
		apiStyle  string
		requested string
		want      string
	}{
		// Anthropic has no response_format and no forced emit_json tool yet:
		// native would silently send nothing, so it must use prompt mode.
		{"anthropic", "native", "prompt"},
		{"anthropic", "auto", "prompt"},
		{"responses", "native", "native"},
		{"openai", "native", "native"},
		{"openai", "prompt", "prompt"},
	}
	for _, tc := range cases {
		if got := effectiveStructuredMode(tc.apiStyle, tc.requested); got != tc.want {
			t.Fatalf("effectiveStructuredMode(%q, %q) = %q, want %q",
				tc.apiStyle, tc.requested, got, tc.want)
		}
	}
}
