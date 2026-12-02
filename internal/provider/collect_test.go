package provider

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/smallnest/pigo/internal/agentcore"
)

func TestCollectStreamAggregatesFinalMessage(t *testing.T) {
	ctx := context.Background()
	stream := NewAssistantMessageEventStream(8)

	partial := agentcore.AssistantMessage{
		Content: agentcore.ContentList{
			agentcore.TextContent{Type: "text", Text: "partial "},
		},
	}
	final := agentcore.AssistantMessage{
		Content: agentcore.ContentList{
			agentcore.ThinkingContent{Type: "thinking", Thinking: "reason"},
			agentcore.TextContent{Type: "text", Text: "hello "},
			agentcore.TextContent{Type: "text", Text: "world"},
			agentcore.ToolCallContent{
				Type: "toolCall", ID: "c1", Name: "lookup",
				Arguments: json.RawMessage(`{"q":"x"}`),
			},
		},
		StopReason: "stop",
		Usage:      &agentcore.Usage{InputTokens: 11, OutputTokens: 7},
	}
	for _, event := range []AssistantMessageEvent{
		StreamStartEvent{Partial: agentcore.AssistantMessage{}},
		StreamTextEvent{Partial: partial},
		StreamDoneEvent{Message: final},
	} {
		if err := stream.Emit(ctx, event); err != nil {
			t.Fatal(err)
		}
	}
	stream.Close()

	got, err := CollectStream(ctx, stream)
	if err != nil {
		t.Fatal(err)
	}
	if got.Text != "hello world" {
		t.Fatalf("Text = %q, want final aggregated text (not the delta)", got.Text)
	}
	if got.Thinking != "reason" {
		t.Fatalf("Thinking = %q", got.Thinking)
	}
	if len(got.ToolCalls) != 1 || got.ToolCalls[0].Name != "lookup" {
		t.Fatalf("ToolCalls = %+v", got.ToolCalls)
	}
	if got.Usage == nil || got.Usage.InputTokens != 11 || got.Usage.OutputTokens != 7 {
		t.Fatalf("Usage = %+v", got.Usage)
	}
	if got.StopReason != "stop" || got.ErrorMessage != "" {
		t.Fatalf("StopReason=%q ErrorMessage=%q", got.StopReason, got.ErrorMessage)
	}
}

func TestCollectStreamCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	stream := NewAssistantMessageEventStream(1)
	cancel()
	if _, err := CollectStream(ctx, stream); err == nil {
		t.Fatal("cancelled context must be reported")
	}
	stream.Close()
}

func TestCollectStreamKeepsLastPartialWithoutResult(t *testing.T) {
	ctx := context.Background()
	stream := NewAssistantMessageEventStream(2)
	partial := agentcore.AssistantMessage{
		Content: agentcore.ContentList{agentcore.TextContent{Type: "text", Text: "truncated"}},
	}
	if err := stream.Emit(ctx, StreamTextEvent{Partial: partial}); err != nil {
		t.Fatal(err)
	}
	stream.Close()
	got, err := CollectStream(ctx, stream)
	if err != nil {
		t.Fatal(err)
	}
	if got.Text != "truncated" {
		t.Fatalf("Text = %q, want the last partial fallback", got.Text)
	}
}
