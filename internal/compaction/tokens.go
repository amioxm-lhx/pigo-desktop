// Package compaction implements context-window token accounting and the
// decision of when a long session must be compacted, mirroring pi's
// harness/compaction/compaction.ts.
//
// This file (US-001) covers the token side: estimating a message's token
// footprint from a character heuristic, deriving the current context-token
// usage (preferring provider-reported Usage over estimation), and the
// ShouldCompact threshold check. Cut-point finding (US-002) and summarization
// (US-003) live in sibling files.
package compaction

import (
	"encoding/json"
	"unicode"

	"github.com/smallnest/pigo/internal/agentcore"
)

// CompactionSettings holds the thresholds and retention knobs for compaction,
// mirroring pi's CompactionSettings.
type CompactionSettings struct {
	// Enabled gates automatic compaction decisions.
	Enabled bool
	// ReserveTokens is reserved for the summary prompt and its output; the
	// effective usable window is contextWindow - ReserveTokens.
	ReserveTokens int
	// KeepRecentTokens is the approximate recent-context token budget to retain
	// after compaction (consumed by FindCutPoint in US-002).
	KeepRecentTokens int
}

// DefaultCompactionSettings matches pi's DEFAULT_COMPACTION_SETTINGS.
var DefaultCompactionSettings = CompactionSettings{
	Enabled:          true,
	ReserveTokens:    16384,
	KeepRecentTokens: 20000,
}

// SettingsForWindow derives compaction thresholds that stay meaningful for both
// tiny and large model windows. The defaults assume a real window; a small one
// must not leave a negative usable budget or a retained tail larger than the
// whole window. This is the single implementation of that derivation: the
// desktop sidecar asks for it per model window instead of keeping its own copy
// (audit R5), and the CLI keeps DefaultCompactionSettings when the window it
// resolved is a real one.
func SettingsForWindow(contextWindow int) CompactionSettings {
	if contextWindow <= 0 {
		return CompactionSettings{}
	}
	reserve := contextWindow / 2
	if reserve > DefaultCompactionSettings.ReserveTokens {
		reserve = DefaultCompactionSettings.ReserveTokens
	}
	if reserve < 1 {
		reserve = 1
	}
	usable := contextWindow - reserve
	if usable < 1 {
		usable = 1
	}
	keep := usable / 3
	if keep > DefaultCompactionSettings.KeepRecentTokens {
		keep = DefaultCompactionSettings.KeepRecentTokens
	}
	if keep < 1 {
		keep = 1
	}
	return CompactionSettings{
		Enabled:          true,
		ReserveTokens:    reserve,
		KeepRecentTokens: keep,
	}
}

// estimatedImageChars is the fixed character budget attributed to an image
// block, matching pi's ESTIMATED_IMAGE_CHARS.
const estimatedImageChars = 4800

// charsPerToken is the conservative characters-per-token divisor pi uses.
const charsPerToken = 4

// EstimatorVersion names the weighted-rune token estimator. Live Compact stores
// it with its stats so stale token figures can be recomputed after upgrades
// without discarding still-valid cards.
const EstimatorVersion = "weighted-rune-v1"

// Per-rune weights in "character" units (divided by charsPerToken). ASCII text
// keeps the historical 4 chars per token; CJK/kana/hangul cost 6 (1.5 tokens
// per rune, a conservative Chinese estimate); other non-ASCII runes (emoji,
// accented letters, etc.) cost 2 (0.5 tokens per rune).
const (
	asciiRuneWeight = 1
	otherRuneWeight = 2
	cjkRuneWeight   = 6
)

// ceilDiv returns ceil(a / b) for non-negative a and positive b.
func ceilDiv(a, b int) int {
	if a <= 0 {
		return 0
	}
	return (a + b - 1) / b
}

// isCJKRune reports whether r belongs to the scripts whose tokenizers treat a
// rune as roughly a whole token or more: Han, Hangul, kana, and the CJK
// punctuation/fullwidth blocks that travel with them.
func isCJKRune(r rune) bool {
	if unicode.In(r, unicode.Han, unicode.Hangul, unicode.Hiragana, unicode.Katakana) {
		return true
	}
	switch {
	case r >= 0x1100 && r <= 0x11ff, // Hangul Jamo
		r >= 0x3000 && r <= 0x303f, // CJK symbols and punctuation
		r >= 0x31c0 && r <= 0x31ff, // CJK strokes / katakana extensions
		r >= 0xfe30 && r <= 0xfe4f, // CJK compatibility forms
		r >= 0xff00 && r <= 0xffef: // halfwidth/fullwidth forms
		return true
	}
	return false
}

// runeWeight returns the weighted character cost of one rune.
func runeWeight(r rune) int {
	if r < 0x80 {
		return asciiRuneWeight
	}
	if isCJKRune(r) {
		return cjkRuneWeight
	}
	return otherRuneWeight
}

// weightedRuneCount returns the weighted character footprint of text.
func weightedRuneCount(text string) int {
	total := 0
	for _, r := range text {
		total += runeWeight(r)
	}
	return total
}

// EstimateTextTokens is the single weighted-rune token estimate for a plain
// string. Every context-accounting site (messages, compaction summaries, Live
// Compact sizes and cards) routes through this helper.
func EstimateTextTokens(text string) int {
	return ceilDiv(weightedRuneCount(text), charsPerToken)
}

// RuneLimitForPrefix returns the number of leading runes of text whose weighted
// footprint fits within tokens. It converts a token budget into a rune limit
// using the same weights as EstimateTextTokens, so callers never re-derive
// their own scale.
func RuneLimitForPrefix(text string, tokens int) int {
	if tokens <= 0 {
		return 0
	}
	budget := tokens * charsPerToken
	used, count := 0, 0
	for _, r := range text {
		weight := runeWeight(r)
		if used+weight > budget {
			break
		}
		used += weight
		count++
	}
	return count
}

// RuneLimitForSuffix is the mirror of RuneLimitForPrefix for the tail of text.
func RuneLimitForSuffix(text string, tokens int) int {
	if tokens <= 0 {
		return 0
	}
	budget := tokens * charsPerToken
	runes := []rune(text)
	used, count := 0, 0
	for i := len(runes) - 1; i >= 0; i-- {
		weight := runeWeight(runes[i])
		if used+weight > budget {
			break
		}
		used += weight
		count++
	}
	return count
}

// contentListChars sums the weighted character footprint of a content list,
// counting text/thinking/toolCall blocks by their weighted rune count and each
// image block as a fixed estimatedImageChars, mirroring pi's
// estimateTextAndImageContentChars plus its assistant-block handling.
func contentListChars(content agentcore.ContentList) int {
	chars := 0
	for _, block := range content {
		switch c := block.(type) {
		case agentcore.TextContent:
			chars += weightedRuneCount(c.Text)
		case agentcore.ThinkingContent:
			chars += weightedRuneCount(c.Thinking)
		case agentcore.ToolCallContent:
			// name + serialized arguments, matching pi's toolCall accounting.
			chars += weightedRuneCount(c.Name)
			if len(c.Arguments) > 0 {
				chars += weightedRuneCount(string(c.Arguments))
			} else {
				// nil/empty RawMessage serializes to "null" downstream.
				b, _ := json.Marshal(json.RawMessage(c.Arguments))
				chars += weightedRuneCount(string(b))
			}
		case agentcore.ImageContent:
			chars += estimatedImageChars
		}
	}
	return chars
}

// EstimateTokens returns a conservative token estimate for one message using
// the weighted-rune heuristic (ceil(weighted chars / 4)).
func EstimateTokens(msg agentcore.Message) int {
	switch m := msg.(type) {
	case agentcore.UserMessage:
		return ceilDiv(contentListChars(m.Content), charsPerToken)
	case agentcore.AssistantMessage:
		return ceilDiv(contentListChars(m.Content), charsPerToken)
	case agentcore.ToolResultMessage:
		return ceilDiv(contentListChars(m.Content), charsPerToken)
	case agentcore.CompactionMessage:
		// A compaction checkpoint replays as its summary text; estimate from it.
		return EstimateTextTokens(m.Summary)
	default:
		return 0
	}
}

// calculateContextTokens derives total context tokens from a provider usage
// block. pigo's Usage only reports input/output, so we sum them (pi additionally
// folds cache read/write, which pigo does not track).
func calculateContextTokens(u agentcore.Usage) int {
	return u.InputTokens + u.OutputTokens
}

// assistantUsage returns a usable Usage from an assistant message, skipping
// aborted/error responses and zero-token usage, mirroring pi's getAssistantUsage.
func assistantUsage(msg agentcore.Message) (agentcore.Usage, bool) {
	a, ok := msg.(agentcore.AssistantMessage)
	if !ok || a.Usage == nil {
		return agentcore.Usage{}, false
	}
	if a.StopReason == agentcore.StopReasonAborted || a.StopReason == agentcore.StopReasonError {
		return agentcore.Usage{}, false
	}
	if calculateContextTokens(*a.Usage) <= 0 {
		return agentcore.Usage{}, false
	}
	return *a.Usage, true
}

// ContextUsageEstimate reports the derived context-token usage for a message
// list, mirroring pi's ContextUsageEstimate.
type ContextUsageEstimate struct {
	// Tokens is the estimated total context tokens.
	Tokens int
	// UsageTokens is the tokens reported by the most recent assistant usage block.
	UsageTokens int
	// TrailingTokens is the estimated tokens after that usage block.
	TrailingTokens int
	// LastUsageIndex is the index of the message that provided usage, or -1 when
	// none exists.
	LastUsageIndex int
}

// EstimateContextTokens computes context-token usage for messages, preferring
// the most recent valid assistant Usage block and estimating only the messages
// that follow it. When no usage is available it estimates every message. This
// mirrors pi's estimateContextTokens.
func EstimateContextTokens(msgs []agentcore.Message) ContextUsageEstimate {
	lastIdx := -1
	var lastUsage agentcore.Usage
	for i := len(msgs) - 1; i >= 0; i-- {
		if u, ok := assistantUsage(msgs[i]); ok {
			lastIdx = i
			lastUsage = u
			break
		}
	}

	if lastIdx < 0 {
		estimated := 0
		for _, m := range msgs {
			estimated += EstimateTokens(m)
		}
		return ContextUsageEstimate{
			Tokens:         estimated,
			UsageTokens:    0,
			TrailingTokens: estimated,
			LastUsageIndex: -1,
		}
	}

	usageTokens := calculateContextTokens(lastUsage)
	trailing := 0
	for i := lastIdx + 1; i < len(msgs); i++ {
		trailing += EstimateTokens(msgs[i])
	}
	return ContextUsageEstimate{
		Tokens:         usageTokens + trailing,
		UsageTokens:    usageTokens,
		TrailingTokens: trailing,
		LastUsageIndex: lastIdx,
	}
}

// ShouldCompact reports whether context usage has exceeded the usable window,
// matching pi: contextTokens > contextWindow - reserveTokens. Disabled settings
// or a non-positive contextWindow (unknown) never trigger compaction.
func ShouldCompact(contextTokens, contextWindow int, settings CompactionSettings) bool {
	if !settings.Enabled {
		return false
	}
	if contextWindow <= 0 {
		return false
	}
	return contextTokens > contextWindow-settings.ReserveTokens
}
