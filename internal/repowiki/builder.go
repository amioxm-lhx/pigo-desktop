// Package repowiki wires the pipeline together: one CLI command, one SQLite
// generation per root, and read-only query helpers shared by the UI commands
// and the MCP server.
package repowiki

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/smallnest/pigo/internal/repowiki/analyzer"
	"github.com/smallnest/pigo/internal/repowiki/analyzer/golang"
	"github.com/smallnest/pigo/internal/repowiki/brief"
	"github.com/smallnest/pigo/internal/repowiki/cards"
	"github.com/smallnest/pigo/internal/repowiki/ingest"
	"github.com/smallnest/pigo/internal/repowiki/model"
	"github.com/smallnest/pigo/internal/repowiki/store"
)

// Event is one stdout NDJSON line during build (plan §2.2).
type Event struct {
	Type       string  `json:"type"`
	Root       string  `json:"root,omitempty"`
	Stage      string  `json:"stage,omitempty"`
	Done       int     `json:"done,omitempty"`
	Total      int     `json:"total,omitempty"`
	BuildID    int64   `json:"buildId,omitempty"`
	Cards      int     `json:"cards,omitempty"`
	Partial    int     `json:"partial,omitempty"`
	Confidence string  `json:"confidence,omitempty"`
	Code       string  `json:"code,omitempty"`
	Message    string  `json:"message,omitempty"`
	Tokens     int     `json:"tokens,omitempty"`
	USD        float64 `json:"usd,omitempty"`
	Skipped    bool    `json:"skipped,omitempty"`
}

// BuildOptions carries everything the CLI/UI passes to a build. The P1/P2
// fields are all optional: their zero values reproduce the P0 behaviour
// byte-for-byte (structure-only, zero network calls, no new tables written).
type BuildOptions struct {
	Roots       []string
	DataDir     string
	NoLLM       bool
	Incremental bool
	Emit        func(Event)

	// ExactDeps enables the P1 offline `go list` dependency graph. It is off by
	// default so a P0 build never shells out to the Go toolchain for edges.
	ExactDeps bool
	// Semantic is non-nil only when the CLI resolved a provider config. The
	// stage itself applies the privacy-consent / no-LLM gate.
	Semantic *SemanticRequest
}

func (o BuildOptions) emit(e Event) {
	if o.Emit != nil {
		o.Emit(e)
	}
}

// Build processes each root independently. A root whose lock is held emits a
// warning and is skipped rather than failing the whole multi-root build
// (plan §4.2).
func Build(ctx context.Context, opts BuildOptions) error {
	if len(opts.Roots) == 0 {
		return fmt.Errorf("repowiki: no --root given")
	}
	for _, root := range opts.Roots {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := buildOne(ctx, root, opts); err != nil {
			if errors.Is(err, store.ErrBuildInProgress) {
				opts.emit(Event{Type: "warning", Root: root, Code: "build_in_progress", Message: "another build holds this root's lock"})
				continue
			}
			return err
		}
	}
	return nil
}

func buildOne(ctx context.Context, rawRoot string, opts BuildOptions) error {
	root, err := store.CanonicalRoot(rawRoot)
	if err != nil {
		return err
	}
	opts.emit(Event{Type: "started", Root: root})

	s, err := store.Open(root, opts.DataDir, store.ModeReadWrite)
	if err != nil {
		return err
	}
	defer s.Close()

	return s.WithBuildLock(func() error {
		if _, err := s.StartupGC(); err != nil {
			return err
		}
		files, treeHash, err := ingest.Scan(root)
		if err != nil {
			return err
		}
		if opts.Incremental {
			if same, err := treeUnchanged(s, treeHash); err == nil && same {
				opts.emit(Event{Type: "done", Root: root, Skipped: true, Message: "tree hash unchanged"})
				return nil
			}
		}

		units, err := ingest.Units(files)
		if err != nil {
			return err
		}
		probe := golang.Probe(root)
		if !probe.Available {
			opts.emit(Event{Type: "warning", Root: root, Code: probe.Reason,
				Message: "Go toolchain unavailable or too old; degraded to go/ast overview"})
		}
		opts.emit(Event{Type: "progress", Root: root, Stage: "structure", Done: 0, Total: len(units)})

		// P2: merge go/ast symbols with the degraded Python/C/Java/TS/Vue
		// analyzers. For a Go-only repository the extra pass is a no-op, so P0
		// output is unchanged (registry renumbers ids into one collision-free
		// space).
		symbols, err := analyzer.AnalyzeAll(root, units, files)
		if err != nil {
			return err
		}
		built, err := cards.BuildStructureCards(root, units, symbols, files)
		if err != nil {
			return err
		}

		// True incremental reuse (plan §7): units whose input hash is unchanged
		// keep their previous card rows verbatim, including semantic bodies, so
		// an update never re-calls the LLM for untouched directories. Only
		// changed units are rebuilt and re-enriched.
		oldID, hasOld, err := s.ActiveBuildID()
		if err != nil {
			return err
		}
		reuse := map[string]bool{}
		if opts.Incremental && hasOld {
			if m, uerr := unchangedUnits(s, oldID, units); uerr == nil {
				reuse = m
			}
		}
		builtChanged := built
		if len(reuse) > 0 {
			builtChanged = changedCards(built, reuse)
		}

		buildID, err := s.BeginBuild(treeHash)
		if err != nil {
			return err
		}
		jobID := fmt.Sprintf("build-%d", buildID)
		if err := StartJob(s, jobID, "build", len(built), 0); err != nil {
			_ = s.AbortBuild(buildID)
			return err
		}
		if err := writeRows(s, buildID, files, units, symbols, builtChanged); err != nil {
			_ = s.AbortBuild(buildID)
			return err
		}
		reused := 0
		if len(reuse) > 0 {
			reused, err = copyUnchangedCards(s, oldID, buildID, reuse)
			if err != nil {
				_ = s.AbortBuild(buildID)
				return err
			}
			opts.emit(Event{Type: "progress", Root: root, Stage: "incremental",
				Done: reused, Total: len(built)})
		}

		// P1 exact dependency edges (offline `go list`, never x/tools). A
		// missing/broken toolchain degrades to zero edges, not a failed build.
		if opts.ExactDeps && probe.Available {
			if deps, derr := golang.ExactDependencies(root); derr == nil && len(deps) > 0 {
				if err := WriteDependencyEdges(s, buildID, deps); err != nil {
					_ = s.AbortBuild(buildID)
					return err
				}
			}
		}

		// P1 semantic cards: gated on provider + privacy consent + !no-llm.
		// Must run before CommitBuild because CommitBuild rebuilds cards_fts
		// from cards.search_text within the same transaction.
		confidence := "overview"
		var sem SemanticOutcome
		if opts.Semantic != nil && opts.Semantic.ShouldRun(true, opts.NoLLM) {
			// A failed semantic stage must degrade to structural cards, never
			// fail the whole build (plan §12 P1).
			var serr error
			sem, serr = EnrichCards(ctx, s, buildID, root, units, builtChanged, *opts.Semantic, opts.emit)
			if serr != nil {
				sem.Partial = true
				if sem.Reason == "" {
					sem.Reason = serr.Error()
				}
				opts.emit(Event{Type: "warning", Root: root, Code: "semantic_failed",
					Message: "kept structural cards: " + serr.Error()})
			}
			opts.emit(Event{Type: "progress", Root: root, Stage: "semantic",
				Done: sem.Enriched, Total: len(builtChanged), Tokens: sem.Tokens, USD: sem.USD,
				Message: sem.Reason})
		}

		// Guides/export/stats need the complete generation, including the
		// unchanged cards copied above and any semantic bodies just written.
		builtAll := built
		if reused > 0 {
			all, lerr := loadCards(s, buildID)
			if lerr != nil {
				_ = s.AbortBuild(buildID)
				return lerr
			}
			builtAll = all
		}
		guides := GenerateGuides(root, units, builtAll)
		if err := WriteGuides(s, buildID, guides); err != nil {
			_ = s.AbortBuild(buildID)
			return err
		}
		_ = UpdateJob(s, jobID, "ok", len(builtAll), sem.Tokens)

		stats := map[string]any{
			"files": len(files), "units": len(units), "symbols": len(symbols),
			"cards": len(builtAll), "confidence": confidence,
			"toolchain": probe.Available, "no_llm": opts.NoLLM,
			"guides": len(guides), "exact_deps": opts.ExactDeps && probe.Available,
			"incremental_reused": reused,
			"semantic_enriched":  sem.Enriched, "semantic_calls": sem.Calls,
			"semantic_tokens": sem.Tokens, "semantic_usd": sem.USD,
			"semantic_partial": sem.Partial, "job_id": jobID,
		}
		if err := s.CommitBuild(buildID, stats); err != nil {
			_ = s.AbortBuild(buildID)
			return err
		}
		if err := exportCards(s, builtAll); err != nil {
			return err
		}
		if err := exportGuides(s, guides); err != nil {
			return err
		}
		if _, err := brief.WriteFor(root, opts.DataDir); err != nil {
			return err
		}
		opts.emit(Event{Type: "done", Root: root, BuildID: buildID, Cards: len(builtAll),
			Confidence: confidence, Partial: boolInt(sem.Partial), Tokens: sem.Tokens, USD: sem.USD})
		return nil
	})
}

// exportGuides writes the three Markdown pages into the app-data guide/
// directory so Export() (plan §4.3) can copy them out verbatim.
func exportGuides(s *store.Store, guides []model.Guide) error {
	dir := filepath.Join(s.Dir, "guide")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, g := range guides {
		if err := os.WriteFile(filepath.Join(dir, g.Slug+".md"), []byte(g.BodyMD), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func treeUnchanged(s *store.Store, treeHash string) (bool, error) {
	id, ok, err := s.ActiveBuildID()
	if err != nil || !ok {
		return false, err
	}
	var h string
	err = s.DB().QueryRow(`SELECT tree_hash FROM builds WHERE id = ?`, id).Scan(&h)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return h == treeHash, err
}

// unchangedUnits returns the unit IDs whose input hash is identical to the
// previous generation. Their cards (including semantic bodies) can be reused.
func unchangedUnits(s *store.Store, oldID int64, units []model.Unit) (map[string]bool, error) {
	rows, err := s.DB().Query(`SELECT id, input_hash FROM units WHERE build_id = ?`, oldID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	old := map[string]string{}
	for rows.Next() {
		var id, hash string
		if err := rows.Scan(&id, &hash); err != nil {
			return nil, err
		}
		old[id] = hash
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, u := range units {
		if hash, ok := old[u.ID]; ok && hash != "" && hash == u.InputHash {
			out[u.ID] = true
		}
	}
	return out, nil
}

// changedCards keeps only cards that must be rebuilt; reused units are copied
// from the previous generation instead.
func changedCards(built []model.Card, reuse map[string]bool) []model.Card {
	out := make([]model.Card, 0, len(built))
	for _, c := range built {
		if !reuse[c.UnitID] {
			out = append(out, c)
		}
	}
	return out
}

// copyUnchangedCards copies card rows and their snippets for reused units into
// the new generation inside one transaction. Card IDs are stable (`card:<unit>`),
// and changed units are excluded from writeRows, so there is no PK conflict.
func copyUnchangedCards(s *store.Store, oldID, newID int64, reuse map[string]bool) (int, error) {
	if len(reuse) == 0 {
		return 0, nil
	}
	ids := make([]string, 0, len(reuse))
	for id := range reuse {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, 0, len(ids)+2)
	args = append(args, newID, oldID)
	for _, id := range ids {
		args = append(args, id)
	}

	tx, err := s.DB().Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	res, err := tx.Exec(`INSERT INTO cards
		(build_id,id,unit_id,type,title,summary,body_json,search_text,input_hash,prompt_ver,engine,confidence,updated_at)
		SELECT ?, id, unit_id, type, title, summary, body_json, search_text, input_hash, prompt_ver, engine, confidence, updated_at
		FROM cards WHERE build_id = ? AND unit_id IN (`+placeholders+`)`, args...)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()

	if _, err := tx.Exec(`INSERT OR IGNORE INTO card_snippets
		(build_id,card_id,file_path,symbol_key,start_line,end_line,frag_hash)
		SELECT ?, s.card_id, s.file_path, s.symbol_key, s.start_line, s.end_line, s.frag_hash
		FROM card_snippets s
		JOIN cards c ON c.build_id = s.build_id AND c.id = s.card_id
		WHERE s.build_id = ? AND c.unit_id IN (`+placeholders+`)`, args...); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return int(n), nil
}

// loadCards reads a whole generation after incremental copies and semantic
// enrichment, so guides/export/stats see the same rows FTS will index.
func loadCards(s *store.Store, buildID int64) ([]model.Card, error) {
	rows, err := s.DB().Query(`SELECT id,unit_id,type,title,summary,body_json,search_text,
		input_hash,prompt_ver,engine,confidence,updated_at
		FROM cards WHERE build_id = ? ORDER BY id`, buildID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Card
	for rows.Next() {
		var c model.Card
		if err := rows.Scan(&c.ID, &c.UnitID, &c.Type, &c.Title, &c.Summary, &c.BodyJSON,
			&c.SearchText, &c.InputHash, &c.PromptVer, &c.Engine, &c.Confidence, &c.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func writeRows(s *store.Store, buildID int64, files []model.File, units []model.Unit, symbols []model.Symbol, built []model.Card) error {
	tx, err := s.DB().Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	fstmt, err := tx.Prepare(`INSERT INTO files(build_id,path,blob_hash,lang,kind,excluded) VALUES(?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer fstmt.Close()
	for _, f := range files {
		if _, err := fstmt.Exec(buildID, f.Path, f.BlobHash, f.Lang, f.Kind, boolInt(f.Excluded)); err != nil {
			return err
		}
	}
	ustmt, err := tx.Prepare(`INSERT INTO units(build_id,id,kind,display_name,lang,engine,confidence,root_dir,input_hash) VALUES(?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer ustmt.Close()
	for _, u := range units {
		if _, err := ustmt.Exec(buildID, u.ID, u.Kind, u.DisplayName, u.Lang, u.Engine, u.Confidence, u.RootDir, u.InputHash); err != nil {
			return err
		}
	}
	sstmt, err := tx.Prepare(`INSERT INTO symbols(build_id,id,unit_id,file_path,symbol_key,name,kind,start_line,end_line,exported,doc) VALUES(?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer sstmt.Close()
	for _, sym := range symbols {
		if _, err := sstmt.Exec(buildID, sym.ID, sym.UnitID, sym.FilePath, sym.SymbolKey, sym.Name,
			sym.Kind, sym.StartLine, sym.EndLine, boolInt(sym.Exported), sym.Doc); err != nil {
			return err
		}
	}
	cstmt, err := tx.Prepare(`INSERT INTO cards(build_id,id,unit_id,type,title,summary,body_json,search_text,input_hash,prompt_ver,engine,confidence,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer cstmt.Close()
	snip, err := tx.Prepare(`INSERT OR IGNORE INTO card_snippets(build_id,card_id,file_path,symbol_key,start_line,end_line,frag_hash) VALUES(?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer snip.Close()
	for _, c := range built {
		if _, err := cstmt.Exec(buildID, c.ID, c.UnitID, c.Type, c.Title, c.Summary, c.BodyJSON, c.SearchText,
			c.InputHash, c.PromptVer, c.Engine, c.Confidence, c.UpdatedAt); err != nil {
			return err
		}
		for _, ev := range c.Evidence {
			if _, err := snip.Exec(buildID, c.ID, ev.Path, ev.SymbolKey, ev.StartLine, ev.EndLine, ""); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func exportCards(s *store.Store, built []model.Card) error {
	dir := filepath.Join(s.Dir, "cards")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, c := range built {
		name := strings.NewReplacer("/", "_", "\\", "_", ":", "_", " ", "_").Replace(c.ID)
		var pretty any
		if err := json.Unmarshal([]byte(c.BodyJSON), &pretty); err != nil {
			pretty = map[string]any{"id": c.ID, "summary": c.Summary}
		}
		b, _ := json.MarshalIndent(pretty, "", "  ")
		if err := os.WriteFile(filepath.Join(dir, name+".json"), append(b, '\n'), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
