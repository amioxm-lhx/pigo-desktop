package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/smallnest/pigo/internal/agentcore"
	"github.com/smallnest/pigo/internal/livecompact"
)

// LiveCompactRecallToolName is the model-facing name of the optional recall
// tool. It follows the Task/Skill naming style.
const LiveCompactRecallToolName = "LiveCompactRecall"

const liveCompactRecallDescription = "Retrieve the original text of an OLD tool result that Live Compact already replaced with a card, by its exact toolCallId. offset is the first line to return (1-based), limit bounds the returned characters (default 8000, max 20000), and pattern optionally filters matching lines (plain text or /regex/flags, at most 100 hits). Only backed-up, already-cut results are readable; for current results use Read instead."

const (
	recallDefaultLimit = 8000
	recallMaxLimit     = 20000
	recallMaxMatches   = 100
	recallPreviewChars = 160
)

var liveCompactRecallSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "toolCallId": {"type": "string"},
    "offset": {"type": "integer", "minimum": 1},
    "limit": {"type": "integer", "minimum": 1, "maximum": 20000},
    "pattern": {"type": "string"}
  },
  "required": ["toolCallId"]
}`)

type liveCompactRecallTool struct {
	session *Session
}

func newLiveCompactRecallTool(session *Session) agentcore.AgentTool {
	return &liveCompactRecallTool{session: session}
}

func (t *liveCompactRecallTool) Name() string        { return LiveCompactRecallToolName }
func (t *liveCompactRecallTool) Description() string { return liveCompactRecallDescription }
func (t *liveCompactRecallTool) Schema() json.RawMessage {
	return append(json.RawMessage(nil), liveCompactRecallSchema...)
}
func (t *liveCompactRecallTool) ExecutionMode() agentcore.ToolExecutionMode {
	return agentcore.ToolExecutionSequential
}

func (t *liveCompactRecallTool) Execute(_ context.Context, id string, args json.RawMessage, _ agentcore.ToolUpdateFunc) (agentcore.AgentToolResult, error) {
	var input struct {
		ToolCallID string `json:"toolCallId"`
		Offset     *int   `json:"offset"`
		Limit      *int   `json:"limit"`
		Pattern    string `json:"pattern"`
	}
	if err := json.Unmarshal(args, &input); err != nil {
		return t.failure(id, "LIVE_COMPACT_RECALL_INVALID_ARGUMENT", "LiveCompactRecall requires a toolCallId."), nil
	}
	offset, limit := 1, recallDefaultLimit
	if input.Offset != nil {
		offset = *input.Offset
	}
	if input.Limit != nil {
		limit = *input.Limit
	}
	if offset < 1 {
		return t.failure(id, "LIVE_COMPACT_RECALL_INVALID_ARGUMENT", "offset must be >= 1."), nil
	}
	if limit < 1 || limit > recallMaxLimit {
		return t.failure(id, "LIVE_COMPACT_RECALL_INVALID_ARGUMENT",
			fmt.Sprintf("limit must be between 1 and %d.", recallMaxLimit)), nil
	}
	if strings.TrimSpace(input.ToolCallID) == "" {
		return t.failure(id, "LIVE_COMPACT_RECALL_INVALID_ARGUMENT", "LiveCompactRecall requires a toolCallId."), nil
	}
	text, err := t.session.recallOriginal(input.ToolCallID, offset, limit, input.Pattern)
	if err != nil {
		return t.failure(id, "LIVE_COMPACT_RECALL_NOT_FOUND", err.Error()), nil
	}
	return agentcore.AgentToolResult{
		Content: agentcore.ContentList{agentcore.NewTextContent(text)},
		Details: map[string]any{"toolCallId": input.ToolCallID},
	}, nil
}

func (t *liveCompactRecallTool) failure(toolCallID, code, message string) agentcore.AgentToolResult {
	t.session.markToolError(toolCallID)
	return agentcore.AgentToolResult{
		Content: agentcore.ContentList{agentcore.NewTextContent(message)},
		Details: map[string]any{"errorCode": code},
	}
}

// recallOriginal reads the backup for one cut result. It is strictly read-only:
// the path must stay inside this session's scratch directory, and only the
// recorded cuts of the current session are addressable.
func (s *Session) recallOriginal(toolCallID string, offset, limit int, pattern string) (string, error) {
	lc := s.liveCompact
	if lc == nil {
		return "", fmt.Errorf("live compact is not available in this session.")
	}
	lc.mu.Lock()
	var record livecompact.CutRecord
	found := false
	for i := range lc.state.Cuts {
		if lc.state.Cuts[i].ToolCallID == toolCallID {
			record = lc.state.Cuts[i]
			found = true
			break
		}
	}
	lc.mu.Unlock()
	if !found || record.BackupPath == "" {
		return "", fmt.Errorf("no backed-up result for toolCallId %q in this session.", toolCallID)
	}
	abs, err := filepath.Abs(record.BackupPath)
	if err != nil {
		return "", fmt.Errorf("backup path is outside this session's scratch directory.")
	}
	scratchAbs, err := filepath.Abs(lc.dir)
	if err != nil || !pathWithin(scratchAbs, abs) {
		return "", fmt.Errorf("backup path is outside this session's scratch directory.")
	}
	// Backups are content-addressed under <scratch>/tool-output; anchoring on
	// that directory (with a path-separator boundary, so /scratch/a never
	// matches /scratch/ab) keeps a tampered state from reading other files in
	// the scratch tree.
	backupDir := filepath.Join(scratchAbs, "tool-output")
	if !pathWithin(backupDir, abs) {
		return "", fmt.Errorf("backup path is outside this session's scratch directory.")
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return "", fmt.Errorf("backup is not readable: %v", err)
	}
	lines := strings.Split(string(data), "\n")
	start := offset - 1
	if start >= len(lines) {
		return "", fmt.Errorf("offset %d is past the end of the backup (%d lines).", offset, len(lines))
	}
	selected := strings.Join(lines[start:], "\n")
	runes := []rune(selected)
	truncated := false
	if len(runes) > limit {
		runes = runes[:limit]
		truncated = true
	}
	text := string(runes)

	if pattern != "" {
		hits, err := matchRecallLines(text, pattern)
		if err != nil {
			return "", err
		}
		var b strings.Builder
		fmt.Fprintf(&b, "toolCallId: %s\noffset: %d\npattern: %s\nhits: %d", toolCallID, offset, pattern, len(hits))
		if len(hits) >= recallMaxMatches {
			b.WriteString(" (capped)")
		}
		b.WriteByte('\n')
		for _, hit := range hits {
			b.WriteString(hit)
			b.WriteByte('\n')
		}
		return b.String(), nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "toolCallId: %s\noffset: %d\nlines: %d\ntruncated: %t\n\n", toolCallID, offset, len(lines), truncated)
	b.WriteString(text)
	return b.String(), nil
}

// pathWithin reports whether target is base itself or lives under it, using a
// path-separator boundary so /scratch/a never matches /scratch/ab.
func pathWithin(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

// matchRecallLines supports a plain keyword or a /regex/flags expression and
// returns at most recallMaxMatches "line N: preview" entries.
func matchRecallLines(text, pattern string) ([]string, error) {
	var match func(string) bool
	if re, ok := parseRecallRegex(pattern); ok {
		match = func(line string) bool { return re.MatchString(line) }
	} else if strings.HasPrefix(pattern, "/") {
		return nil, fmt.Errorf("invalid regular expression: %q", pattern)
	} else {
		match = func(line string) bool { return strings.Contains(line, pattern) }
	}
	var hits []string
	for i, line := range strings.Split(text, "\n") {
		if !match(line) {
			continue
		}
		preview := []rune(line)
		if len(preview) > recallPreviewChars {
			preview = preview[:recallPreviewChars]
		}
		hits = append(hits, fmt.Sprintf("line %d: %s", i+1, string(preview)))
		if len(hits) >= recallMaxMatches {
			break
		}
	}
	return hits, nil
}

func parseRecallRegex(pattern string) (*regexp.Regexp, bool) {
	if len(pattern) < 2 || pattern[0] != '/' {
		return nil, false
	}
	end := strings.LastIndex(pattern, "/")
	if end <= 0 {
		return nil, false
	}
	body, flags := pattern[1:end], pattern[end+1:]
	prefix := ""
	for _, f := range flags {
		switch f {
		case 'i':
			prefix += "(?i)"
		case 'm':
			prefix += "(?m)"
		case 's':
			prefix += "(?s)"
		}
	}
	re, err := regexp.Compile(prefix + body)
	if err != nil {
		return nil, false
	}
	return re, true
}
