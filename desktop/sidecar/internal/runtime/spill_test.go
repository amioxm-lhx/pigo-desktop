package runtime

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResultSpillerPersistsAndReferencesFullOutput(t *testing.T) {
	dataDir := t.TempDir()
	scratch := filepath.Join(dataDir, "scratch", "session-1")
	spill := newResultSpiller(func() string { return scratch }, "session-1")
	if spill == nil {
		t.Fatal("spiller must be enabled for a usable data dir and session id")
	}
	text := strings.Repeat("x", 10_000) + "尾部"

	first, ok := spill(context.Background(), "Bash", text)
	if !ok {
		t.Fatal("spill failed")
	}
	second, ok := spill(context.Background(), "Bash", text)
	if !ok || second != first {
		t.Fatalf("placeholder must be deterministic:\nfirst=%q\nsecond=%q", first, second)
	}

	path := filepath.Join(dataDir, "scratch", "session-1", "tool-output")
	entries, err := os.ReadDir(path)
	if err != nil {
		t.Fatalf("read spill dir: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("got %d spill files, want 1 (content-addressed)", len(entries))
	}
	stored, err := os.ReadFile(filepath.Join(path, entries[0].Name()))
	if err != nil {
		t.Fatalf("read spill file: %v", err)
	}
	if string(stored) != text {
		t.Fatalf("stored %d bytes, want %d", len(stored), len(text))
	}

	if !strings.Contains(first, filepath.Join(path, entries[0].Name())) {
		t.Fatalf("placeholder must name the stored file: %q", first)
	}
	if !strings.Contains(first, "Read tool") {
		t.Fatalf("placeholder must tell the model how to retrieve it: %q", first)
	}
	if !strings.Contains(first, fmt.Sprintf("%d bytes", len(text))) {
		t.Fatalf("placeholder must report the full size: %q", first)
	}
}

func TestResultSpillerDisabledWhenUnsafe(t *testing.T) {
	for _, tc := range []struct {
		name      string
		dataDir   string
		sessionID string
	}{
		{"empty scratch dir", "", "session-1"},
		{"empty session", t.TempDir(), ""},
		{"path traversal", t.TempDir(), "../escape"},
	} {
		scratch := tc.dataDir
		if spill := newResultSpiller(func() string { return scratch }, tc.sessionID); spill != nil {
			t.Fatalf("%s: spiller must be disabled", tc.name)
		}
	}
	if spill := newResultSpiller(nil, "session-1"); spill != nil {
		t.Fatal("nil scratch dir source must disable the spiller")
	}
}

func TestResultSpillerFailsOpenWhenDirectoryUnwritable(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(dataDir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	spill := newResultSpiller(func() string { return dataDir }, "session-1")
	if spill == nil {
		t.Fatal("spiller construction must not depend on the directory existing")
	}
	if replacement, ok := spill(context.Background(), "Bash", "text"); ok || replacement != "" {
		t.Fatalf("unwritable sink must decline, got (%q, %v)", replacement, ok)
	}
}

func TestUTF8PrefixKeepsRuneBoundary(t *testing.T) {
	s := "ab中文"
	if got := utf8Prefix(s, 3); got != "ab" {
		t.Fatalf("utf8Prefix(%q, 3) = %q, want %q", s, got, "ab")
	}
	if got := utf8Prefix(s, 5); got != "ab中" {
		t.Fatalf("utf8Prefix(%q, 5) = %q, want %q", s, got, "ab中")
	}
	if got := utf8Prefix(s, 100); got != s {
		t.Fatalf("utf8Prefix(%q, 100) = %q, want the whole string", s, got)
	}
}
