package repowiki

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/smallnest/pigo/internal/repowiki/analyzer/golang"
	"github.com/smallnest/pigo/internal/repowiki/model"
	"github.com/smallnest/pigo/internal/repowiki/store"
)

// ── Guide pages (plan §12 P1) ─────────────────────────────────────────────
// Three deterministic Markdown pages are written in the same build generation
// as the cards, so a rollback of active_build_id also rolls back the guides.

func GenerateGuides(root string, units []model.Unit, built []model.Card) []model.Guide {
	langs := map[string]int{}
	for _, u := range units {
		if u.Lang != "" {
			langs[u.Lang]++
		}
	}
	var langLines []string
	keys := make([]string, 0, len(langs))
	for k := range langs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		langLines = append(langLines, fmt.Sprintf("- %s: %d units", k, langs[k]))
	}

	overview := strings.Join([]string{
		"# Repository overview",
		"",
		fmt.Sprintf("Root: `%s`", root),
		fmt.Sprintf("Units: %d · Cards: %d", len(units), len(built)),
		"",
		"## Languages",
		"",
		strings.Join(langLines, "\n"),
		"",
	}, "\n")

	var arch []string
	arch = append(arch, "# Architecture", "", "Structure cards by unit:", "")
	for _, c := range built {
		arch = append(arch, fmt.Sprintf("- **%s** (%s): %s", c.Title, c.Type, c.Summary))
	}
	arch = append(arch, "")

	onboarding := strings.Join([]string{
		"# Onboarding",
		"",
		"1. Run `pigo repowiki build --root <abs> --no-llm` (structure-only, zero credentials).",
		"2. Use `search_knowledge` / `get_unit_card` through the Repo Wiki MCP tools.",
		"3. Every claim carries `evidence` (path + line range); open it with `files.openAtLine`.",
		"4. `overview` / `degraded` confidence means no language server was available —",
		"   treat the card as a map, not as an authoritative spec.",
		"",
	}, "\n")

	return []model.Guide{
		{Slug: "overview", Title: "Repository overview", BodyMD: overview},
		{Slug: "architecture", Title: "Architecture", BodyMD: strings.Join(arch, "\n")},
		{Slug: "onboarding", Title: "Onboarding", BodyMD: onboarding},
	}
}

func WriteGuides(s *store.Store, buildID int64, guides []model.Guide) error {
	stmt, err := s.DB().Prepare(`INSERT INTO guides(build_id,slug,title,body_md) VALUES(?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, g := range guides {
		if _, err := stmt.Exec(buildID, g.Slug, g.Title, g.BodyMD); err != nil {
			return err
		}
	}
	return nil
}

// ── Budget, privacy consent and LLM call ledger (plan §12 P1) ─────────────

type Budget struct {
	MaxUSD           float64
	MaxTokens        int
	PrivacyConsent   bool
	StructuredOutput string
}

func ParseBudget(raw map[string]any, structured string) Budget {
	b := Budget{StructuredOutput: structured}
	if len(raw) == 0 {
		return b
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return b
	}
	var decoded struct {
		MaxUSD         float64 `json:"maxUSD"`
		MaxTokens      int     `json:"maxTokens"`
		PrivacyConsent bool    `json:"privacyConsent"`
	}
	if err := json.Unmarshal(encoded, &decoded); err == nil {
		b.MaxUSD = decoded.MaxUSD
		b.MaxTokens = decoded.MaxTokens
		b.PrivacyConsent = decoded.PrivacyConsent
	}
	return b
}

// AllowsLLM is the privacy/cost gate for semantic cards. Without explicit
// consent (or without a provider) the build stays structure-only.
func (b Budget) AllowsLLM(hasProvider bool) bool {
	return hasProvider && b.PrivacyConsent
}

func (b Budget) Exceeded(usd float64, tokens int) bool {
	if b.MaxUSD > 0 && usd > b.MaxUSD {
		return true
	}
	if b.MaxTokens > 0 && tokens > b.MaxTokens {
		return true
	}
	return false
}

func RecordLLMCall(s *store.Store, jobID, stage, modelName, endpoint, apiStyle, structuredMode string,
	inTokens, outTokens, latencyMS int, cacheHit bool) error {
	_, err := s.DB().Exec(`INSERT INTO llm_calls
		(job_id,stage,model,endpoint,api_style,structured_mode,in_tokens,out_tokens,
		 latency_ms,cache_hit,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		jobID, stage, modelName, endpoint, apiStyle, structuredMode,
		inTokens, outTokens, latencyMS, boolInt(cacheHit), time.Now().UTC().Format(time.RFC3339))
	return err
}

func LLMCallCount(s *store.Store) (int, error) {
	var n int
	err := s.DB().QueryRow(`SELECT COUNT(*) FROM llm_calls`).Scan(&n)
	return n, err
}

// ── Overlay edits and stale tracking (plan §12 P1) ────────────────────────

type Overlay struct {
	UnitID     string `json:"unitId"`
	Path       string `json:"path"`
	SourceHash string `json:"sourceHash"`
	UpdatedAt  string `json:"updatedAt"`
}

func overlayStore(root, dataDir string) (*store.Store, error) {
	st, err := Status(root, dataDir)
	if err != nil {
		return nil, err
	}
	if !st.Built {
		return nil, store.ErrNotBuilt
	}
	return store.Open(root, dataDir, store.ModeReadWrite)
}

// SetOverlay persists a user-authored Markdown supplement for a unit. Content
// is written under <root-data>/overlays/<unit>.md and the relative path is
// recorded in overlay_meta; GetCard then merges it back. sourceHash should be
// the card's input_hash at edit time so StaleOverlays can detect later rebuilds.
func SetOverlay(root, dataDir, unitID, content, sourceHash string) error {
	if strings.TrimSpace(unitID) == "" {
		return fmt.Errorf("repowiki: overlay unit is required")
	}
	s, err := overlayStore(root, dataDir)
	if err != nil {
		return err
	}
	defer s.Close()
	dir := filepath.Join(s.Dir, "overlays")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// A unit id like "dir:src" becomes "dir_src.md" — a safe, flat filename.
	name := strings.NewReplacer("/", "_", "\\", "_", ":", "_", " ", "_").Replace(unitID) + ".md"
	rel := filepath.ToSlash(filepath.Join("overlays", name))
	if err := os.WriteFile(filepath.Join(s.Dir, filepath.FromSlash(rel)), []byte(content), 0o644); err != nil {
		return err
	}
	_, err = s.DB().Exec(`INSERT INTO overlay_meta(unit_id,path,source_hash,updated_at)
		VALUES(?,?,?,?) ON CONFLICT(unit_id) DO UPDATE SET
		path=excluded.path, source_hash=excluded.source_hash, updated_at=excluded.updated_at`,
		unitID, rel, sourceHash, time.Now().UTC().Format(time.RFC3339))
	return err
}

func ListOverlays(root, dataDir string) ([]Overlay, error) {
	s, err := store.Open(root, dataDir, store.ModeReadOnly)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	rows, err := s.DB().Query(`SELECT unit_id,path,COALESCE(source_hash,''),COALESCE(updated_at,'') FROM overlay_meta ORDER BY unit_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Overlay
	for rows.Next() {
		var o Overlay
		if err := rows.Scan(&o.UnitID, &o.Path, &o.SourceHash, &o.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func DeleteOverlay(root, dataDir, unitID string) error {
	s, err := overlayStore(root, dataDir)
	if err != nil {
		return err
	}
	defer s.Close()
	var path string
	if err := s.DB().QueryRow(`SELECT path FROM overlay_meta WHERE unit_id = ?`, unitID).Scan(&path); err == nil && path != "" {
		clean := filepath.ToSlash(filepath.Clean(path))
		if !filepath.IsAbs(path) && !strings.HasPrefix(clean, "../") {
			_ = os.Remove(filepath.Join(s.Dir, filepath.FromSlash(clean)))
		}
	}
	_, err = s.DB().Exec(`DELETE FROM overlay_meta WHERE unit_id = ?`, unitID)
	return err
}

// StaleOverlays compares each overlay's source_hash with the current card's
// input_hash; a mismatch is a stale user edit (plan §12 P1).
func StaleOverlays(root, dataDir string) ([]string, error) {
	s, err := store.Open(root, dataDir, store.ModeReadOnly)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	id, ok, err := s.ActiveBuildID()
	if err != nil || !ok {
		return nil, err
	}
	rows, err := s.DB().Query(`SELECT o.unit_id, o.source_hash, c.input_hash
		FROM overlay_meta o JOIN cards c ON c.build_id = ? AND c.unit_id = o.unit_id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var stale []string
	for rows.Next() {
		var unit, src, current string
		if err := rows.Scan(&unit, &src, &current); err != nil {
			return nil, err
		}
		if src != "" && src != current {
			stale = append(stale, unit)
		}
	}
	return stale, rows.Err()
}

// ── Jobs and real resume (plan §12 P1) ────────────────────────────────────

type Job struct {
	ID          string
	Type        string
	Status      string
	Cursor      string
	Total       int
	Done        int
	TokenUsed   int
	TokenBudget int
	Error       string
}

func StartJob(s *store.Store, id, typ string, total, tokenBudget int) error {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.DB().Exec(`INSERT INTO jobs
		(id,type,status,cursor,total,done,token_used,token_budget,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET
		status=excluded.status, cursor=excluded.cursor, total=excluded.total,
		token_budget=excluded.token_budget, updated_at=excluded.updated_at`,
		id, typ, "running", "0", total, 0, 0, tokenBudget, now, now)
	return err
}

func UpdateJob(s *store.Store, id, status string, done, tokens int) error {
	_, err := s.DB().Exec(`UPDATE jobs SET status=?, done=?, token_used=?, updated_at=? WHERE id=?`,
		status, done, tokens, time.Now().UTC().Format(time.RFC3339), id)
	return err
}

func GetJob(s *store.Store, id string) (Job, error) {
	var j Job
	err := s.DB().QueryRow(`SELECT id,type,status,COALESCE(cursor,''),total,done,
		token_used,token_budget,COALESCE(error,'') FROM jobs WHERE id = ?`, id).Scan(
		&j.ID, &j.Type, &j.Status, &j.Cursor, &j.Total, &j.Done,
		&j.TokenUsed, &j.TokenBudget, &j.Error)
	return j, err
}

// ── Exact dependency edges (plan §12 P1) ─────────────────────────────────

func firstSymbolID(s *store.Store, buildID int64, unitID string) int64 {
	var id int64
	_ = s.DB().QueryRow(`SELECT id FROM symbols WHERE build_id = ? AND unit_id = ? ORDER BY id LIMIT 1`,
		buildID, unitID).Scan(&id)
	return id
}

func WriteDependencyEdges(s *store.Store, buildID int64, deps []golang.DepPair) error {
	stmt, err := s.DB().Prepare(`INSERT OR IGNORE INTO edges
		(build_id,src_symbol,dst_symbol,type,origin,confidence,evidence_json)
		VALUES(?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, d := range deps {
		src := firstSymbolID(s, buildID, d.FromUnit)
		dst := firstSymbolID(s, buildID, d.ToUnit)
		if src == 0 || dst == 0 {
			continue
		}
		evidence, _ := json.Marshal(map[string]string{"import": d.ImportPath})
		if _, err := stmt.Exec(buildID, src, dst, "imports", "go-list", 1.0, string(evidence)); err != nil {
			return err
		}
	}
	return nil
}

// ── Cross-root graph (plan §12 P2) ────────────────────────────────────────

type GraphNode struct {
	ID     string `json:"id"`
	Root   string `json:"root"`
	UnitID string `json:"unitId"`
	Title  string `json:"title"`
}

type GraphEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
	Type string `json:"type"`
}

type Graph struct {
	Roots []string    `json:"roots"`
	Nodes []GraphNode `json:"nodes"`
	Edges []GraphEdge `json:"edges"`
}

// BuildGraph produces a deterministic unit graph. Intra-root edges come from
// exact Go imports; cross-root edges connect units that share a source file
// path, which is the practical signal for a monorepo split across roots.
func BuildGraph(roots []string, dataDir string) (Graph, error) {
	// Never return nil slices: encoding/json renders them as `null`, but the
	// desktop renderer reads `graph.nodes.length` / `graph.edges.length` and
	// would crash on an empty (or not-yet-built) repository.
	g := Graph{
		Roots: append([]string(nil), roots...),
		Nodes: []GraphNode{},
		Edges: []GraphEdge{},
	}
	filesByUnit := map[string][]string{}
	for _, root := range roots {
		canonical, err := store.CanonicalRoot(root)
		if err != nil {
			return Graph{}, err
		}
		s, err := store.Open(canonical, dataDir, store.ModeReadOnly)
		if err != nil {
			if errors.Is(err, store.ErrNotBuilt) {
				continue
			}
			return Graph{}, err
		}
		buildID, ok, err := s.ActiveBuildID()
		if err != nil || !ok {
			_ = s.Close()
			continue
		}
		rows, err := s.DB().Query(`SELECT id, COALESCE(display_name,''), COALESCE(root_dir,'')
			FROM units WHERE build_id = ? ORDER BY id`, buildID)
		if err != nil {
			_ = s.Close()
			return Graph{}, err
		}
		for rows.Next() {
			var id, name, dir string
			if err := rows.Scan(&id, &name, &dir); err != nil {
				_ = rows.Close()
				_ = s.Close()
				return Graph{}, err
			}
			title := name
			if title == "" {
				title = id
			}
			g.Nodes = append(g.Nodes, GraphNode{
				ID:     store.RootHash(canonical) + "::" + id,
				Root:   canonical,
				UnitID: id,
				Title:  title,
			})
		}
		_ = rows.Close()

		snippets, err := s.DB().Query(`SELECT DISTINCT card_id, file_path FROM card_snippets WHERE build_id = ?`, buildID)
		if err == nil {
			for snippets.Next() {
				var cardID, path string
				if err := snippets.Scan(&cardID, &path); err == nil {
					// card ids are "card:<unit id>" while graph node ids are
					// "<root hash>::<unit id>". Without stripping the prefix the
					// shared_file edges point at non-existent nodes and the
					// cross-root graph stays empty (P2 visualization fix).
					unitID := strings.TrimPrefix(cardID, "card:")
					key := store.RootHash(canonical) + "::" + unitID
					filesByUnit[key] = append(filesByUnit[key], path)
				}
			}
			_ = snippets.Close()
		}
		_ = s.Close()

		// ExactDependencies degrades to no edges when the Go toolchain is
		// unavailable or the module is unparseable; that must not fail a
		// read-only graph query.
		if deps, err := golang.ExactDependencies(canonical); err == nil {
			for _, dep := range deps {
				g.Edges = append(g.Edges, GraphEdge{
					From: store.RootHash(canonical) + "::" + dep.FromUnit,
					To:   store.RootHash(canonical) + "::" + dep.ToUnit,
					Type: "imports",
				})
			}
		}
	}

	// Cross-root relation: two units in different roots mentioning the same
	// relative file path are related (split packages / shared fixtures).
	byPath := map[string][]string{}
	for unit, paths := range filesByUnit {
		for _, p := range paths {
			byPath[filepath.ToSlash(p)] = append(byPath[filepath.ToSlash(p)], unit)
		}
	}
	pathKeys := make([]string, 0, len(byPath))
	for k := range byPath {
		pathKeys = append(pathKeys, k)
	}
	sort.Strings(pathKeys)
	seen := map[string]bool{}
	for _, p := range pathKeys {
		units := byPath[p]
		for i := range units {
			for j := i + 1; j < len(units); j++ {
				if strings.SplitN(units[i], "::", 2)[0] == strings.SplitN(units[j], "::", 2)[0] {
					continue
				}
				key := units[i] + "=>" + units[j] + ":" + p
				if seen[key] {
					continue
				}
				seen[key] = true
				g.Edges = append(g.Edges, GraphEdge{From: units[i], To: units[j], Type: "shared_file"})
			}
		}
	}
	sort.Slice(g.Edges, func(i, j int) bool {
		if g.Edges[i].From != g.Edges[j].From {
			return g.Edges[i].From < g.Edges[j].From
		}
		return g.Edges[i].To < g.Edges[j].To
	})
	return g, nil
}

func ExportGraph(roots []string, dataDir, outDir string) (string, error) {
	g, err := BuildGraph(roots, dataDir)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", err
	}
	b, err := json.MarshalIndent(g, "", "  ")
	if err != nil {
		return "", err
	}
	path := filepath.Join(outDir, "graph.json")
	if err := os.WriteFile(path, append(b, '\n'), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// GraphStats is a compact P2 evaluation signal used by the benchmark.
func GraphStats(g Graph) string {
	return strconv.Itoa(len(g.Nodes)) + " nodes / " + strconv.Itoa(len(g.Edges)) + " edges"
}
