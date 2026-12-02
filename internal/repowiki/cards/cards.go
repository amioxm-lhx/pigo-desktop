// Package cards builds structural (no-LLM) cards from analyzer facts and
// validates every evidence item against the real source file (plan §5.1, §5.2).
package cards

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/smallnest/pigo/internal/repowiki/index"
	"github.com/smallnest/pigo/internal/repowiki/model"
	"github.com/smallnest/pigo/internal/repowiki/store"
	"github.com/smallnest/pigo/internal/repowiki/textutil"
)

// errNoTextEvidence marks a unit that has no quotable text file at all (for
// example a directory containing only images). Such a unit is skipped instead
// of aborting the whole build: a card without verifiable evidence would break
// the "evidence 100% valid" invariant.
var errNoTextEvidence = errors.New("no readable text file for evidence")

// BuildStructureCards produces one overview card per unit. Every card carries
// at least one evidence item that passed ValidateEvidence, so the P0 acceptance
// criterion "evidence 100% valid" holds by construction. Units made only of
// binary/generated blobs produce no card.
func BuildStructureCards(root string, units []model.Unit, symbols []model.Symbol, files []model.File) ([]model.Card, error) {
	byUnit := map[string][]model.Symbol{}
	for _, s := range symbols {
		byUnit[s.UnitID] = append(byUnit[s.UnitID], s)
	}
	filesByDir := map[string][]model.File{}
	for _, f := range files {
		filesByDir[dirOf(f.Path)] = append(filesByDir[dirOf(f.Path)], f)
	}

	out := make([]model.Card, 0, len(units))
	for _, u := range units {
		unitFiles := filesByDir[u.RootDir]
		if len(unitFiles) == 0 {
			continue
		}
		syms := byUnit[u.ID]
		sort.Slice(syms, func(i, j int) bool { return syms[i].ID < syms[j].ID })

		// Dependencies come from syntax-level imports only; degraded mode does
		// not resolve them to packages (plan §3.1).
		deps := collectImports(root, unitFiles)
		entrypoints := exportedNames(syms, "func")
		responsibilities := exportedNames(syms, "")

		ev, err := makeEvidence(root, unitFiles, syms)
		if err != nil {
			if errors.Is(err, errNoTextEvidence) {
				continue
			}
			return nil, fmt.Errorf("repowiki: unit %s: %w", u.ID, err)
		}

		summary := buildSummary(u, syms, deps)
		source := u.Lang
		if source == "" || source == "other" {
			source = "filesystem"
		}
		if strings.HasPrefix(u.Engine, "go-ast") {
			source = "go"
		}
		body := model.CardBody{
			ID: "card:" + u.ID, Type: "overview", Title: u.DisplayName,
			Summary:          summary,
			Responsibilities: clipList(responsibilities, 8),
			Entrypoints:      clipList(entrypoints, 8),
			Dependencies:     clipList(deps, 12),
			Constraints:      []string{"degraded overview: no cross-package resolution"},
			Engine:           u.Engine, Confidence: u.Confidence,
			Sources: []string{source}, Evidence: []model.Evidence{ev},
		}
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		// Include a bounded slice of the unit's own text. Doc comments and
		// Chinese identifiers live in the file body, not in symbol names;
		// without them CJK phrase queries would recall nothing (plan §8.1).
		searchText := index.Segment(strings.Join([]string{
			u.DisplayName, summary,
			strings.Join(responsibilities, " "), strings.Join(deps, " "),
			docsOf(syms), unitText(root, unitFiles),
		}, " \n "))

		out = append(out, model.Card{
			ID: "card:" + u.ID, UnitID: u.ID, Type: "overview",
			Title: u.DisplayName, Summary: summary,
			BodyJSON: string(b), SearchText: searchText,
			InputHash: u.InputHash, PromptVer: store.PromptVer,
			Engine: u.Engine, Confidence: u.Confidence,
			UpdatedAt: time.Now().UTC().Format(time.RFC3339),
			Evidence:  []model.Evidence{ev}, Sources: []string{source},
		})
	}
	return out, nil
}

// LoadBody decodes cards.body_json for the query/MCP layer.
func LoadBody(c model.Card) (model.CardBody, error) {
	var b model.CardBody
	err := json.Unmarshal([]byte(c.BodyJSON), &b)
	return b, err
}

// unitText reads a bounded head of each source/doc/config file. It keeps the
// FTS index small while making comments, Chinese identifiers and prose
// searchable. Binary/generated files were already filtered by ingest.Scan;
// the extra sniff protects against files with a misleading extension.
func unitText(root string, files []model.File) string {
	const perFileCap = 4096
	var parts []string
	for _, f := range files {
		if f.Kind != "source" && f.Kind != "doc" && f.Kind != "config" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f.Path)))
		if err != nil || textutil.IsBinary(b) {
			continue
		}
		s := sanitizeUTF8(string(b))
		if len(s) > perFileCap {
			s = s[:perFileCap]
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, " \n ")
}

func collectImports(root string, files []model.File) []string {
	seen := map[string]bool{}
	var out []string
	for _, f := range files {
		if f.Lang != "go" || !strings.HasSuffix(f.Path, ".go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root, filepath.FromSlash(f.Path)), nil, parser.ImportsOnly)
		if err != nil {
			continue
		}
		for _, imp := range parsed.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	sort.Strings(out)
	return out
}

func exportedNames(syms []model.Symbol, kind string) []string {
	var out []string
	for _, s := range syms {
		if s.Exported && (kind == "" || s.Kind == kind) {
			out = append(out, s.Name)
		}
	}
	return out
}

func docsOf(syms []model.Symbol) string {
	var parts []string
	for _, s := range syms {
		if s.Doc != "" {
			parts = append(parts, s.Name+" "+s.Doc)
		}
	}
	return strings.Join(parts, " ")
}

func buildSummary(u model.Unit, syms []model.Symbol, deps []string) string {
	var names []string
	for _, s := range syms {
		if s.Exported {
			names = append(names, s.Name)
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s 共 %d 个声明", u.DisplayName, len(syms))
	if len(names) > 0 {
		fmt.Fprintf(&b, "，导出符号：%s", strings.Join(clipList(names, 8), "、"))
	}
	if len(deps) > 0 {
		fmt.Fprintf(&b, "；依赖：%s", strings.Join(clipList(deps, 5), "、"))
	}
	b.WriteString("。结构概览（未做跨包解析）。")
	return clip(b.String(), 300)
}

// makeEvidence picks the first exported symbol's line range when possible,
// otherwise the head of the first text file. Every candidate is verified
// against disk before it is accepted; binary blobs are skipped because they
// can never yield a quotable evidence item.
func makeEvidence(root string, files []model.File, syms []model.Symbol) (model.Evidence, error) {
	var candidates []model.File
	for _, f := range files {
		if f.Kind == "source" || f.Kind == "config" || f.Kind == "doc" {
			candidates = append(candidates, f)
		}
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].Path < candidates[j].Path })
	if len(candidates) == 0 {
		return model.Evidence{}, errNoTextEvidence
	}

	// Preferred evidence: an exported symbol's own declaration range.
	for _, s := range syms {
		if !s.Exported {
			continue
		}
		f := findFile(candidates, s.FilePath)
		if f.Path == "" {
			continue
		}
		if ev, err := quoteEvidence(root, f.Path, s.StartLine, s.EndLine, s.SymbolKey); err == nil {
			return ev, nil
		}
	}

	// Fallback: the head of the first file whose bytes are actually text.
	for _, f := range candidates {
		end := minInt(maxInt(f.LineCount, 1), 3)
		if ev, err := quoteEvidence(root, f.Path, 1, end, ""); err == nil {
			return ev, nil
		}
	}
	return model.Evidence{}, errNoTextEvidence
}

// quoteEvidence builds and validates one evidence item. A failure simply
// means "try the next candidate", never "fail the build".
func quoteEvidence(root, rel string, start, end int, symbolKey string) (model.Evidence, error) {
	quote, err := readQuote(root, rel, start, end)
	if err != nil {
		return model.Evidence{}, err
	}
	ev := model.Evidence{
		Path: rel, SymbolKey: symbolKey,
		StartLine: start, EndLine: end, Quote: clip(quote, 200),
	}
	if err := ValidateEvidence(root, ev); err != nil {
		return model.Evidence{}, err
	}
	return ev, nil
}

func findFile(files []model.File, path string) model.File {
	for _, f := range files {
		if f.Path == path {
			return f
		}
	}
	return model.File{}
}

func readQuote(root, rel string, start, end int) (string, error) {
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return "", err
	}
	if textutil.IsBinary(b) {
		return "", fmt.Errorf("evidence file is binary: %s", rel)
	}
	lines := strings.Split(sanitizeUTF8(string(b)), "\n")
	if start < 1 || end > len(lines) || start > end {
		return "", fmt.Errorf("evidence range %d-%d outside %s (%d lines)", start, end, rel, len(lines))
	}
	return strings.Join(lines[start-1:end], "\n"), nil
}

// ValidateEvidence enforces plan §5.2. Path must stay inside root, the range
// must exist, and a quote must be a normalized substring of that range.
func ValidateEvidence(root string, ev model.Evidence) error {
	if ev.Path == "" || filepath.IsAbs(ev.Path) || strings.Contains(ev.Path, "..") {
		return fmt.Errorf("evidence path %q is not a safe relative path", ev.Path)
	}
	abs := filepath.Join(root, filepath.FromSlash(ev.Path))
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		rootReal, _ := filepath.EvalSymlinks(root)
		if rootReal != "" && !strings.HasPrefix(real, rootReal+string(os.PathSeparator)) && real != rootReal {
			return fmt.Errorf("evidence path %q escapes root", ev.Path)
		}
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return fmt.Errorf("evidence file unreadable: %w", err)
	}
	lines := strings.Split(sanitizeUTF8(string(b)), "\n")
	if ev.StartLine < 1 || ev.EndLine > len(lines) || ev.StartLine > ev.EndLine {
		return fmt.Errorf("evidence range %d-%d invalid (%d lines)", ev.StartLine, ev.EndLine, len(lines))
	}
	if ev.Quote != "" {
		slice := strings.Join(lines[ev.StartLine-1:ev.EndLine], "\n")
		if !strings.Contains(normalize(slice), normalize(ev.Quote)) {
			return fmt.Errorf("evidence quote not found in %s:%d-%d", ev.Path, ev.StartLine, ev.EndLine)
		}
	}
	return nil
}

func normalize(s string) string { return strings.Join(strings.Fields(s), " ") }

// sanitizeUTF8 mirrors encoding/json's handling of malformed bytes: every
// invalid byte becomes U+FFFD. It is applied at the single read boundary so
// the quote, the on-disk slice used by ValidateEvidence and the value that
// survives a body_json round-trip are all the same string. Without this,
// GBK-encoded CJK source produces a quote that json.Marshal silently rewrites,
// and reading the card back fails validation with "evidence quote not found".
func sanitizeUTF8(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			b.WriteRune(utf8.RuneError)
			i++
			continue
		}
		b.WriteString(s[i : i+size])
		i += size
	}
	return b.String()
}

// clip truncates to at most n runes while keeping the original bytes intact.
// Input is already valid UTF-8 (see sanitizeUTF8), but a byte-safe cut avoids
// ever re-encoding the string through []rune.
func clip(s string, n int) string {
	count := 0
	for i := range s {
		if count == n {
			return s[:i]
		}
		count++
	}
	return s
}

func clipList(s []string, n int) []string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func dirOf(p string) string {
	i := strings.LastIndex(p, "/")
	if i < 0 {
		return "."
	}
	return p[:i]
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
