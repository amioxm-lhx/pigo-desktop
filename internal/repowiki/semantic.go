// Package repowiki — P1 semantic-card stage.
//
// This stage is strictly opt-in. A build stays structure-only (zero network,
// zero credentials) unless ALL of the following hold:
//
//   - a provider config was supplied through the stdin BuildInput;
//   - the budget carries explicit privacyConsent;
//   - the caller did not pass --no-llm.
//
// The stage enriches the already-validated structural cards in place. It never
// fabricates evidence: the evidence list is copied verbatim from the structural
// card, so P0's "evidence 100% valid" acceptance criterion continues to hold.
// A model that returns malformed JSON, or a request that fails, leaves that
// unit's structural card untouched and is reported as a partial build.
package repowiki

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/smallnest/pigo/internal/agentcore"
	"github.com/smallnest/pigo/internal/provider"
	"github.com/smallnest/pigo/internal/providercfg"
	"github.com/smallnest/pigo/internal/repowiki/cards"
	"github.com/smallnest/pigo/internal/repowiki/index"
	"github.com/smallnest/pigo/internal/repowiki/model"
	"github.com/smallnest/pigo/internal/repowiki/store"
)

// SemanticStageVersion is bumped when the prompt or schema changes so that
// cached/old semantic cards can be distinguished from fresh ones.
const SemanticStageVersion = "semantic-1"

// cardPatchSchema is the JSON Schema requested from models that support native
// structured output. For models that do not, the same shape is requested in the
// prompt and extracted with extractJSONObject (plan §3.5 "降级 prompt").
var cardPatchSchema = map[string]any{
	"type": "json_schema",
	"json_schema": map[string]any{
		"name":   "repo_wiki_card_patch",
		"strict": true,
		"schema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"summary": map[string]any{"type": "string"},
				"responsibilities": map[string]any{
					"type":  "array",
					"items": map[string]any{"type": "string"},
				},
				"constraints": map[string]any{
					"type":  "array",
					"items": map[string]any{"type": "string"},
				},
			},
			"required":             []string{"summary", "responsibilities", "constraints"},
			"additionalProperties": false,
		},
	},
}

type cardPatch struct {
	Summary          string   `json:"summary"`
	Responsibilities []string `json:"responsibilities"`
	Constraints      []string `json:"constraints"`
}

// SemanticRequest is the resolved, credential-bearing input to the stage. It
// is deliberately separate from BuildInput so the CLI can validate before any
// I/O happens.
type SemanticRequest struct {
	Provider         *providercfg.Config
	Budget           Budget
	StructuredOutput string // "native" | "prompt" | "auto" (default "auto")
	JobID            string
}

// SemanticOutcome is returned for observability/events; the enriched cards are
// written back into the supplied slice by EnrichCards.
type SemanticOutcome struct {
	Attempted  int
	Enriched   int
	Calls      int
	Tokens     int
	USD        float64
	Partial    bool
	Reason     string
	Structured string
}

// ShouldRun implements the three-way gate. hasProvider is computed by the
// caller from the resolved config, so a config that fails Validate never
// reaches here.
func (r SemanticRequest) ShouldRun(hasProvider bool, noLLM bool) bool {
	return hasProvider && !noLLM && r.Budget.AllowsLLM(hasProvider)
}

func (r SemanticRequest) structuredMode() string {
	switch strings.ToLower(strings.TrimSpace(r.StructuredOutput)) {
	case "", "auto", "native":
		return "native"
	case "prompt":
		return "prompt"
	default:
		return "native"
	}
}

// effectiveStructuredMode narrows the requested mode to what the wire API can
// actually enforce. Anthropic has no `response_format`; until a forced
// `emit_json` tool is wired up, asking for native there silently produced
// neither schema enforcement nor the prompt-mode JSON instruction.
func effectiveStructuredMode(apiStyle, requested string) string {
	if strings.EqualFold(strings.TrimSpace(requested), "prompt") {
		return "prompt"
	}
	if apiStyle == "anthropic" {
		return "prompt"
	}
	return "native"
}

// EnrichCards runs the semantic stage for one root. It mutates built in place
// and returns an outcome. Errors are never fatal: a failed LLM call degrades to
// the structural card and marks the outcome partial (plan §12 P1).
func EnrichCards(ctx context.Context, s *store.Store, buildID int64,
	root string, units []model.Unit, built []model.Card, req SemanticRequest,
	emit func(Event)) (SemanticOutcome, error) {

	out := SemanticOutcome{}
	if req.Provider == nil {
		return out, nil
	}
	cfg := *req.Provider

	p, modelName, apiStyle, err := buildProvider(cfg)
	if err != nil {
		out.Partial, out.Reason = true, err.Error()
		return out, err
	}
	out.Structured = effectiveStructuredMode(apiStyle, req.structuredMode())

	byUnit := make(map[string]int, len(units))
	for i, u := range units {
		byUnit[u.ID] = i
	}
	total := len(built)
	emit(Event{Type: "progress", Root: root, Stage: "semantic", Done: 0, Total: total})

	for i := range built {
		if ctx.Err() != nil {
			out.Partial, out.Reason = true, ctx.Err().Error()
			return out, ctx.Err()
		}
		if req.Budget.Exceeded(out.USD, out.Tokens) {
			out.Partial, out.Reason = true, "budget_exceeded"
			break
		}
		c := &built[i]
		unitIdx, ok := byUnit[c.UnitID]
		if !ok {
			continue
		}
		u := units[unitIdx]

		patch, usage, callErr := completeCardPatch(ctx, p, cfg, modelName, apiStyle, u, *c, out.Structured)
		out.Attempted++
		out.Calls++
		inTok, outTok := 0, 0
		if usage != nil {
			inTok, outTok = usage.Input, usage.Output
		}
		out.Tokens += inTok + outTok
		out.USD += estimateUSD(inTok, outTok)
		_ = RecordLLMCall(s, req.JobID, "semantic", modelName, cfg.EffectiveBaseURL(),
			apiStyle, out.Structured, inTok, outTok, 0, false)

		if callErr != nil || patch == nil {
			if callErr != nil {
				out.Reason = callErr.Error()
			}
			out.Partial = true
			emit(Event{Type: "warning", Root: root, Code: "semantic_skipped",
				Message: fmt.Sprintf("unit %s kept structural card: %v", c.UnitID, callErr)})
			continue
		}
		applyPatch(c, *patch)
		out.Enriched++
		emit(Event{Type: "progress", Root: root, Stage: "semantic", Done: out.Enriched + (out.Attempted - out.Enriched), Total: total})
	}

	if err := updateSemanticCards(s, buildID, built); err != nil {
		return out, err
	}
	emit(Event{Type: "progress", Root: root, Stage: "semantic", Done: total, Total: total})
	return out, nil
}

// buildProvider maps the neutral providercfg row onto a concrete streaming
// provider. Only the three styles already covered by the P1 contract tests are
// supported; anything else falls back to OpenAI-compatible (the sidecar's
// resolveAPIStyle does the same).
func buildProvider(cfg providercfg.Config) (provider.Provider, string, string, error) {
	if err := cfg.Validate(); err != nil {
		return nil, "", "", err
	}
	style := providercfg.ResolveAPIStyle(cfg.APIStyle, cfg.ModelConfig)
	modelName := strings.TrimSpace(cfg.ModelID)
	if modelName == "" {
		modelName = "repo-wiki"
	}
	models := []provider.Model{{
		Provider: style, ID: modelName, SupportsTools: true,
	}}
	base := cfg.EffectiveBaseURL()
	var p provider.Provider
	switch style {
	case "anthropic":
		p = provider.NewAnthropicProvider(base, models)
	case "responses":
		p = provider.NewOpenAIResponsesProvider("openai", base, models)
	default:
		if base == "" {
			return nil, "", "", errors.New("repowiki: provider baseUrl is required for openai-compatible endpoints")
		}
		p = provider.NewOpenAICompatibleProvider(base, models)
	}
	return p, modelName, style, nil
}

func completeCardPatch(ctx context.Context, p provider.Provider, cfg providercfg.Config,
	modelName, apiStyle string, u model.Unit, c model.Card, mode string) (*cardPatch, *tokenUsage, error) {

	prompt := buildSemanticPrompt(u, c)
	extra := map[string]any{}
	if mode == "native" {
		if apiStyle == "responses" {
			extra["text.format"] = responsesTextFormat()
		} else {
			extra["response_format"] = cardPatchSchema
		}
	} else {
		prompt += "\n\nReturn ONLY a JSON object with keys: summary (string), responsibilities (string[]), constraints (string[])."
	}

	req := provider.CompletionRequest{
		Model: modelName,
		Context: provider.LlmContext{
			SystemPrompt: semanticSystemPrompt,
			Messages: agentcore.MessageList{
				agentcore.UserMessage{
					RoleField: agentcore.RoleUser,
					Content:   agentcore.ContentList{agentcore.NewTextContent(prompt)},
				},
			},
		},
		Config: provider.StreamConfig{
			APIKey:  cfg.APIKey,
			Headers: cfg.Headers,
			Extra:   extra,
		},
	}
	stream, err := p.StreamCompletion(ctx, req)
	if err != nil {
		return nil, nil, err
	}
	collected, err := provider.CollectStream(ctx, stream)
	if err != nil {
		return nil, nil, err
	}
	if collected.ErrorMessage != "" {
		return nil, nil, errors.New(collected.ErrorMessage)
	}
	if strings.TrimSpace(collected.Text) == "" {
		return nil, nil, errors.New("repowiki: empty semantic response")
	}
	patch, err := decodeCardPatch(collected.Text)
	if err != nil {
		return nil, nil, err
	}
	return patch, &tokenUsage{Input: usageInput(collected.Usage), Output: usageOutput(collected.Usage)}, nil
}

type tokenUsage struct{ Input, Output int }

func usageInput(u *agentcore.Usage) int {
	if u == nil {
		return 0
	}
	return u.InputTokens
}

func usageOutput(u *agentcore.Usage) int {
	if u == nil {
		return 0
	}
	return u.OutputTokens
}

const semanticSystemPrompt = `You are a repository documentation engine. You receive a structural
card for one source unit (a directory) plus the names of its exported
declarations. Write a concise, factual summary of what this unit is
responsible for, its entry points and its constraints.

Rules:
- Only use the facts present in the input. Never invent files, APIs or behavior.
- Keep every statement traceable to the structural evidence supplied.
- Prefer short, precise Chinese or English matching the input language.
- Output a single JSON object; no markdown fences, no commentary.`

func buildSemanticPrompt(u model.Unit, c model.Card) string {
	body, err := cards.LoadBody(c)
	if err != nil {
		body = model.CardBody{Title: c.Title, Summary: c.Summary}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Unit: %s (%s, language %s)\n", u.ID, u.Kind, u.Lang)
	fmt.Fprintf(&b, "Structural title: %s\n", body.Title)
	fmt.Fprintf(&b, "Structural summary: %s\n", body.Summary)
	if len(body.Responsibilities) > 0 {
		fmt.Fprintf(&b, "Exported declarations: %s\n", strings.Join(body.Responsibilities, ", "))
	}
	if len(body.Entrypoints) > 0 {
		fmt.Fprintf(&b, "Entrypoints: %s\n", strings.Join(body.Entrypoints, ", "))
	}
	if len(body.Dependencies) > 0 {
		fmt.Fprintf(&b, "Imports: %s\n", strings.Join(body.Dependencies, ", "))
	}
	fmt.Fprintf(&b, "Evidence: %s:%d-%d\n", firstEvidencePath(body.Evidence), firstEvidenceLine(body.Evidence), firstEvidenceEnd(body.Evidence))
	fmt.Fprintf(&b, "Current confidence: %s (degraded overview, no cross-package resolution)\n", body.Confidence)
	return b.String()
}

func firstEvidencePath(ev []model.Evidence) string {
	if len(ev) > 0 {
		return ev[0].Path
	}
	return ""
}
func firstEvidenceLine(ev []model.Evidence) int {
	if len(ev) > 0 {
		return ev[0].StartLine
	}
	return 0
}
func firstEvidenceEnd(ev []model.Evidence) int {
	if len(ev) > 0 {
		return ev[0].EndLine
	}
	return 0
}

// responsesTextFormat is the Responses-API shape of the same JSON schema.
func responsesTextFormat() map[string]any {
	schema := cardPatchSchema["json_schema"].(map[string]any)
	return map[string]any{
		"type":   "json_schema",
		"name":   schema["name"],
		"strict": schema["strict"],
		"schema": schema["schema"],
	}
}

func decodeCardPatch(text string) (*cardPatch, error) {
	raw := extractJSONObject(text)
	if raw == "" {
		return nil, errors.New("repowiki: semantic response contains no JSON object")
	}
	var p cardPatch
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, fmt.Errorf("repowiki: decode semantic patch: %w", err)
	}
	p.Summary = strings.TrimSpace(p.Summary)
	if p.Summary == "" {
		return nil, errors.New("repowiki: semantic patch has empty summary")
	}
	return &p, nil
}

// extractJSONObject tolerates markdown fences and surrounding prose, which is
// what a "prompt" (non-native structured output) model typically returns.
func extractJSONObject(text string) string {
	s := strings.TrimSpace(text)
	if i := strings.Index(s, "```"); i >= 0 {
		s = s[i+3:]
		if nl := strings.IndexByte(s, '\n'); nl >= 0 {
			s = s[nl+1:]
		}
		if j := strings.Index(s, "```"); j >= 0 {
			s = s[:j]
		}
		s = strings.TrimSpace(s)
	}
	start := strings.IndexByte(s, '{')
	if start < 0 {
		return ""
	}
	depth, inString, escaped := 0, false, false
	for i := start; i < len(s); i++ {
		ch := s[i]
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inString = false
			}
			continue
		}
		switch ch {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return s[start : i+1]
			}
		}
	}
	return ""
}

func applyPatch(c *model.Card, p cardPatch) {
	body, err := cards.LoadBody(*c)
	if err != nil {
		body = model.CardBody{ID: c.ID, Type: c.Type, Title: c.Title, Evidence: c.Evidence}
	}
	body.Summary = clipRunes(p.Summary, 600)
	if len(p.Responsibilities) > 0 {
		body.Responsibilities = clipStrings(p.Responsibilities, 8, 200)
	}
	if len(p.Constraints) > 0 {
		body.Constraints = clipStrings(p.Constraints, 8, 200)
	}
	body.Engine = SemanticStageVersion
	// Confidence stays at the structural level (exact|partial|overview). The
	// plan's enum has no "semantic" value, and LLM prose cannot upgrade facts.
	// Evidence is intentionally NOT touched: it came from the structural pass
	// and was validated against the real source files.
	if b, err := json.Marshal(body); err == nil {
		c.BodyJSON = string(b)
	}
	c.Summary = body.Summary
	c.Engine = SemanticStageVersion
	c.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	// Re-segment so the enriched prose is searchable with the same CJK rules.
	c.SearchText = index.Segment(strings.Join([]string{
		c.Title, body.Summary,
		strings.Join(body.Responsibilities, " "),
		strings.Join(body.Constraints, " "),
		strings.Join(body.Dependencies, " "),
	}, " \n "))
}

func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

func clipStrings(in []string, count, width int) []string {
	if len(in) > count {
		in = in[:count]
	}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if t := strings.TrimSpace(clipRunes(s, width)); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// estimateUSD is a deliberately conservative, fixed price used only for the
// budget gate and the ledger; it is not a billing source of truth.
func estimateUSD(inTokens, outTokens int) float64 {
	return float64(inTokens)*0.000003 + float64(outTokens)*0.000015
}

// updateSemanticCards writes the enriched text back into the current build
// generation. FTS is rebuilt by CommitBuild after this call, so no separate
// index maintenance is needed here.
func updateSemanticCards(s *store.Store, buildID int64, built []model.Card) error {
	stmt, err := s.DB().Prepare(`UPDATE cards SET summary=?, body_json=?, search_text=?,
		engine=?, confidence=?, updated_at=? WHERE build_id=? AND id=?`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, c := range built {
		if _, err := stmt.Exec(c.Summary, c.BodyJSON, c.SearchText,
			c.Engine, c.Confidence, c.UpdatedAt, buildID, c.ID); err != nil {
			return err
		}
	}
	return nil
}
