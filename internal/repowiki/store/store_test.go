package store

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestRootHashStableAndGroupOrderIndependent(t *testing.T) {
	if h := RootHash("/a/b"); len(h) != 12 {
		t.Fatalf("RootHash length = %d, want 12", len(h))
	}
	dir := t.TempDir()
	a := filepath.Join(dir, "a")
	b := filepath.Join(dir, "b")
	if h1, h2 := GroupHash([]string{a, b}), GroupHash([]string{b, a}); h1 != h2 {
		t.Fatalf("GroupHash must be order-independent: %s != %s", h1, h2)
	}
	if GroupHash([]string{a}) == GroupHash([]string{b}) {
		t.Fatal("different roots must produce different group hashes")
	}
}

func TestReadOnlyOpenMissingDBIsNotBuilt(t *testing.T) {
	dir := t.TempDir()
	root, err := CanonicalRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Open(root, filepath.Join(dir, "data"), ModeReadOnly)
	if !errors.Is(err, ErrNotBuilt) {
		t.Fatalf("read-only open of a missing db = %v, want ErrNotBuilt", err)
	}
}

func insertCard(t *testing.T, s *Store, buildID int64, id, text string) {
	t.Helper()
	_, err := s.DB().Exec(`INSERT INTO cards
		(build_id,id,unit_id,type,title,summary,body_json,search_text,
		 input_hash,prompt_ver,engine,confidence,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		buildID, id, "dir:x", "overview", "title "+id, "", "{}", text,
		"hash", PromptVer, EngineVer, "overview", "2026-01-01T00:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
}

func TestBuildGenerationAtomicAndAbortHasNoGhostCards(t *testing.T) {
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	root, err := CanonicalRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(root, data, ModeReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	var first int64
	if err := s.WithBuildLock(func() error {
		id, err := s.BeginBuild("tree-1")
		if err != nil {
			return err
		}
		first = id
		insertCard(t, s, id, "card:one", "会 话 摘 要")
		return s.CommitBuild(id, nil)
	}); err != nil {
		t.Fatal(err)
	}

	active, ok, err := s.ActiveBuildID()
	if err != nil || !ok || active != first {
		t.Fatalf("active build = %d/%v/%v, want %d", active, ok, err, first)
	}

	// A failed generation inserts rows but must not become visible.
	if err := s.WithBuildLock(func() error {
		id, err := s.BeginBuild("tree-2")
		if err != nil {
			return err
		}
		insertCard(t, s, id, "card:ghost", "幽 灵 卡")
		return s.AbortBuild(id)
	}); err != nil {
		t.Fatal(err)
	}

	active, _, _ = s.ActiveBuildID()
	if active != first {
		t.Fatalf("AbortBuild changed active_build_id to %d", active)
	}
	var fts int
	if err := s.DB().QueryRow(`SELECT COUNT(*) FROM cards_fts`).Scan(&fts); err != nil {
		t.Fatal(err)
	}
	if fts != 1 {
		t.Fatalf("cards_fts has %d rows after abort, want 1 (no ghost cards)", fts)
	}
	var ghosts int
	if err := s.DB().QueryRow(`SELECT COUNT(*) FROM cards WHERE id = 'card:ghost'`).Scan(&ghosts); err != nil {
		t.Fatal(err)
	}
	if ghosts != 0 {
		t.Fatalf("aborted build left %d card rows behind", ghosts)
	}
}

func TestStartupGCCancelsRunningBuilds(t *testing.T) {
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	root, err := CanonicalRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(root, data, ModeReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	id, err := s.BeginBuild("tree-running")
	if err != nil {
		t.Fatal(err)
	}
	n, err := s.StartupGC()
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("StartupGC cancelled %d builds, want 1", n)
	}
	var status string
	err = s.DB().QueryRow(`SELECT status FROM builds WHERE id = ?`, id).Scan(&status)
	if err == nil {
		t.Fatalf("running build still present after GC (status %q)", status)
	}
}

func TestWithBuildLockRejectsReadOnly(t *testing.T) {
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	root, _ := CanonicalRoot(dir)
	w, err := Open(root, data, ModeReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	r, err := Open(root, data, ModeReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := r.WithBuildLock(func() error { return nil }); err == nil {
		t.Fatal("read-only store must refuse a build lock")
	}
}
