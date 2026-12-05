package agenttool

import (
	"context"
	"strings"
	"testing"

	"github.com/smallnest/pigo/internal/agentcore"
)

func TestClipToolResultContentSpillsOversizedText(t *testing.T) {
	full := strings.Repeat("a", 500)
	var gotTool, gotText string
	cfg := ToolExecutorConfig{
		MaxResultBytes: 100,
		SpillResult: func(_ context.Context, toolName, text string) (string, bool) {
			gotTool, gotText = toolName, text
			return "stored: " + toolName, true
		},
	}
	content := agentcore.ContentList{
		agentcore.NewTextContent(full),
		agentcore.NewImageContent("aW1n", "image/png"),
	}

	clipped := clipToolResultContent(context.Background(), "Read", content, cfg)

	if gotTool != "Read" || gotText != full {
		t.Fatalf("spill got (%q, %d bytes), want (Read, %d bytes)", gotTool, len(gotText), len(full))
	}
	if len(clipped) != 2 {
		t.Fatalf("got %d blocks, want 2 (image + reference)", len(clipped))
	}
	if _, ok := clipped[0].(agentcore.ImageContent); !ok {
		t.Fatalf("non-text block must be preserved first, got %T", clipped[0])
	}
	text, ok := clipped[1].(agentcore.TextContent)
	if !ok {
		t.Fatalf("reference must be a text block, got %T", clipped[1])
	}
	if text.Text != "stored: Read" {
		t.Fatalf("reference = %q, want %q", text.Text, "stored: Read")
	}
	if strings.Contains(text.Text, "[truncated") {
		t.Fatalf("spilled reference must not carry the truncation marker: %q", text.Text)
	}
}

func TestClipToolResultContentFallsBackWhenSpillDeclines(t *testing.T) {
	full := strings.Repeat("b", 500)
	cfg := ToolExecutorConfig{
		MaxResultBytes: 100,
		SpillResult: func(context.Context, string, string) (string, bool) {
			return "", false
		},
	}

	clipped := clipToolResultContent(context.Background(), "Bash", agentcore.ContentList{
		agentcore.NewTextContent(full),
	}, cfg)

	if len(clipped) != 1 {
		t.Fatalf("got %d blocks, want 1", len(clipped))
	}
	text := clipped[0].(agentcore.TextContent).Text
	if !strings.Contains(text, "[truncated") {
		t.Fatalf("declined spill must fall back to the truncation marker, got %q", text)
	}
}

func TestClipToolResultContentLeavesSmallResultsAlone(t *testing.T) {
	called := false
	cfg := ToolExecutorConfig{
		MaxResultBytes: 100,
		SpillResult: func(context.Context, string, string) (string, bool) {
			called = true
			return "unexpected", true
		},
	}

	clipped := clipToolResultContent(context.Background(), "Read", agentcore.ContentList{
		agentcore.NewTextContent("small"),
	}, cfg)

	if called {
		t.Fatal("spill must not run for under-budget results")
	}
	if len(clipped) != 1 || clipped[0].(agentcore.TextContent).Text != "small" {
		t.Fatalf("small result was modified: %#v", clipped)
	}
}
