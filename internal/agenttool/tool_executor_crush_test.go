package agenttool

import (
	"context"
	"strings"
	"testing"

	"github.com/smallnest/pigo/internal/agentcore"
)

func TestClipToolResultContentCrushesBeforeBudgeting(t *testing.T) {
	full := strings.Repeat("chrome\n", 200)
	var gotTool, gotText string
	spillCalled := false
	cfg := ToolExecutorConfig{
		MaxResultBytes: 100,
		CrushResult: func(_ context.Context, toolName, text string) (string, bool) {
			gotTool, gotText = toolName, text
			return "crushed to 12b", true
		},
		SpillResult: func(context.Context, string, string) (string, bool) {
			spillCalled = true
			return "spilled", true
		},
	}

	clipped := clipToolResultContent(context.Background(), "Bash", agentcore.ContentList{
		agentcore.NewTextContent(full),
	}, cfg)

	if gotTool != "Bash" || gotText != full {
		t.Fatalf("crush got (%q, %d bytes), want (Bash, %d bytes)", gotTool, len(gotText), len(full))
	}
	if spillCalled {
		t.Fatal("a crushed result that fits the budget must not spill")
	}
	if len(clipped) != 1 || clipped[0].(agentcore.TextContent).Text != "crushed to 12b" {
		t.Fatalf("crushed text was not adopted: %#v", clipped)
	}
}

func TestClipToolResultContentSpillsCrushedTextWhenStillOver(t *testing.T) {
	crushed := strings.Repeat("b", 300)
	var spilledText string
	cfg := ToolExecutorConfig{
		MaxResultBytes: 100,
		CrushResult: func(context.Context, string, string) (string, bool) {
			return crushed, true
		},
		SpillResult: func(_ context.Context, _ string, text string) (string, bool) {
			spilledText = text
			return "stored", true
		},
	}

	clipped := clipToolResultContent(context.Background(), "Bash", agentcore.ContentList{
		agentcore.NewTextContent(strings.Repeat("a", 500)),
	}, cfg)

	if spilledText != crushed {
		t.Fatalf("spill must receive the crushed text, got %d bytes", len(spilledText))
	}
	if len(clipped) != 1 || clipped[0].(agentcore.TextContent).Text != "stored" {
		t.Fatalf("unexpected result: %#v", clipped)
	}
}

func TestClipToolResultContentKeepsOriginalWhenCrushDeclines(t *testing.T) {
	full := strings.Repeat("c", 500)
	cfg := ToolExecutorConfig{
		MaxResultBytes: 100,
		CrushResult: func(context.Context, string, string) (string, bool) {
			return "", false
		},
	}

	clipped := clipToolResultContent(context.Background(), "Bash", agentcore.ContentList{
		agentcore.NewTextContent(full),
	}, cfg)

	text := clipped[0].(agentcore.TextContent).Text
	if !strings.Contains(text, "[truncated") {
		t.Fatalf("declined crush must fall back to truncation, got %q", text)
	}
}

func TestClipToolResultContentCrushPreservesNonTextBlocks(t *testing.T) {
	cfg := ToolExecutorConfig{
		MaxResultBytes: 100,
		CrushResult: func(context.Context, string, string) (string, bool) {
			return "short", true
		},
	}

	clipped := clipToolResultContent(context.Background(), "Read", agentcore.ContentList{
		agentcore.NewImageContent("aW1n", "image/png"),
		agentcore.NewTextContent(strings.Repeat("d", 500)),
	}, cfg)

	if len(clipped) != 2 {
		t.Fatalf("got %d blocks, want 2", len(clipped))
	}
	if _, ok := clipped[0].(agentcore.ImageContent); !ok {
		t.Fatalf("image block must stay first, got %T", clipped[0])
	}
	if clipped[1].(agentcore.TextContent).Text != "short" {
		t.Fatalf("text block was not crushed: %#v", clipped[1])
	}
}
