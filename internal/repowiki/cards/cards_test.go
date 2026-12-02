package cards

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smallnest/pigo/internal/repowiki/model"
)

func TestBuildStructureCardsSkipsBinaryOnlyUnit(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "assets")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "logo.gif"),
		[]byte{'G', 'I', 'F', '8', '9', 'a', 0, 0, 1, 2, 0, 0}, 0o644); err != nil {
		t.Fatal(err)
	}

	units := []model.Unit{{ID: "dir:assets", RootDir: "assets", DisplayName: "assets"}}
	// Simulate a caller that still hands us a binary file (or a stale index
	// built by an older version). The build must degrade, not abort.
	files := []model.File{{Path: "assets/logo.gif", Kind: "doc", Lang: "other", LineCount: 1}}

	got, err := BuildStructureCards(root, units, nil, files)
	if err != nil {
		t.Fatalf("binary-only unit failed the whole build: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected 0 cards for a binary-only unit, got %d", len(got))
	}
}

func TestEvidenceQuoteSurvivesNonUTF8Text(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "src")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	gbk := []byte("// ")
	for i := 0; i < 300; i++ {
		gbk = append(gbk, 0xD6, 0xD0) // "中" in GBK, invalid UTF-8
	}
	gbk = append(gbk, '\n')
	if err := os.WriteFile(filepath.Join(dir, "GbkNote.java"), gbk, 0o644); err != nil {
		t.Fatal(err)
	}

	// Regression guard for the old []rune-based clip: it rewrote invalid bytes
	// into U+FFFD, so ValidateEvidence could no longer find the quote.
	if clipped := clip(string(gbk), 50); strings.Contains(clipped, "\uFFFD") {
		t.Fatal("clip rewrote non-UTF-8 bytes into U+FFFD")
	}

	units := []model.Unit{{ID: "dir:src", RootDir: "src", DisplayName: "src"}}
	files := []model.File{{Path: "src/GbkNote.java", Kind: "source", Lang: "java", LineCount: 2}}

	got, err := BuildStructureCards(root, units, nil, files)
	if err != nil {
		t.Fatalf("non-UTF-8 (GBK) source failed the build: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 card, got %d", len(got))
	}
	for _, ev := range got[0].Evidence {
		if err := ValidateEvidence(root, ev); err != nil {
			t.Fatalf("invalid evidence %+v: %v", ev, err)
		}
	}
	body, err := LoadBody(got[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(body.Evidence) != 1 {
		t.Fatalf("card body has %d evidence items, want 1", len(body.Evidence))
	}
	if err := ValidateEvidence(root, body.Evidence[0]); err != nil {
		t.Fatalf("invalid body evidence: %v", err)
	}
}
