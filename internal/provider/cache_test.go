package provider

import (
	"encoding/json"
	"testing"

	"github.com/smallnest/pigo/internal/agentcore"
)

// doneUsage returns the usage carried by the terminal StreamDoneEvent.
func doneUsage(t *testing.T, events []StreamEvent) *agentcore.Usage {
	t.Helper()
	for _, ev := range events {
		if done, ok := ev.(StreamDoneEvent); ok {
			if done.Message.Usage == nil {
				t.Fatalf("done message carries no usage")
			}
			return done.Message.Usage
		}
	}
	t.Fatalf("no StreamDoneEvent among %d events", len(events))
	return nil
}

func TestOpenAIDecoderReadsCachedPromptTokens(t *testing.T) {
	d := NewOpenAIDecoder()
	payload := `{"id":"c1","model":"gpt-4o","choices":[{"index":0,"finish_reason":"stop"}],` +
		`"usage":{"prompt_tokens":100,"completion_tokens":7,` +
		`"prompt_tokens_details":{"cached_tokens":80}}}`
	if _, err := d.Decode([]byte(payload)); err != nil {
		t.Fatalf("Decode: %v", err)
	}
	usage := d.partial().Usage
	if usage == nil {
		t.Fatal("decoder produced no usage")
	}
	// InputTokens stays the provider's total prompt; the cached subset rides in
	// CacheReadTokens so the sidecar can convert it once at the protocol boundary.
	if usage.InputTokens != 100 || usage.CacheReadTokens != 80 || usage.OutputTokens != 7 {
		t.Fatalf("usage = %+v, want input=100 cacheRead=80 output=7", *usage)
	}
}

func TestOpenAIDecoderReadsDeepSeekCacheHitTokens(t *testing.T) {
	d := NewOpenAIDecoder()
	payload := `{"id":"c1","model":"deepseek-chat","choices":[{"index":0,"finish_reason":"stop"}],` +
		`"usage":{"prompt_tokens":100,"completion_tokens":7,"prompt_cache_hit_tokens":64}}`
	if _, err := d.Decode([]byte(payload)); err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if usage := d.partial().Usage; usage == nil || usage.CacheReadTokens != 64 {
		t.Fatalf("usage = %+v, want cacheRead=64 (prompt_cache_hit_tokens)", usage)
	}
}

func TestAnthropicDecoderFoldsCacheIntoInputTokens(t *testing.T) {
	d := NewAnthropicDecoder()
	start := `{"type":"message_start","message":{"id":"m1","model":"claude-3",` +
		`"usage":{"input_tokens":12,"output_tokens":0,"cache_read_input_tokens":400,` +
		`"cache_creation_input_tokens":50}}}`
	if _, err := d.Decode([]byte(start)); err != nil {
		t.Fatalf("Decode start: %v", err)
	}
	events, err := d.Decode([]byte(`{"type":"message_stop"}`))
	if err != nil {
		t.Fatalf("Decode stop: %v", err)
	}
	usage := doneUsage(t, events)
	// 462 = 12 uncached + 400 cache read + 50 cache write: Anthropic reports the
	// three counters separately, and Usage.InputTokens is the whole prompt.
	if usage.InputTokens != 462 || usage.CacheReadTokens != 400 || usage.CacheWriteTokens != 50 {
		t.Fatalf("usage = %+v, want input=462 cacheRead=400 cacheWrite=50", *usage)
	}
}

func TestAnthropicSystemBlockCarriesCacheControl(t *testing.T) {
	blocks, ok := anthropicSystemBlock("sys").([]map[string]any)
	if !ok || len(blocks) != 1 {
		t.Fatalf("system block = %v, want one-block array", anthropicSystemBlock("sys"))
	}
	if blocks[0]["type"] != "text" || blocks[0]["text"] != "sys" {
		t.Fatalf("block = %v, want text 'sys'", blocks[0])
	}
	cc, _ := blocks[0]["cache_control"].(map[string]string)
	if cc["type"] != "ephemeral" {
		t.Fatalf("cache_control = %v, want ephemeral", blocks[0]["cache_control"])
	}
}

func TestApplyAnthropicCacheControlMarksLastMessageAndTool(t *testing.T) {
	msgs := []map[string]any{
		{"role": "user", "content": "first"},
		{"role": "user", "content": "second"},
	}
	tools := []map[string]any{{"name": "a"}, {"name": "b"}}
	applyAnthropicCacheControl(msgs, tools)

	if _, stillString := msgs[0]["content"].(string); !stillString {
		t.Fatal("earlier messages must stay untouched")
	}
	blocks, ok := msgs[1]["content"].([]map[string]any)
	if !ok || len(blocks) != 1 {
		t.Fatalf("last message content = %v, want one text block", msgs[1]["content"])
	}
	if blocks[0]["text"] != "second" {
		t.Fatalf("last block text = %v, want 'second'", blocks[0]["text"])
	}
	if cc, _ := blocks[0]["cache_control"].(map[string]string); cc["type"] != "ephemeral" {
		t.Fatalf("message cache_control = %v, want ephemeral", blocks[0]["cache_control"])
	}
	if cc, _ := tools[1]["cache_control"].(map[string]string); cc["type"] != "ephemeral" {
		t.Fatalf("last tool cache_control = %v, want ephemeral", tools[1]["cache_control"])
	}
	if _, has := tools[0]["cache_control"]; has {
		t.Fatal("only the last tool may carry the marker")
	}
}

func TestApplyAnthropicCacheControlSkipsRedactedThinking(t *testing.T) {
	msgs := []map[string]any{{
		"role": "assistant",
		"content": []map[string]any{
			{"type": "text", "text": "x"},
			{"type": "redacted_thinking", "data": "opaque"},
		},
	}}
	applyAnthropicCacheControl(msgs, nil)
	for _, block := range msgs[0]["content"].([]map[string]any) {
		if _, has := block["cache_control"]; has {
			t.Fatalf("block %v must not carry the marker", block)
		}
	}
}

func TestEncodeOpenAIRequestSendsPromptCacheKeyOnlyWhenAsked(t *testing.T) {
	newReq := func(extra map[string]any) CompletionRequest {
		return CompletionRequest{
			Model: "gpt-4o",
			Context: LlmContext{
				Messages: agentcore.MessageList{agentcore.UserMessage{
					RoleField: agentcore.RoleUser,
					Content:   agentcore.ContentList{agentcore.NewTextContent("hi")},
				}},
			},
			Config: StreamConfig{Extra: extra},
		}
	}

	body, err := encodeOpenAIRequest(newReq(map[string]any{"prompt_cache_key": "sess-1"}))
	if err != nil {
		t.Fatalf("encodeOpenAIRequest: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got["prompt_cache_key"] != "sess-1" {
		t.Fatalf("prompt_cache_key = %v, want sess-1", got["prompt_cache_key"])
	}

	// No session id (CLI one-shots, tests) keeps the field off the wire so
	// gateways that reject unknown fields are unaffected.
	body, err = encodeOpenAIRequest(newReq(nil))
	if err != nil {
		t.Fatalf("encodeOpenAIRequest: %v", err)
	}
	got = nil
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if _, has := got["prompt_cache_key"]; has {
		t.Fatal("prompt_cache_key must be omitted when Extra carries none")
	}
}

func TestPromptCacheKeyForIgnoresNonString(t *testing.T) {
	req := CompletionRequest{Config: StreamConfig{Extra: map[string]any{"prompt_cache_key": 7}}}
	if got := promptCacheKeyFor(req); got != "" {
		t.Fatalf("promptCacheKeyFor = %q, want empty", got)
	}
	if got := promptCacheKeyFor(CompletionRequest{}); got != "" {
		t.Fatalf("promptCacheKeyFor(nil extra) = %q, want empty", got)
	}
}
