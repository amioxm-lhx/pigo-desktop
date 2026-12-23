package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/smallnest/pigo/internal/agenttool"
)

// Oversized tool results are persisted here instead of being cut down to an
// unrecoverable "[truncated N bytes]" marker. The directory mirrors the host's
// per-session scratch layout (`<dataDir>/scratch/<sessionId>/tool-output`), so
// the model can page the full text back through the host's Read tool without a
// permission prompt or a new tool schema.
const spillPreviewBytes = 4_000

// newResultSpiller builds the executor's spill sink for one session. It returns
// nil (spill disabled, truncation stays in effect) when the scratch directory
// or the session id is unusable, matching the host's safe-id rule so a spill
// path can never escape the scratch base.
//
// currentScratchDir is read on every call, so a runtime whose params.ScratchDir
// changes keeps writing into the current directory instead of a captured one.
func newResultSpiller(currentScratchDir func() string, sessionID string) agenttool.SpillResultFunc {
	sessionID = strings.TrimSpace(sessionID)
	if currentScratchDir == nil || !safeSessionID(sessionID) {
		return nil
	}
	if strings.TrimSpace(currentScratchDir()) == "" {
		return nil
	}
	return func(ctx context.Context, toolName, text string) (string, bool) {
		if err := ctx.Err(); err != nil {
			return "", false
		}
		path, ok := storeToolOutputText(currentScratchDir(), sessionID, text)
		if !ok {
			return "", false
		}
		return spillPlaceholder(toolName, path, text), true
	}
}

// storeToolOutputText writes one tool result into the session's content-
// addressed output directory and returns its path. It is shared by the spill
// sink and by live compact's backup store, so a backup is never a second copy
// of bytes the host already has and the card path is readable by Read.
func storeToolOutputText(scratchDir, sessionID, text string) (string, bool) {
	scratchDir = strings.TrimSpace(scratchDir)
	sessionID = strings.TrimSpace(sessionID)
	if scratchDir == "" || !safeSessionID(sessionID) {
		return "", false
	}
	dir := filepath.Join(scratchDir, "tool-output")
	digest := sha256.Sum256([]byte(text))
	path := filepath.Join(dir, hex.EncodeToString(digest[:])+".txt")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", false
	}
	// Content-addressed: identical results reuse the same file and bytes,
	// so the reference stays stable across turns (prompt-cache friendly).
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		return "", false
	}
	return path, true
}

// safeSessionID mirrors host-core's scratch safety rule: only ids that cannot
// traverse out of the scratch base get a directory.
func safeSessionID(sessionID string) bool {
	if sessionID == "" {
		return false
	}
	for _, r := range sessionID {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '-' || r == '_' {
			continue
		}
		return false
	}
	return true
}

// spillPlaceholder is deterministic for a given (tool, path, text): same input,
// same bytes. The model is told where the full output lives and how to read it.
func spillPlaceholder(toolName, path, text string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[tool output stored: %d bytes - tool %s]\n", len(text), toolName)
	fmt.Fprintf(&b, "Full output: %s\n", path)
	b.WriteString("Use the Read tool with offset/limit to page through it.\n")
	fmt.Fprintf(&b, "Preview (first %d bytes):\n", spillPreviewBytes)
	b.WriteString(utf8Prefix(text, spillPreviewBytes))
	return b.String()
}

// utf8Prefix returns at most n bytes of s without splitting a rune.
func utf8Prefix(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
