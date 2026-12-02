// Package store owns the on-disk Repo Wiki state: app-data layout, one SQLite
// database per canonical root, build generations, and the OS file lock that
// makes builds single-writer and strong-kill safe (plan §4.1, §6, §7).
//
// All readers consult meta.active_build_id on every query. A build writes a
// fresh set of build_id-tagged rows and only becomes visible when
// CommitBuild flips active_build_id inside the same transaction that rebuilds
// cards_fts; a failed or killed build is dropped by a single cascade delete.
package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Version stamps. engine_ver/prompt_ver/schema_ver changes force a full
// rebuild (plan §7).
const (
	SchemaVer = 1
	EngineVer = "go-ast-1"
	PromptVer = "none"

	MetaActiveBuildID = "active_build_id"
	MetaSchemaVer     = "schema_ver"
	MetaEngineVer     = "engine_ver"
	MetaPromptVer     = "prompt_ver"
)

var (
	// ErrNotBuilt is returned by read-only opens (and MCP tools) when no
	// state.db exists for a root.
	ErrNotBuilt = errors.New("repowiki: not_built")
	// ErrBuildInProgress means another process holds the root lock.
	ErrBuildInProgress = errors.New("repowiki: build_in_progress")
	// ErrSchemaMismatch means an existing DB was written by an incompatible
	// schema version; the caller must rebuild instead of reading it.
	ErrSchemaMismatch = errors.New("repowiki: schema_mismatch")
)

// Mode selects writable build access versus read-only query/serve access.
type Mode int

const (
	ModeReadWrite Mode = iota
	ModeReadOnly
)

// Store is one root's state. Root is always canonical (see CanonicalRoot).
type Store struct {
	Root   string
	Dir    string
	DBPath string
	Data   string
	mode   Mode
	db     *sql.DB
}

// ResolveDataDir applies plan §4.1: --data-dir > PIGO_REPOWIKI_HOME >
// OS app data. The desktop passes an explicit path on every invocation.
func ResolveDataDir(explicit string) (string, error) {
	if strings.TrimSpace(explicit) != "" {
		return filepath.Abs(explicit)
	}
	if v := strings.TrimSpace(os.Getenv("PIGO_REPOWIKI_HOME")); v != "" {
		return filepath.Abs(v)
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("repowiki: resolve app data dir: %w", err)
	}
	return filepath.Join(base, "pigo", "repowiki"), nil
}

// CanonicalRoot produces the stable identity used for hash12, MCP ids and
// projectPath: Abs -> EvalSymlinks (when present) -> Clean -> Windows case fold.
// Using the same canonical form everywhere avoids two records for one folder.
func CanonicalRoot(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	abs = filepath.Clean(abs)
	if runtime.GOOS == "windows" {
		abs = strings.ToLower(abs)
	}
	return abs, nil
}

// RootHash is sha256(canonical(root))[:12] as lowercase hex.
func RootHash(root string) string {
	sum := sha256.Sum256([]byte(root))
	return hex.EncodeToString(sum[:])[:12]
}

// GroupHash identifies a set of roots (sorted absolute paths).
func GroupHash(roots []string) string {
	parts := append([]string(nil), roots...)
	for i := range parts {
		parts[i], _ = CanonicalRoot(parts[i])
	}
	// roots are expected sorted by the caller; sort here too for safety.
	for i := 1; i < len(parts); i++ {
		for j := i; j > 0 && parts[j] < parts[j-1]; j-- {
			parts[j], parts[j-1] = parts[j-1], parts[j]
		}
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(sum[:])[:12]
}

// Open resolves the root and opens state.db. Read-only mode never creates a
// database: a missing state.db is ErrNotBuilt (plan §8.2).
func Open(root, dataDir string, mode Mode) (*Store, error) {
	canonical, err := CanonicalRoot(root)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(dataDir, "roots", RootHash(canonical))
	dbPath := filepath.Join(dir, "state.db")

	if mode == ModeReadOnly {
		if _, err := os.Stat(dbPath); err != nil {
			return nil, ErrNotBuilt
		}
	} else if err := ensureLayout(dir, root, canonical); err != nil {
		return nil, err
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("repowiki: open %s: %w", dbPath, err)
	}
	// A single connection keeps PRAGMA settings (foreign_keys, query_only,
	// busy_timeout) stable for the lifetime of the handle.
	db.SetMaxOpenConns(1)

	if _, err := db.Exec(`PRAGMA busy_timeout = 5000`); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec(`PRAGMA foreign_keys = ON`); err != nil {
		db.Close()
		return nil, err
	}

	s := &Store{Root: canonical, Dir: dir, DBPath: dbPath, Data: dataDir, mode: mode, db: db}
	if mode == ModeReadWrite {
		if _, err := db.Exec(`PRAGMA journal_mode = WAL`); err != nil {
			db.Close()
			return nil, err
		}
		if err := s.initSchema(); err != nil {
			db.Close()
			return nil, err
		}
	} else {
		// MCP serve / query processes are read-only and must never set
		// journal_mode (plan §6, §8.2).
		if _, err := db.Exec(`PRAGMA query_only = ON`); err != nil {
			db.Close()
			return nil, err
		}
		if err := s.CheckSchema(); err != nil {
			db.Close()
			return nil, err
		}
	}
	return s, nil
}

func ensureLayout(dir, original, canonical string) error {
	for _, sub := range []string{"", "cards", "guide", "overlays", "cache", "logs", "lsp"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			return err
		}
	}
	meta := map[string]any{
		"root": canonical, "original": original,
		"schema_ver": SchemaVer, "created_at": now(),
	}
	b, _ := json.MarshalIndent(meta, "", "  ")
	return os.WriteFile(filepath.Join(dir, "root.json"), append(b, '\n'), 0o644)
}

func (s *Store) initSchema() error {
	for _, stmt := range strings.Split(schemaSQL, ";") {
		stmt = strings.TrimSpace(stmt)
		if stmt == "" {
			continue
		}
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("repowiki: schema: %w (%.80s)", err, stmt)
		}
	}
	for k, v := range map[string]string{
		MetaSchemaVer: strconv.Itoa(SchemaVer),
		MetaEngineVer: EngineVer,
		MetaPromptVer: PromptVer,
	} {
		if err := s.SetMeta(k, v); err != nil {
			return err
		}
	}
	return nil
}

// CheckSchema refuses to read a DB written by another schema version.
func (s *Store) CheckSchema() error {
	v, err := s.Meta(MetaSchemaVer)
	if err != nil || v == "" {
		return nil // fresh/legacy DB without a stamp
	}
	if v != strconv.Itoa(SchemaVer) {
		return fmt.Errorf("%w: have %s want %d", ErrSchemaMismatch, v, SchemaVer)
	}
	return nil
}

func (s *Store) DB() *sql.DB   { return s.db }
func (s *Store) Close() error   { return s.db.Close() }
func (s *Store) ReadOnly() bool { return s.mode == ModeReadOnly }

// Meta reads one meta row; a missing key yields "" with no error.
func (s *Store) Meta(key string) (string, error) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (s *Store) SetMeta(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO meta(key,value) VALUES(?,?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// ActiveBuildID is re-read on every call: MCP serve must never cache it
// (plan §6). The bool reports whether a successful build exists.
func (s *Store) ActiveBuildID() (int64, bool, error) {
	v, err := s.Meta(MetaActiveBuildID)
	if err != nil || v == "" {
		return 0, false, err
	}
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, false, fmt.Errorf("repowiki: malformed active_build_id %q: %w", v, err)
	}
	return id, true, nil
}

// WithBuildLock holds the OS lock for fn. A second builder fails immediately;
// a killed process releases the lock via the kernel (no exit hook needed).
func (s *Store) WithBuildLock(fn func() error) error {
	if s.mode == ModeReadOnly {
		return errors.New("repowiki: read-only store cannot take a build lock")
	}
	f, err := os.OpenFile(filepath.Join(s.Dir, "state.db.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := acquireLock(f); err != nil {
		return ErrBuildInProgress
	}
	defer func() { _ = releaseLock(f) }()
	return fn()
}

// StartupGC repairs state left by a killed builder: running builds/jobs become
// cancelled and their staging rows are removed. active_build_id never changes.
func (s *Store) StartupGC() (int64, error) {
	rows, err := s.db.Exec(`UPDATE builds SET status='cancelled', finished_at=? WHERE status='running'`, now())
	if err != nil {
		return 0, err
	}
	n, _ := rows.RowsAffected()
	if _, err := s.db.Exec(`UPDATE jobs SET status='cancelled', updated_at=? WHERE status='running'`, now()); err != nil {
		return n, err
	}
	_, err = s.db.Exec(`DELETE FROM builds WHERE status='cancelled'`)
	return n, err
}

// BeginBuild inserts the new generation in 'running' state.
func (s *Store) BeginBuild(treeHash string) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO builds
		(tree_hash,status,engine_ver,prompt_ver,schema_ver,started_at)
		VALUES(?,?,?,?,?,?)`, treeHash, "running", EngineVer, PromptVer, SchemaVer, now())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// CommitBuild atomically publishes a build: rebuild FTS, flip active_build_id,
// mark the build ok, then GC older generations keeping one for diagnostics.
func (s *Store) CommitBuild(buildID int64, stats any) error {
	statsJSON := "{}"
	if stats != nil {
		if b, err := json.Marshal(stats); err == nil {
			statsJSON = string(b)
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM cards_fts`); err != nil {
		return fmt.Errorf("repowiki: clear fts: %w", err)
	}
	if _, err := tx.Exec(`INSERT INTO cards_fts(card_id, search_text)
		SELECT id, search_text FROM cards WHERE build_id = ?`, buildID); err != nil {
		return fmt.Errorf("repowiki: rebuild fts: %w", err)
	}
	if _, err := tx.Exec(`INSERT INTO meta(key,value) VALUES(?,?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		MetaActiveBuildID, strconv.FormatInt(buildID, 10)); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE builds SET status='ok', finished_at=?, stats_json=? WHERE id=?`,
		now(), statsJSON, buildID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	// Keep the previous successful build for rollback/diagnostics, drop the rest.
	_, _ = s.db.Exec(`DELETE FROM builds WHERE id < ? - 1`, buildID)
	return nil
}

// AbortBuild drops every row of a failed/cancelled generation. active stays
// untouched, so search cannot surface ghost cards.
func (s *Store) AbortBuild(buildID int64) error {
	_, err := s.db.Exec(`DELETE FROM builds WHERE id = ?`, buildID)
	return err
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }
