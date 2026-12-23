package runtime

import (
	"context"
	"testing"

	"github.com/smallnest/pigo/internal/agentcore"
	"github.com/smallnest/pigo/internal/provider"
)

// captureStream records the StreamConfig the runtime hands to the provider.
func captureStream(seen *provider.StreamConfig, final agentcore.AssistantMessage) provider.StreamFn {
	return func(ctx context.Context, model string, llm provider.LlmContext, cfg provider.StreamConfig) (*provider.AssistantMessageEventStream, error) {
		*seen = cfg
		return fakeStream([]provider.AssistantMessageEvent{
			provider.StreamStartEvent{Partial: final},
			provider.StreamDoneEvent{Message: final},
		})(ctx, model, llm, cfg)
	}
}

func newLoopCtx() *agentcore.AgentContext {
	return &agentcore.AgentContext{
		Messages: agentcore.MessageList{agentcore.UserMessage{RoleField: agentcore.RoleUser}},
	}
}

func newFinalMessage() agentcore.AssistantMessage {
	return agentcore.AssistantMessage{
		RoleField:  agentcore.RoleAssistant,
		StopReason: agentcore.StopReasonEndTurn,
	}
}

// TestStreamResponseStampsPromptCacheKey pins two guarantees at once: the session
// id reaches the provider as prompt_cache_key, and the caller's shared Extra map
// is never mutated — later runs and other sessions must not inherit one
// session's cache key.
func TestStreamResponseStampsPromptCacheKey(t *testing.T) {
	shared := map[string]any{"temperature": 0.2}
	var seen provider.StreamConfig
	cfg := LoopConfig{
		Model:    "fake",
		CacheKey: "sess-42",
		Extra:    shared,
		Stream:   captureStream(&seen, newFinalMessage()),
	}

	runStream(t, newLoopCtx(), cfg)

	if got := seen.Extra["prompt_cache_key"]; got != "sess-42" {
		t.Fatalf("prompt_cache_key = %v, want sess-42", got)
	}
	if got := seen.Extra["temperature"]; got != 0.2 {
		t.Fatalf("temperature = %v, want 0.2 (the copy must keep caller extras)", got)
	}
	if _, leaked := shared["prompt_cache_key"]; leaked {
		t.Fatal("shared Extra map was mutated by the cache key")
	}
}

// TestStreamResponseHonorsCallerPromptCacheKey: an explicit key wins over the
// session id so a caller can pin its own cache namespace.
func TestStreamResponseHonorsCallerPromptCacheKey(t *testing.T) {
	var seen provider.StreamConfig
	cfg := LoopConfig{
		Model:    "fake",
		CacheKey: "sess-42",
		Extra:    map[string]any{"prompt_cache_key": "caller-key"},
		Stream:   captureStream(&seen, newFinalMessage()),
	}

	runStream(t, newLoopCtx(), cfg)

	if got := seen.Extra["prompt_cache_key"]; got != "caller-key" {
		t.Fatalf("prompt_cache_key = %v, want caller-key", got)
	}
}

// TestStreamResponseOmitsPromptCacheKeyWithoutSession keeps one-shot runs on
// their previous wire shape.
func TestStreamResponseOmitsPromptCacheKeyWithoutSession(t *testing.T) {
	var seen provider.StreamConfig
	cfg := LoopConfig{
		Model:  "fake",
		Stream: captureStream(&seen, newFinalMessage()),
	}

	runStream(t, newLoopCtx(), cfg)

	if _, has := seen.Extra["prompt_cache_key"]; has {
		t.Fatal("prompt_cache_key must be absent when no session id is set")
	}
}
