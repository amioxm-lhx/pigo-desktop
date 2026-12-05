package runtime

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestCrushTextFoldsRepeatedLines(t *testing.T) {
	line := "building target widget-0123456789: ok\n"
	text := strings.Repeat(line, 600)
	if len(text) < crushMinBytes {
		t.Fatalf("fixture too small: %d bytes", len(text))
	}

	got, ok := crushText(text)
	if !ok {
		t.Fatal("a long run of identical lines must be crushed")
	}
	if strings.Count(got, line) != 1 {
		t.Fatalf("kept %d copies of the repeated line, want 1", strings.Count(got, line))
	}
	if !strings.Contains(got, "[repeated x600]") {
		t.Fatalf("missing repetition marker: %q", got)
	}
	if len(got) >= len(text) {
		t.Fatalf("crush did not shrink the payload: %d -> %d", len(text), len(got))
	}
}

func TestCrushTextCompactsJSONWhitespace(t *testing.T) {
	var b strings.Builder
	b.WriteString("{\n")
	for i := 0; i < 600; i++ {
		fmt.Fprintf(&b, "  \"key%d\": \"value-%d\",\n", i, i)
	}
	b.WriteString("  \"last\": true\n}\n")
	text := b.String()
	if len(text) < crushMinBytes {
		t.Fatalf("fixture too small: %d bytes", len(text))
	}

	got, ok := crushText(text)
	if !ok {
		t.Fatal("pretty-printed JSON must be crushed")
	}
	if !json.Valid([]byte(got)) {
		t.Fatalf("crushed JSON is not valid: %q", got)
	}
	if strings.Contains(got, "\n  ") {
		t.Fatalf("crushed JSON still carries indentation: %q", got)
	}
	if len(got) >= len(text) {
		t.Fatalf("crush did not shrink the payload: %d -> %d", len(text), len(got))
	}

	// Deterministic and idempotent: a second pass has nothing more to save and
	// must return the input untouched.
	again, ok := crushText(got)
	if ok || again != got {
		t.Fatalf("second crush changed the payload: ok=%v", ok)
	}
}

func TestCrushTextLeavesSmallOrMinorOutputAlone(t *testing.T) {
	small := strings.Repeat("x", crushMinBytes-1)
	if got, ok := crushText(small); ok || got != small {
		t.Fatalf("under-threshold text must not be crushed: ok=%v", ok)
	}

	// Mostly unique lines plus a single two-line repeat: not JSON, no run long
	// enough to fold, so there is nothing to save.
	var b strings.Builder
	for i := 0; i < 600; i++ {
		fmt.Fprintf(&b, "unique line %d\n", i)
	}
	b.WriteString("same\nsame\n")
	text := b.String()
	if len(text) < crushMinBytes {
		t.Fatalf("fixture too small: %d bytes", len(text))
	}
	if got, ok := crushText(text); ok || got != text {
		t.Fatalf("a minor reduction must not be adopted: ok=%v delta=%d", ok, len(text)-len(got))
	}
}

func TestCrushTextLeavesVariedProseAlone(t *testing.T) {
	var b strings.Builder
	for i := 0; b.Len() <= crushMinBytes; i++ {
		fmt.Fprintf(&b, "line %d: some unique output text\n", i)
	}
	text := b.String()
	got, ok := crushText(text)
	if ok {
		t.Fatalf("varied non-JSON prose must not be crushed: %q", got)
	}
	if got != text {
		t.Fatal("crush must return the original when it declines")
	}
}
