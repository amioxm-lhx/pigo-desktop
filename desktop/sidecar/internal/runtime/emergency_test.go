package runtime

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/smallnest/pigo/internal/agentcore"
	"github.com/smallnest/pigo/internal/provider"
)

func emergencyTestSession(window int) *Session {
	return &Session{model: provider.Model{ContextWindow: window}}
}

func emergencyToolPair(id, text string) (agentcore.AssistantMessage, agentcore.ToolResultMessage) {
	call := agentcore.ToolCallContent{
		Type:      agentcore.ContentTypeToolCall,
		ID:        id,
		Name:      "Bash",
		Arguments: json.RawMessage(`{"cmd":"ls"}`),
	}
	return agentcore.AssistantMessage{
			RoleField:  agentcore.RoleAssistant,
			StopReason: agentcore.StopReasonToolUse,
			Content:    agentcore.ContentList{call},
		}, agentcore.ToolResultMessage{
			RoleField:  agentcore.RoleToolResult,
			ToolCallID: id,
			ToolName:   "Bash",
			Content:    agentcore.ContentList{agentcore.NewTextContent(text)},
		}
}

func TestEmergencyTrimShortensOldToolResultsAndKeepsTail(t *testing.T) {
	big := strings.Repeat("x", 40_000)
	summary := strings.Repeat("s", 20_000)
	msgs := agentcore.MessageList{
		agentcore.CompactionMessage{RoleField: agentcore.RoleCompaction, Summary: summary},
		agentcore.UserMessage{RoleField: agentcore.RoleUser, Content: agentcore.ContentList{agentcore.NewTextContent("hello")}},
	}
	for _, id := range []string{"a1", "a2", "a3", "a4"} {
		assistant, result := emergencyToolPair(id, big)
		msgs = append(msgs, assistant, result)
	}
	msgs = append(msgs,
		agentcore.AssistantMessage{RoleField: agentcore.RoleAssistant, StopReason: agentcore.StopReasonEndTurn,
			Content: agentcore.ContentList{agentcore.NewTextContent("done")}},
		agentcore.UserMessage{RoleField: agentcore.RoleUser, Content: agentcore.ContentList{agentcore.NewTextContent("next")}},
	)

	llm := &provider.LlmContext{Messages: msgs}
	session := emergencyTestSession(10_000)
	before, after, trimmed := session.emergencyTrim(context.Background(), llm, false)
	if !trimmed {
		t.Fatal("an over-window request must be trimmed")
	}
	if after >= before {
		t.Fatalf("trim must lower the estimate: before=%d after=%d", before, after)
	}
	if len(llm.Messages) != len(msgs) {
		t.Fatalf("trim dropped messages: %d -> %d", len(msgs), len(llm.Messages))
	}

	// Every oversized tool result is capped, including the one in the recent
	// tail; only the checkpoint and the newest user message are off limits.
	for _, idx := range []int{3, 5, 7, 9} {
		text := llm.Messages[idx].(agentcore.ToolResultMessage).Content[0].(agentcore.TextContent).Text
		if len(text) >= len(big) {
			t.Fatalf("message %d was not shortened: %d bytes", idx, len(text))
		}
		if !strings.Contains(text, "[truncated") {
			t.Fatalf("message %d is missing the truncation marker", idx)
		}
	}
	// The recent assistant/user prose in the tail is never halved.
	if got := llm.Messages[10].(agentcore.AssistantMessage).Content[0].(agentcore.TextContent).Text; got != "done" {
		t.Fatalf("recent assistant message was rewritten: %q", got)
	}
	if got := llm.Messages[11].(agentcore.UserMessage).Content[0].(agentcore.TextContent).Text; got != "next" {
		t.Fatalf("recent user message was rewritten: %q", got)
	}
	if got := llm.Messages[0].(agentcore.CompactionMessage).Summary; got != summary {
		t.Fatal("the compaction checkpoint must never be shortened")
	}

	// Pairing survives: every assistant tool call still has a result with the
	// same id, and the call arguments are untouched.
	for i, msg := range llm.Messages {
		assistant, ok := msg.(agentcore.AssistantMessage)
		if !ok {
			continue
		}
		for _, call := range assistant.ToolCalls() {
			result, ok := llm.Messages[i+1].(agentcore.ToolResultMessage)
			if !ok || result.ToolCallID != call.ID {
				t.Fatalf("tool call %q lost its result", call.ID)
			}
			if string(call.Arguments) != `{"cmd":"ls"}` {
				t.Fatalf("tool call arguments were rewritten: %s", call.Arguments)
			}
		}
	}

	// The trim rewrites the request copy only; the live transcript is intact.
	if got := msgs[3].(agentcore.ToolResultMessage).Content[0].(agentcore.TextContent).Text; got != big {
		t.Fatal("emergency trim must not mutate the source message list")
	}
}

func TestEmergencyTrimDoesNothingBelowThreshold(t *testing.T) {
	msgs := agentcore.MessageList{
		agentcore.UserMessage{RoleField: agentcore.RoleUser, Content: agentcore.ContentList{agentcore.NewTextContent("hi")}},
		agentcore.AssistantMessage{RoleField: agentcore.RoleAssistant, Content: agentcore.ContentList{agentcore.NewTextContent("hello")}},
	}
	llm := &provider.LlmContext{Messages: msgs}
	session := emergencyTestSession(100_000)

	before, after, trimmed := session.emergencyTrim(context.Background(), llm, false)
	if trimmed || before != after {
		t.Fatalf("a comfortable request must not be trimmed: trimmed=%v before=%d after=%d", trimmed, before, after)
	}
}

func TestEmergencyTrimForcedWithoutKnownWindow(t *testing.T) {
	big := strings.Repeat("y", 40_000)
	assistant, result := emergencyToolPair("call-1", big)
	msgs := agentcore.MessageList{
		assistant,
		result,
		agentcore.AssistantMessage{RoleField: agentcore.RoleAssistant, StopReason: agentcore.StopReasonEndTurn,
			Content: agentcore.ContentList{agentcore.NewTextContent("done")}},
		agentcore.UserMessage{RoleField: agentcore.RoleUser, Content: agentcore.ContentList{agentcore.NewTextContent("next")}},
	}
	llm := &provider.LlmContext{Messages: msgs}

	// The provider already rejected the request, so the caller forces the trim
	// even though the model window is unknown.
	if _, _, trimmed := emergencyTestSession(0).emergencyTrim(context.Background(), llm, true); !trimmed {
		t.Fatal("forced trim must run without a known window")
	}
}

func TestEmergencyTrimProtectsNewestUserMessageOutsideTail(t *testing.T) {
	older := strings.Repeat("o", 40_000)
	instruction := strings.Repeat("i", 40_000)
	msgs := agentcore.MessageList{
		agentcore.UserMessage{RoleField: agentcore.RoleUser, Content: agentcore.ContentList{agentcore.NewTextContent(older)}},
		agentcore.UserMessage{RoleField: agentcore.RoleUser, Content: agentcore.ContentList{agentcore.NewTextContent(instruction)}},
	}
	for _, id := range []string{"a1", "a2", "a3"} {
		assistant, result := emergencyToolPair(id, "small")
		msgs = append(msgs, assistant, result)
	}
	llm := &provider.LlmContext{Messages: msgs}

	if _, _, trimmed := emergencyTestSession(0).emergencyTrim(context.Background(), llm, true); !trimmed {
		t.Fatal("expected a trim")
	}
	if got := llm.Messages[1].(agentcore.UserMessage).Content[0].(agentcore.TextContent).Text; got != instruction {
		t.Fatal("the newest user message must never be shortened")
	}
	if got := llm.Messages[0].(agentcore.UserMessage).Content[0].(agentcore.TextContent).Text; got == older {
		t.Fatal("the older user message should have been shortened")
	}
}
