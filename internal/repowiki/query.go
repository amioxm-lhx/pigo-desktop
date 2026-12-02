package repowiki

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/smallnest/pigo/internal/repowiki/index"
	"github.com/smallnest/pigo/internal/repowiki/model"
	"github.com/smallnest/pigo/internal/repowiki/store"
)

// StatusResult is the status command / repo_status MCP tool payload.
type StatusResult struct {
	Root       string  `json:"root"`
	Built      bool    `json:"built"`
	BuildID    int64   `json:"buildId,omitempty"`
	Confidence string  `json:"confidence,omitempty"`
	Capability string  `json:"capability"`
	Coverage   float64 `json:"coverage"`
	Units      int     `json:"units"`
	Cards      int     `json:"cards"`
	Stale      int     `json:"stale"`
	SchemaVer  int     `json:"schemaVer"`
}

type CardSummary struct {
	ID         string `json:"id"`
	UnitID     string `json:"unitId"`
	Title      string `json:"title"`
	Type       string `json:"type"`
	Confidence string `json:"confidence"`
}

type SearchHit struct {
	CardID     string  `json:"cardId"`
	UnitID     string  `json:"unitId,omitempty"`
	Title      string  `json:"title"`
	Summary    string  `json:"summary"`
	Type       string  `json:"type"`
	Confidence string  `json:"confidence"`
	Score      float64 `json:"score"`
}

// Status reports build state. A missing DB is a valid "not built" answer, not
// an error — the UI and repo_status need that distinction (plan §8.2).
func Status(root, dataDir string) (StatusResult, error) {
	canonical, err := store.CanonicalRoot(root)
	if err != nil {
		return StatusResult{}, err
	}
	res := StatusResult{Root: canonical, SchemaVer: store.SchemaVer, Capability: "overview"}
	s, err := store.Open(canonical, dataDir, store.ModeReadOnly)
	if err != nil {
		if errors.Is(err, store.ErrNotBuilt) {
			return res, nil
		}
		return res, err
	}
	defer s.Close()
	id, ok, err := s.ActiveBuildID()
	if err != nil || !ok {
		return res, err
	}
	res.Built, res.BuildID = true, id
	_ = s.DB().QueryRow(`SELECT COUNT(*) FROM units WHERE build_id = ?`, id).Scan(&res.Units)
	_ = s.DB().QueryRow(`SELECT COUNT(*) FROM cards WHERE build_id = ?`, id).Scan(&res.Cards)
	_ = s.DB().QueryRow(`SELECT COUNT(*) FROM units WHERE build_id = ? AND confidence = 'overview'`, id).Scan(&res.Stale)
	if res.Units > 0 {
		res.Coverage = float64(res.Cards) / float64(res.Units)
	}
	_ = s.DB().QueryRow(`SELECT confidence FROM cards WHERE build_id = ? LIMIT 1`, id).Scan(&res.Confidence)
	if res.Confidence == "" {
		res.Confidence = "overview"
	}
	return res, nil
}

func List(root, dataDir string) ([]CardSummary, error) {
	canonical, _ := store.CanonicalRoot(root)
	s, err := store.Open(canonical, dataDir, store.ModeReadOnly)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	id, ok, err := s.ActiveBuildID()
	if err != nil || !ok {
		return nil, store.ErrNotBuilt
	}
	rows, err := s.DB().Query(`SELECT id, COALESCE(unit_id,''), title, type, confidence
		FROM cards WHERE build_id = ? ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CardSummary
	for rows.Next() {
		var c CardSummary
		if err := rows.Scan(&c.ID, &c.UnitID, &c.Title, &c.Type, &c.Confidence); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Search runs symbol-exact lookup first, then FTS BM25, then de-duplicates.
// The FTS expression uses the same segmentation as indexing (plan §8.1).
func Search(root, dataDir, query string, topK int, types []string) ([]SearchHit, error) {
	if topK <= 0 {
		topK = 10
	}
	canonical, _ := store.CanonicalRoot(root)
	s, err := store.Open(canonical, dataDir, store.ModeReadOnly)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	id, ok, err := s.ActiveBuildID()
	if err != nil || !ok {
		return nil, store.ErrNotBuilt
	}

	seen := map[string]bool{}
	var out []SearchHit
	add := func(cid string, score float64) {
		if seen[cid] {
			return
		}
		seen[cid] = true
		var h SearchHit
		err := s.DB().QueryRow(`SELECT id, COALESCE(unit_id,''), title, summary, type, confidence
			FROM cards WHERE build_id = ? AND id = ?`, id, cid).Scan(
			&h.CardID, &h.UnitID, &h.Title, &h.Summary, &h.Type, &h.Confidence)
		if err == nil && (len(types) == 0 || contains(types, h.Type)) {
			h.Score = score
			out = append(out, h)
		}
	}

	// Candidate ids are collected with every Rows cursor closed BEFORE card
	// details are resolved. Nesting QueryRow inside an open Rows deadlocks when
	// SetMaxOpenConns(1) is used to keep PRAGMA settings stable.
	var candidates []rankedHit

	// 1. Symbol exact.
	if symRows, err := s.DB().Query(`SELECT DISTINCT c.id FROM symbols sy
		JOIN cards c ON c.unit_id = sy.unit_id AND c.build_id = sy.build_id
		WHERE sy.build_id = ? AND (sy.name = ? OR sy.symbol_key LIKE ?) LIMIT ?`,
		id, query, "%"+query+"%", topK); err == nil {
		for symRows.Next() {
			var cid string
			if symRows.Scan(&cid) == nil {
				candidates = append(candidates, rankedHit{cid, 100})
			}
		}
		symRows.Close()
	}

	// 2. FTS BM25 (same segmentation as indexing, plan §8.1). A bad MATCH
	// expression falls back to a LIKE scan instead of failing the query.
	expr := index.MatchExpression(query)
	if expr != "" {
		ftsRows, ferr := s.DB().Query(`SELECT card_id, bm25(cards_fts) AS score
			FROM cards_fts WHERE cards_fts MATCH ? ORDER BY score LIMIT ?`, expr, topK*2)
		if ferr == nil {
			for ftsRows.Next() {
				var cid string
				var score float64
				if ftsRows.Scan(&cid, &score) == nil {
					candidates = append(candidates, rankedHit{cid, -score})
				}
			}
			ftsRows.Close()
		} else {
			candidates = append(candidates, likeCandidates(s, id, query, topK)...)
		}
	} else {
		candidates = append(candidates, likeCandidates(s, id, query, topK)...)
	}

	// 3. Resolve details only after all cursors are closed.
	for _, c := range candidates {
		add(c.id, c.score)
	}
	if len(out) > topK {
		out = out[:topK]
	}
	return out, nil
}

type rankedHit struct {
	id    string
	score float64
}

func likeCandidates(s *store.Store, buildID int64, query string, topK int) []rankedHit {
	rows, err := s.DB().Query(`SELECT id FROM cards WHERE build_id = ?
		AND (title LIKE ? OR summary LIKE ? OR search_text LIKE ?) LIMIT ?`,
		buildID, "%"+query+"%", "%"+query+"%", "%"+query+"%", topK)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []rankedHit
	for rows.Next() {
		var cid string
		if rows.Scan(&cid) == nil {
			out = append(out, rankedHit{cid, 1})
		}
	}
	return out
}

// GetCard resolves either a card id ("card:dir:x") or a unit key ("dir:x").
// When a user overlay exists for the unit it is merged into the returned card
// (MCP get_unit_card promises "including overlay when present", plan §6).
func GetCard(root, dataDir, unitKey string) (model.Card, error) {
	canonical, _ := store.CanonicalRoot(root)
	s, err := store.Open(canonical, dataDir, store.ModeReadOnly)
	if err != nil {
		return model.Card{}, err
	}
	defer s.Close()
	id, ok, err := s.ActiveBuildID()
	if err != nil || !ok {
		return model.Card{}, store.ErrNotBuilt
	}
	key := unitKey
	if !strings.HasPrefix(key, "card:") {
		key = "card:" + key
	}
	var c model.Card
	err = s.DB().QueryRow(`SELECT id, COALESCE(unit_id,''), type, title, summary, body_json, search_text,
		input_hash, prompt_ver, engine, confidence, updated_at
		FROM cards WHERE build_id = ? AND (id = ? OR unit_id = ?)`, id, key, unitKey).Scan(
		&c.ID, &c.UnitID, &c.Type, &c.Title, &c.Summary, &c.BodyJSON, &c.SearchText,
		&c.InputHash, &c.PromptVer, &c.Engine, &c.Confidence, &c.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Card{}, fmt.Errorf("repowiki: card_not_found: %s", unitKey)
	}
	if err != nil {
		return model.Card{}, err
	}
	c.Overlay, c.OverlayStale = overlayFor(s, c.UnitID)
	return c, nil
}

// overlayFor reads a user's overlay Markdown for a unit. It is intentionally
// best-effort: a missing file or a source_hash mismatch never fails the card
// lookup — the structural card is still returned with a stale flag.
func overlayFor(s *store.Store, unitID string) (string, bool) {
	if unitID == "" {
		return "", false
	}
	var path, sourceHash string
	err := s.DB().QueryRow(`SELECT path, COALESCE(source_hash,'') FROM overlay_meta WHERE unit_id = ?`, unitID).Scan(&path, &sourceHash)
	if err != nil || path == "" {
		return "", false
	}
	// Overlay paths are stored relative to the root's app-data dir; never allow
	// an absolute path or traversal to escape it.
	clean := filepath.ToSlash(filepath.Clean(path))
	if filepath.IsAbs(path) || strings.HasPrefix(clean, "../") {
		return "", false
	}
	abs := filepath.Join(s.Dir, filepath.FromSlash(clean))
	b, err := os.ReadFile(abs)
	if err != nil {
		return "", false
	}
	var current string
	_ = s.DB().QueryRow(`SELECT input_hash FROM cards WHERE unit_id = ? ORDER BY build_id DESC LIMIT 1`, unitID).Scan(&current)
	stale := sourceHash != "" && current != "" && sourceHash != current
	return string(b), stale
}

// ChangeImpact finds cards whose evidence snippets touch changed files. Paths
// are normalized to root-relative slash form (plan §8.2).
func ChangeImpact(root, dataDir string, changedFiles []string) ([]string, []string, error) {
	canonical, _ := store.CanonicalRoot(root)
	s, err := store.Open(canonical, dataDir, store.ModeReadOnly)
	if err != nil {
		return nil, nil, err
	}
	defer s.Close()
	id, ok, err := s.ActiveBuildID()
	if err != nil || !ok {
		return nil, nil, store.ErrNotBuilt
	}
	cardsSeen, unitsSeen := map[string]bool{}, map[string]bool{}
	var cardIDs, unitIDs []string
	for _, raw := range changedFiles {
		p := normalizePath(canonical, raw)
		rows, err := s.DB().Query(`SELECT DISTINCT cs.card_id, COALESCE(c.unit_id,'')
			FROM card_snippets cs LEFT JOIN cards c ON c.id = cs.card_id AND c.build_id = cs.build_id
			WHERE cs.build_id = ? AND (cs.file_path = ? OR cs.file_path LIKE ?)`, id, p, p+"/%")
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var cid, uid string
			if rows.Scan(&cid, &uid) == nil {
				if !cardsSeen[cid] {
					cardsSeen[cid] = true
					cardIDs = append(cardIDs, cid)
				}
				if uid != "" && !unitsSeen[uid] {
					unitsSeen[uid] = true
					unitIDs = append(unitIDs, uid)
				}
			}
		}
		rows.Close()
	}
	return cardIDs, unitIDs, nil
}

func normalizePath(root, p string) string {
	if filepath.IsAbs(p) {
		if rel, err := filepath.Rel(root, p); err == nil {
			return filepath.ToSlash(rel)
		}
	}
	return strings.TrimPrefix(filepath.ToSlash(filepath.Clean(p)), "./")
}

// Guide returns a P1 guide page; P0 has none yet.
func Guide(root, dataDir, slug string) (string, error) {
	canonical, _ := store.CanonicalRoot(root)
	s, err := store.Open(canonical, dataDir, store.ModeReadOnly)
	if err != nil {
		return "", err
	}
	defer s.Close()
	id, ok, err := s.ActiveBuildID()
	if err != nil || !ok {
		return "", store.ErrNotBuilt
	}
	var body string
	err = s.DB().QueryRow(`SELECT body_md FROM guides WHERE build_id = ? AND slug = ?`, id, slug).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("repowiki: guide_not_found: %s", slug)
	}
	return body, err
}

// Export copies cards/guide/digest/overlays out of app data (plan §4.3).
func Export(root, dataDir, outDir string) (int, error) {
	canonical, _ := store.CanonicalRoot(root)
	s, err := store.Open(canonical, dataDir, store.ModeReadOnly)
	if err != nil {
		return 0, err
	}
	defer s.Close()
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return 0, err
	}
	n := 0
	for _, sub := range []string{"cards", "guide", "overlays"} {
		n += copyTree(filepath.Join(s.Dir, sub), filepath.Join(outDir, sub))
	}
	if b, err := os.ReadFile(filepath.Join(s.Dir, "digest.md")); err == nil {
		_ = os.WriteFile(filepath.Join(outDir, "digest.md"), b, 0o644)
		n++
	}
	return n, nil
}

func copyTree(src, dst string) int {
	entries, err := os.ReadDir(src)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if e.IsDir() {
			n += copyTree(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name()))
			continue
		}
		b, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			continue
		}
		if err := os.MkdirAll(dst, 0o755); err != nil {
			continue
		}
		if err := os.WriteFile(filepath.Join(dst, e.Name()), b, 0o644); err == nil {
			n++
		}
	}
	return n
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if strings.EqualFold(x, v) {
			return true
		}
	}
	return false
}
