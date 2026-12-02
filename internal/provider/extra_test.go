package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/smallnest/pigo/internal/agentcore"
)

func extraMessages() agentcore.MessageList {
	return agentcore.MessageList{
		agentcore.UserMessage{
			RoleField: agentcore.RoleUser,
			Content:   agentcore.ContentList{agentcore.NewTextContent("hi")},
		},
	}
}

// The three protocol drivers must forward their structured-output knob from
// StreamConfig.Extra to the exact wire field (plan §12 P1 / §13 契约测试).
func TestOpenAICompatibleForwardsResponseFormat(t *testing.T) {
	cs := newCaptureServer(t, openaiToolCallSSE)
	p := NewOpenAICompatibleProvider(cs.srv.URL, []Model{{Provider: "openai", ID: "m"}})
	schema := map[string]any{
		"type": "json_schema",
		"json_schema": map[string]any{
			"name":   "repo_card",
			"strict": true,
			"schema": map[string]any{"type": "object"},
		},
	}
	stream, err := p.StreamCompletion(context.Background(), CompletionRequest{
		Model:   "m",
		Context: LlmContext{Messages: extraMessages()},
		Config: StreamConfig{
			APIKey: "sk-test",
			Extra:  map[string]any{"response_format": schema},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	drainStream(t, stream)

	got, ok := cs.body["response_format"].(map[string]any)
	if !ok || got["type"] != "json_schema" {
		t.Fatalf("response_format missing from request body: %v", cs.body["response_format"])
	}
	nested, _ := got["json_schema"].(map[string]any)
	if nested["name"] != "repo_card" {
		t.Fatalf("json_schema name lost: %v", nested)
	}
}

func TestOpenAICompatibleLeavesBodyUnchangedWithoutExtra(t *testing.T) {
	cs := newCaptureServer(t, openaiToolCallSSE)
	p := NewOpenAICompatibleProvider(cs.srv.URL, []Model{{Provider: "openai", ID: "m"}})
	stream, err := p.StreamCompletion(context.Background(), CompletionRequest{
		Model:   "m",
		Context: LlmContext{Messages: extraMessages()},
		Config:  StreamConfig{APIKey: "sk-test"},
	})
	if err != nil {
		t.Fatal(err)
	}
	drainStream(t, stream)
	if _, ok := cs.body["response_format"]; ok {
		t.Fatal("response_format must be absent when Extra is empty")
	}
}

func TestAnthropicForwardsToolChoice(t *testing.T) {
	cs := newCaptureServer(t, anthropicToolUseSSE)
	p := NewAnthropicProvider(cs.srv.URL, []Model{{Provider: "anthropic", ID: "m"}})
	choice := map[string]any{"type": "tool", "name": "emit_repo_card"}
	stream, err := p.StreamCompletion(context.Background(), CompletionRequest{
		Model:   "m",
		Context: LlmContext{Messages: extraMessages()},
		Config: StreamConfig{
			APIKey: "sk-test",
			Extra:  map[string]any{"tool_choice": choice},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	drainStream(t, stream)
	got, ok := cs.body["tool_choice"].(map[string]any)
	if !ok || got["type"] != "tool" || got["name"] != "emit_repo_card" {
		t.Fatalf("tool_choice missing from Anthropic body: %v", cs.body["tool_choice"])
	}
}

func TestResponsesForwardsTextFormat(t *testing.T) {
	var captured map[string]any
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &captured)
		return sseResponse(completedFrame("ok", "resp_1", "m", 1, 1)), nil
	})
	d := newResponsesTestDriver("https://example.test", rt)
	format := map[string]any{"type": "json_schema", "name": "repo_card"}
	stream, err := d.StreamCompletion(context.Background(), CompletionRequest{
		Model:   "m",
		Context: LlmContext{Messages: extraMessages()},
		Config: StreamConfig{
			APIKey: "sk-test",
			Extra:  map[string]any{"response_format": format},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	drainStream(t, stream)
	text, ok := captured["text"].(map[string]any)
	if !ok {
		t.Fatalf("Responses body has no text object: %v", captured)
	}
	got, ok := text["format"].(map[string]any)
	if !ok || got["name"] != "repo_card" {
		t.Fatalf("text.format missing from Responses body: %v", text)
	}
}
