package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// Deterministic "crush" is a request-face reduction applied to every tool
// result before it enters the message list. It does not summarize or drop
// content; it removes only redundancy that carries no meaning:
//
//   - a whole-text JSON payload is re-serialized without insignificant
//     whitespace (json.Compact is lossless at the value level)
//   - a run of three or more identical consecutive lines collapses to one copy
//     plus "[repeated xN]"
//
// The transform is accepted only when it saves at least crushMinSavingsPercent,
// so a payload with a little incidental whitespace keeps its original form.
// It is deterministic: the same input always yields the same bytes, which
// keeps the prompt prefix cacheable.
const (
	crushMinBytes          = 8 * 1024
	crushMinSavingsPercent = 10
	crushMinRepeatedLines  = 3
)

// crushResult is the executor hook. Tool name is unused: the reduction is
// content-driven, so every tool gets the same treatment.
func crushResult(_ context.Context, _ string, text string) (string, bool) {
	return crushText(text)
}

// crushText returns the crushed form and whether it was worth adopting.
func crushText(text string) (string, bool) {
	if len(text) < crushMinBytes {
		return text, false
	}
	crushed := text
	if compacted, ok := compactJSONText(crushed); ok {
		crushed = compacted
	}
	if folded, changed := foldRepeatedLines(crushed); changed {
		crushed = folded
	}
	if len(crushed) >= len(text) {
		return text, false
	}
	// Only adopt a reduction that meaningfully lowers the context footprint;
	// otherwise the different bytes cost a prompt-cache miss for nothing.
	if len(crushed) > len(text)*(100-crushMinSavingsPercent)/100 {
		return text, false
	}
	return crushed, true
}

// compactJSONText re-serializes a whole-text JSON payload without insignificant
// whitespace. Anything that is not a single valid JSON value is left alone, so
// a tool's prose wrapper around JSON never gets mangled.
func compactJSONText(text string) (string, bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" || !json.Valid([]byte(trimmed)) {
		return "", false
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, []byte(trimmed)); err != nil {
		return "", false
	}
	return buf.String(), true
}

// foldRepeatedLines collapses each run of identical consecutive lines (three or
// more) into one copy followed by a count marker. Blank-line runs are left
// alone: collapsing them would reformat the payload without saving much.
func foldRepeatedLines(text string) (string, bool) {
	lines := strings.SplitAfter(text, "\n")
	var b strings.Builder
	b.Grow(len(text))
	changed := false
	for i := 0; i < len(lines); {
		j := i + 1
		for j < len(lines) && lines[j] == lines[i] {
			j++
		}
		if run := j - i; run >= crushMinRepeatedLines && strings.TrimSpace(lines[i]) != "" {
			b.WriteString(lines[i])
			fmt.Fprintf(&b, "[repeated x%d]\n", run)
			changed = true
		} else {
			for k := i; k < j; k++ {
				b.WriteString(lines[k])
			}
		}
		i = j
	}
	return b.String(), changed
}
