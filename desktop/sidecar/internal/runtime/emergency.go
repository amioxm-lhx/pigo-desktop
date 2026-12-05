package runtime

import (
	"context"
	"fmt"
	"unicode/utf8"

	"github.com/smallnest/pigo/internal/agentcore"
	"github.com/smallnest/pigo/internal/compaction"
	"github.com/smallnest/pigo/internal/provider"
)

// Emergency trim is the last line of defense for a request the provider
// rejected as too large. Summary compaction gets the first chance (it models
// the window); when it fails or still leaves the request over the window, this
// pass shortens long text in the outgoing request before the retry.
//
// The pass is deliberately conservative:
//   - it never removes a message, so the tool-call → tool-result ordering and
//     every ToolCallID pairing stay intact
//   - it only rewrites text blocks; tool-call arguments, image and thinking
//     blocks are untouched
//   - it never shortens the newest user message or a compaction checkpoint,
//     because those carry the instruction the turn is about to act on and the
//     only durable history left. The recent tail is also never halved; only an
//     oversized tool result sitting inside it is capped (head + marker + tail),
//     which is the same treatment older results get
//   - it rewrites the request copy only (llm.Messages), never the live
//     agentCtx or the persisted transcript: the UI keeps the full output and a
//     reconstructed runtime starts from the real history
const (
	emergencyTrimWindowPercent = 95
	emergencyTrimTargetPercent = 80
	// emergencyTrimProtectTail is how many trailing messages always survive
	// verbatim (the active instruction and the exchange around it).
	emergencyTrimProtectTail = 5
	// emergencyTrimToolResultBytes is what an old tool result is shortened to
	// (head + marker + tail).
	emergencyTrimToolResultBytes = 8_000
	// emergencyTrimMinTextBytes is the smallest text block worth halving; below
	// it the marker costs as much as the content it replaces.
	emergencyTrimMinTextBytes = 1_024
	// emergencyTrimRounds bounds the progressive halving of older assistant and
	// user text when tool results alone are not enough.
	emergencyTrimRounds = 6
)

// emergencyTrim shortens long text in llm.Messages when the request is over
// the window. force skips the 95%-of-window check for the caller that already
// saw the provider reject the request as too large. It returns the estimate
// before and after, and whether anything changed.
func (s *Session) emergencyTrim(ctx context.Context, llm *provider.LlmContext, force bool) (int, int, bool) {
	if llm == nil || ctx.Err() != nil || len(llm.Messages) == 0 {
		return 0, 0, false
	}
	s.mu.Lock()
	window := s.model.ContextWindow
	s.mu.Unlock()

	before := estimateAllTokens(llm.Messages)
	if !force && (window <= 0 || before*100 < window*emergencyTrimWindowPercent) {
		return before, before, false
	}

	target := 0
	if window > 0 {
		target = window * emergencyTrimTargetPercent / 100
	}
	if target <= 0 || target >= before {
		target = before / 2
	}
	if target <= 0 {
		return before, before, false
	}

	trimmed, changed := trimMessagesForEmergency(llm.Messages, target)
	if !changed {
		return before, before, false
	}
	after := estimateAllTokens(trimmed)
	if after >= before {
		return before, before, false
	}
	llm.Messages = trimmed
	logf(s.logger, "session %s: emergency trim reduced the request from %d to %d tokens (window %d, forced %v)",
		s.sessionID, before, after, window, force)
	return before, after, true
}

// estimateAllTokens sums the heuristic estimate over every message. Unlike
// compaction.EstimateContextTokens it does not prefer the last reported usage
// block: that block is a snapshot from before the rewrite, so it would hide the
// effect of trimming text that follows it.
func estimateAllTokens(msgs agentcore.MessageList) int {
	total := 0
	for _, msg := range msgs {
		total += compaction.EstimateTokens(msg)
	}
	return total
}

// trimMessagesForEmergency copies msgs, caps oversized tool results first,
// then halves remaining large prose until the estimate reaches target or no
// message can shrink further.
func trimMessagesForEmergency(msgs agentcore.MessageList, target int) (agentcore.MessageList, bool) {
	out := make(agentcore.MessageList, len(msgs))
	copy(out, msgs)
	// Phase 1 only spares the checkpoint and the newest user message: an
	// oversized tool result is worth capping even inside the recent tail.
	capProtected := contentProtectedIndexes(msgs)
	changed := false

	for i, msg := range out {
		if capProtected[i] {
			continue
		}
		result, ok := msg.(agentcore.ToolResultMessage)
		if !ok {
			continue
		}
		if content, did := shrinkTextBlocks(result.Content, emergencyTrimToolResultBytes); did {
			result.Content = content
			out[i] = result
			changed = true
		}
	}
	if estimateAllTokens(out) <= target {
		return out, changed
	}

	// Phase 2 halves prose outside the recent tail so the active exchange keeps
	// its wording.
	protected := protectedMessageIndexes(msgs)
	for round := 0; round < emergencyTrimRounds && estimateAllTokens(out) > target; round++ {
		progressed := false
		for i := range out {
			if protected[i] {
				continue
			}
			if halveMessageText(out, i) {
				progressed = true
			}
		}
		if !progressed {
			break
		}
		changed = true
	}
	return out, changed
}

// contentProtectedIndexes marks the messages no trim may ever rewrite:
// compaction checkpoints and the newest user message.
func contentProtectedIndexes(msgs agentcore.MessageList) []bool {
	protected := make([]bool, len(msgs))
	for i, msg := range msgs {
		if msg.Role() == agentcore.RoleCompaction {
			protected[i] = true
		}
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role() == agentcore.RoleUser {
			protected[i] = true
			break
		}
	}
	return protected
}

// protectedMessageIndexes additionally marks the trailing window the prose
// halving must leave verbatim.
func protectedMessageIndexes(msgs agentcore.MessageList) []bool {
	protected := contentProtectedIndexes(msgs)
	start := len(msgs) - emergencyTrimProtectTail
	if start < 0 {
		start = 0
	}
	for i := start; i < len(msgs); i++ {
		protected[i] = true
	}
	return protected
}

// shrinkTextBlocks caps each text block at budget, leaving other blocks as-is.
func shrinkTextBlocks(content agentcore.ContentList, budget int) (agentcore.ContentList, bool) {
	changed := false
	out := make(agentcore.ContentList, len(content))
	for i, block := range content {
		text, ok := block.(agentcore.TextContent)
		if !ok || len(text.Text) <= budget {
			out[i] = block
			continue
		}
		text.Text = headTailTrim(text.Text, budget)
		out[i] = text
		changed = true
	}
	return out, changed
}

// halveMessageText halves every large text block in one user/assistant
// message. Tool-call, image and thinking blocks are left alone.
func halveMessageText(msgs agentcore.MessageList, index int) bool {
	switch msg := msgs[index].(type) {
	case agentcore.AssistantMessage:
		content, changed := halveTextBlocks(msg.Content)
		if !changed {
			return false
		}
		msg.Content = content
		msgs[index] = msg
		return true
	case agentcore.UserMessage:
		content, changed := halveTextBlocks(msg.Content)
		if !changed {
			return false
		}
		msg.Content = content
		msgs[index] = msg
		return true
	}
	return false
}

func halveTextBlocks(content agentcore.ContentList) (agentcore.ContentList, bool) {
	changed := false
	out := make(agentcore.ContentList, len(content))
	for i, block := range content {
		text, ok := block.(agentcore.TextContent)
		if !ok || len(text.Text) < 2*emergencyTrimMinTextBytes {
			out[i] = block
			continue
		}
		budget := len(text.Text) / 2
		if budget < emergencyTrimMinTextBytes {
			budget = emergencyTrimMinTextBytes
		}
		text.Text = headTailTrim(text.Text, budget)
		out[i] = text
		changed = true
	}
	return out, changed
}

// headTailTrim keeps a head and a tail of s within budget bytes, joined by a
// marker naming how much was dropped. Cut points stay on rune boundaries.
func headTailTrim(s string, budget int) string {
	if budget <= 0 || len(s) <= budget {
		return s
	}
	headBudget := budget / 2
	tailBudget := budget - headBudget
	head := utf8Prefix(s, headBudget)
	tail := utf8Suffix(s, tailBudget)
	removed := len(s) - len(head) - len(tail)
	if removed <= 0 {
		return s
	}
	return head + fmt.Sprintf("\n[truncated %d bytes]\n", removed) + tail
}

// utf8Suffix returns at most n trailing bytes of s without splitting a rune.
func utf8Suffix(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	cut := len(s) - n
	for cut < len(s) && !utf8.RuneStart(s[cut]) {
		cut++
	}
	return s[cut:]
}
