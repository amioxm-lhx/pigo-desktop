// Package repowikicmd implements the `pigo repowiki` subcommand surface.
// It is dispatched from cmd/pigo/main.go before pflag / applyFileConfig /
// mcp.toml loading, so `serve --mcp` cannot recursively start itself, and
// stdout stays exclusively reserved for protocol output (plan §2.3, §2.4).
package repowikicmd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/smallnest/pigo/internal/providercfg"
	"github.com/smallnest/pigo/internal/repowiki"
	"github.com/smallnest/pigo/internal/repowiki/brief"
	"github.com/smallnest/pigo/internal/repowiki/mcp"
	"github.com/smallnest/pigo/internal/repowiki/store"
)

const (
	ExitOK          = 0
	ExitUsage       = 2
	ExitBuildFailed = 3
	ExitInProgress  = 4
	ExitSchema      = 5
)

// BuildInput is the single stdin JSON payload for build/update/resume. The
// provider.apiKey lives only here: never in argv, never on disk (plan §2.4,
// §3.5). P0 runs without LLM, so an absent payload is valid.
type BuildInput struct {
	Roots            []string       `json:"roots"`
	DataDir          string         `json:"dataDir"`
	Incremental      bool           `json:"incremental"`
	Budget           map[string]any `json:"budget"`
	StructuredOutput string         `json:"structuredOutput"`
	Provider         map[string]any `json:"provider"`
}

type stringSlice []string

func (s *stringSlice) String() string { return strings.Join(*s, ",") }
func (s *stringSlice) Set(v string) error {
	*s = append(*s, v)
	return nil
}

type options struct {
	roots       stringSlice
	dataDir     string
	json        bool
	events      string
	noLLM       bool
	incremental bool
	exact       bool
	query       string
	unit        string
	slug        string
	outDir      string
	job         string
	maxBytes    int
	resetBudget bool
	mcpMode     bool
	overlayOp   string
	overlayText string
	sourceHash  string
}

// Run is the subcommand entry point. It returns a process exit code.
func Run(args []string, in io.Reader, out, errOut io.Writer) int {
	if len(args) == 0 {
		usage(errOut)
		return ExitUsage
	}
	cmd, rest := args[0], args[1:]
	var o options
	fs := flag.NewFlagSet("repowiki", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.Var(&o.roots, "root", "repository root (repeatable, absolute)")
	fs.StringVar(&o.dataDir, "data-dir", "", "app data directory")
	fs.BoolVar(&o.json, "json", false, "JSON output")
	fs.StringVar(&o.events, "events", "ndjson", "build event format: ndjson | text")
	fs.BoolVar(&o.noLLM, "no-llm", false, "structure cards only, no LLM calls")
	fs.BoolVar(&o.incremental, "incremental", false, "skip rebuild when tree hash is unchanged")
	fs.BoolVar(&o.exact, "exact", false, "P1: write offline `go list` dependency edges")
	fs.StringVar(&o.query, "query", "", "search query")
	fs.StringVar(&o.unit, "unit", "", "unit id for card / overlay")
	fs.StringVar(&o.slug, "slug", "", "guide page slug")
	fs.StringVar(&o.outDir, "out", "", "export destination")
	fs.StringVar(&o.job, "job", "", "job id for resume / jobs")
	fs.StringVar(&o.overlayOp, "op", "list", "overlay op: set | list | delete | stale")
	fs.StringVar(&o.overlayText, "text", "", "overlay markdown content (set)")
	fs.StringVar(&o.sourceHash, "source-hash", "", "overlay source hash (set)")
	fs.IntVar(&o.maxBytes, "max-bytes", brief.DefaultMaxBytes, "brief size cap")
	fs.BoolVar(&o.resetBudget, "reset-budget", false, "reset token budget on resume")
	fs.BoolVar(&o.mcpMode, "mcp", false, "MCP stdio server mode")
	if err := fs.Parse(rest); err != nil {
		return ExitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(errOut, "repowiki: unexpected argument %q\n", fs.Arg(0))
		return ExitUsage
	}

	dataDir, err := store.ResolveDataDir(o.dataDir)
	if err != nil {
		fmt.Fprintf(errOut, "repowiki: %v\n", err)
		return ExitUsage
	}

	switch cmd {
	case "version":
		return cmdVersion(out)
	case "build":
		return cmdBuild(in, out, errOut, o, dataDir, false)
	case "update":
		return cmdBuild(in, out, errOut, o, dataDir, true)
	case "resume":
		return cmdResume(in, out, errOut, o, dataDir)
	case "serve":
		if !o.mcpMode {
			fmt.Fprintln(errOut, "repowiki: serve requires --mcp")
			return ExitUsage
		}
		if len(o.roots) == 0 {
			fmt.Fprintln(errOut, "repowiki: serve requires --root")
			return ExitUsage
		}
		var roots []string
		for _, r := range o.roots {
			c, err := store.CanonicalRoot(r)
			if err != nil {
				fmt.Fprintf(errOut, "repowiki: %v\n", err)
				return ExitUsage
			}
			roots = append(roots, c)
		}
		return mcp.Serve(context.Background(), in, out, errOut, roots, dataDir)
	case "status":
		return cmdStatus(out, errOut, o, dataDir)
	case "list":
		return cmdList(out, errOut, o, dataDir)
	case "search":
		return cmdSearch(out, errOut, o, dataDir)
	case "card":
		return cmdCard(out, errOut, o, dataDir)
	case "brief":
		return cmdBrief(out, errOut, o, dataDir)
	case "export":
		return cmdExport(out, errOut, o, dataDir)
	case "guide":
		return cmdGuide(out, errOut, o, dataDir)
	case "graph":
		return cmdGraph(out, errOut, o, dataDir)
	case "overlay":
		return cmdOverlay(out, errOut, o, dataDir)
	case "jobs":
		return cmdJobs(out, errOut, o, dataDir)
	default:
		fmt.Fprintf(errOut, "repowiki: unknown command %q\n", cmd)
		usage(errOut)
		return ExitUsage
	}
}

func usage(w io.Writer) {
	fmt.Fprintln(w, "usage: pigo repowiki <build|update|resume|serve|status|list|search|card|brief|export|guide|graph|overlay|jobs|version> [flags]")
	fmt.Fprintln(w, "  build --root <abs> [--root ...] --data-dir <abs> [--events=ndjson|text] [--no-llm] [--exact]")
	fmt.Fprintln(w, "  serve --mcp --root <abs> [--root ...] --data-dir <abs>")
	fmt.Fprintln(w, "  guide --root <abs> --slug <overview|architecture|onboarding>")
	fmt.Fprintln(w, "  graph --root <abs> [--root ...] [--out <dir>] [--json]")
	fmt.Fprintln(w, "  overlay --root <abs> --op <set|list|delete|stale> [--unit <id> --text <md> --source-hash <h>]")
	fmt.Fprintln(w, "  jobs --root <abs> [--job <id>]")
}

func cmdVersion(out io.Writer) int {
	_ = json.NewEncoder(out).Encode(map[string]any{
		"version": "0.1.0", "schemaVer": store.SchemaVer,
		"engineVer": store.EngineVer, "promptVer": store.PromptVer,
		"protocolVersion": mcp.ProtocolVersion,
	})
	return ExitOK
}

// readBuildInput consumes stdin exactly once. It reads one NDJSON line so a
// desktop host that writes the payload + '\n' never blocks, and a terminal /
// empty pipe yields an empty (valid, no-LLM) input. stdout is never touched.
func readBuildInput(in io.Reader) BuildInput {
	if f, ok := in.(*os.File); ok {
		if st, err := f.Stat(); err == nil && st.Mode()&os.ModeCharDevice != 0 {
			return BuildInput{}
		}
	}
	br := bufio.NewReader(in)
	line, _ := br.ReadBytes('\n')
	b := bytes.TrimSpace(line)
	if len(b) == 0 {
		return BuildInput{}
	}
	var bi BuildInput
	if err := json.Unmarshal(b, &bi); err != nil {
		return BuildInput{}
	}
	return bi
}

func cmdBuild(in io.Reader, out, errOut io.Writer, o options, dataDir string, incremental bool) int {
	if len(o.roots) == 0 {
		fmt.Fprintln(errOut, "repowiki: build requires --root")
		return ExitUsage
	}
	bi := readBuildInput(in)
	roots := append([]string(nil), o.roots...)
	if len(roots) == 0 && len(bi.Roots) > 0 {
		roots = bi.Roots
	}
	// ResolveDataDir already applied the flag; an explicit payload override only
	// takes effect when no flag was given.

	// P1: resolve the provider config from the single stdin payload. A config
	// that fails validation disables the semantic stage but keeps the build
	// structure-only (no credentials ever reach argv or disk).
	var semantic *repowiki.SemanticRequest
	if len(bi.Provider) > 0 {
		cfg, err := providercfg.Build(bi.Provider)
		if err == nil {
			if verr := cfg.Validate(); verr == nil {
				semantic = &repowiki.SemanticRequest{
					Provider:         &cfg,
					Budget:           repowiki.ParseBudget(bi.Budget, bi.StructuredOutput),
					StructuredOutput: bi.StructuredOutput,
					JobID:            o.job,
				}
			} else {
				fmt.Fprintf(errOut, "repowiki: provider config ignored: %v\n", verr)
			}
		} else {
			fmt.Fprintf(errOut, "repowiki: provider config ignored: %v\n", err)
		}
	}

	enc := json.NewEncoder(out)
	emit := func(e repowiki.Event) {
		switch o.events {
		case "text":
			fmt.Fprintf(out, "[%s] %s", e.Type, e.Root)
			if e.Stage != "" {
				fmt.Fprintf(out, " stage=%s %d/%d", e.Stage, e.Done, e.Total)
			}
			if e.Cards > 0 {
				fmt.Fprintf(out, " cards=%d", e.Cards)
			}
			if e.Code != "" {
				fmt.Fprintf(out, " %s: %s", e.Code, e.Message)
			}
			fmt.Fprintln(out)
		default:
			_ = enc.Encode(e)
		}
	}

	err := repowiki.Build(context.Background(), repowiki.BuildOptions{
		Roots: roots, DataDir: dataDir,
		NoLLM:       o.noLLM || semantic == nil,
		Incremental: incremental || o.incremental || bi.Incremental,
		ExactDeps:   o.exact,
		Semantic:    semantic,
		Emit:        emit,
	})
	if err != nil {
		emit(repowiki.Event{Type: "error", Code: classifyBuildError(err), Message: err.Error()})
		fmt.Fprintf(errOut, "repowiki: build failed: %v\n", err)
		return exitForBuildError(err)
	}
	return ExitOK
}

func classifyBuildError(err error) string {
	switch {
	case errors.Is(err, store.ErrBuildInProgress):
		return "build_in_progress"
	case errors.Is(err, store.ErrSchemaMismatch):
		return "schema_mismatch"
	default:
		return "build_failed"
	}
}

func exitForBuildError(err error) int {
	switch {
	case errors.Is(err, store.ErrBuildInProgress):
		return ExitInProgress
	case errors.Is(err, store.ErrSchemaMismatch):
		return ExitSchema
	default:
		return ExitBuildFailed
	}
}

func cmdResume(in io.Reader, out, errOut io.Writer, o options, dataDir string) int {
	// P0 has no LLM phase, so builds never enter 'paused'. resume therefore
	// behaves as an incremental rebuild and reports the job id when supplied.
	// P1 implements cursor/budget continuation from the jobs table.
	if o.job == "" {
		fmt.Fprintln(errOut, "repowiki: resume requires --job <id>")
		return ExitUsage
	}
	o.incremental = true
	return cmdBuild(in, out, errOut, o, dataDir, true)
}

func oneRoot(o options) (string, error) {
	if len(o.roots) == 0 {
		return "", errors.New("requires --root")
	}
	return store.CanonicalRoot(o.roots[0])
}

func cmdStatus(out, errOut io.Writer, o options, dataDir string) int {
	root, err := oneRoot(o)
	if err != nil {
		fmt.Fprintln(errOut, "repowiki: status "+err.Error())
		return ExitUsage
	}
	st, err := repowiki.Status(root, dataDir)
	if err != nil {
		return fail(out, errOut, err, ExitBuildFailed)
	}
	return writeJSON(out, st)
}

func cmdList(out, errOut io.Writer, o options, dataDir string) int {
	root, err := oneRoot(o)
	if err != nil {
		fmt.Fprintln(errOut, "repowiki: list "+err.Error())
		return ExitUsage
	}
	items, err := repowiki.List(root, dataDir)
	if err != nil {
		return fail(out, errOut, err, ExitBuildFailed)
	}
	return writeJSON(out, map[string]any{"items": items, "total": len(items)})
}

func cmdSearch(out, errOut io.Writer, o options, dataDir string) int {
	root, err := oneRoot(o)
	if err != nil || o.query == "" {
		fmt.Fprintln(errOut, "repowiki: search requires --root and --query")
		return ExitUsage
	}
	hits, err := repowiki.Search(root, dataDir, o.query, 10, nil)
	if err != nil {
		return fail(out, errOut, err, ExitBuildFailed)
	}
	return writeJSON(out, map[string]any{"hits": hits, "total": len(hits)})
}

func cmdCard(out, errOut io.Writer, o options, dataDir string) int {
	root, err := oneRoot(o)
	if err != nil || o.unit == "" {
		fmt.Fprintln(errOut, "repowiki: card requires --root and --unit")
		return ExitUsage
	}
	c, err := repowiki.GetCard(root, dataDir, o.unit)
	if err != nil {
		return fail(out, errOut, err, ExitBuildFailed)
	}
	return writeJSON(out, c)
}

func cmdBrief(out, errOut io.Writer, o options, dataDir string) int {
	if len(o.roots) == 0 {
		fmt.Fprintln(errOut, "repowiki: brief requires --root")
		return ExitUsage
	}
	text, err := brief.Generate(o.roots, dataDir, o.maxBytes)
	if err != nil {
		fmt.Fprintf(errOut, "repowiki: brief: %v\n", err)
		return ExitBuildFailed
	}
	if o.json {
		return writeJSON(out, map[string]any{"brief": text, "bytes": len(text)})
	}
	_, _ = io.WriteString(out, text)
	return ExitOK
}

func cmdExport(out, errOut io.Writer, o options, dataDir string) int {
	root, err := oneRoot(o)
	if err != nil || o.outDir == "" {
		fmt.Fprintln(errOut, "repowiki: export requires --root and --out")
		return ExitUsage
	}
	n, err := repowiki.Export(root, dataDir, o.outDir)
	if err != nil {
		return fail(out, errOut, err, ExitBuildFailed)
	}
	return writeJSON(out, map[string]any{"files": n, "out": o.outDir})
}

func cmdGuide(out, errOut io.Writer, o options, dataDir string) int {
	root, err := oneRoot(o)
	if err != nil {
		fmt.Fprintln(errOut, "repowiki: guide "+err.Error())
		return ExitUsage
	}
	if o.slug == "" {
		// No slug: list the available pages rather than 404-ing.
		s, err := store.Open(root, dataDir, store.ModeReadOnly)
		if err != nil {
			return fail(out, errOut, err, ExitBuildFailed)
		}
		defer s.Close()
		id, ok, err := s.ActiveBuildID()
		if err != nil || !ok {
			return fail(out, errOut, store.ErrNotBuilt, ExitBuildFailed)
		}
		rows, err := s.DB().Query(`SELECT slug, title FROM guides WHERE build_id = ? ORDER BY slug`, id)
		if err != nil {
			return fail(out, errOut, err, ExitBuildFailed)
		}
		defer rows.Close()
		var pages []map[string]string
		for rows.Next() {
			var slug, title string
			if rows.Scan(&slug, &title) == nil {
				pages = append(pages, map[string]string{"slug": slug, "title": title})
			}
		}
		return writeJSON(out, map[string]any{"pages": pages})
	}
	body, err := repowiki.Guide(root, dataDir, o.slug)
	if err != nil {
		return fail(out, errOut, err, ExitBuildFailed)
	}
	if o.json {
		return writeJSON(out, map[string]any{"slug": o.slug, "body": body})
	}
	_, _ = io.WriteString(out, body)
	return ExitOK
}

func cmdGraph(out, errOut io.Writer, o options, dataDir string) int {
	if len(o.roots) == 0 {
		fmt.Fprintln(errOut, "repowiki: graph requires --root")
		return ExitUsage
	}
	if o.outDir != "" {
		path, err := repowiki.ExportGraph(o.roots, dataDir, o.outDir)
		if err != nil {
			return fail(out, errOut, err, ExitBuildFailed)
		}
		return writeJSON(out, map[string]any{"file": path, "stats": graphStatsOf(o.roots, dataDir)})
	}
	g, err := repowiki.BuildGraph(o.roots, dataDir)
	if err != nil {
		return fail(out, errOut, err, ExitBuildFailed)
	}
	return writeJSON(out, map[string]any{"graph": g, "stats": repowiki.GraphStats(g)})
}

func graphStatsOf(roots []string, dataDir string) string {
	g, err := repowiki.BuildGraph(roots, dataDir)
	if err != nil {
		return ""
	}
	return repowiki.GraphStats(g)
}

func cmdOverlay(out, errOut io.Writer, o options, dataDir string) int {
	root, err := oneRoot(o)
	if err != nil {
		fmt.Fprintln(errOut, "repowiki: overlay "+err.Error())
		return ExitUsage
	}
	switch o.overlayOp {
	case "list":
		items, err := repowiki.ListOverlays(root, dataDir)
		if err != nil {
			return fail(out, errOut, err, ExitBuildFailed)
		}
		return writeJSON(out, map[string]any{"overlays": items})
	case "stale":
		stale, err := repowiki.StaleOverlays(root, dataDir)
		if err != nil {
			return fail(out, errOut, err, ExitBuildFailed)
		}
		return writeJSON(out, map[string]any{"stale": stale})
	case "set":
		if o.unit == "" {
			fmt.Fprintln(errOut, "repowiki: overlay set requires --unit and --text")
			return ExitUsage
		}
		if err := repowiki.SetOverlay(root, dataDir, o.unit, o.overlayText, o.sourceHash); err != nil {
			return fail(out, errOut, err, ExitBuildFailed)
		}
		return writeJSON(out, map[string]any{"unit": o.unit, "set": true})
	case "delete":
		if o.unit == "" {
			fmt.Fprintln(errOut, "repowiki: overlay delete requires --unit")
			return ExitUsage
		}
		if err := repowiki.DeleteOverlay(root, dataDir, o.unit); err != nil {
			return fail(out, errOut, err, ExitBuildFailed)
		}
		return writeJSON(out, map[string]any{"unit": o.unit, "deleted": true})
	default:
		fmt.Fprintf(errOut, "repowiki: unknown overlay op %q\n", o.overlayOp)
		return ExitUsage
	}
}

func cmdJobs(out, errOut io.Writer, o options, dataDir string) int {
	root, err := oneRoot(o)
	if err != nil {
		fmt.Fprintln(errOut, "repowiki: jobs "+err.Error())
		return ExitUsage
	}
	s, err := store.Open(root, dataDir, store.ModeReadOnly)
	if err != nil {
		return fail(out, errOut, err, ExitBuildFailed)
	}
	defer s.Close()
	if o.job != "" {
		j, err := repowiki.GetJob(s, o.job)
		if err != nil {
			return fail(out, errOut, err, ExitBuildFailed)
		}
		return writeJSON(out, map[string]any{"job": j})
	}
	rows, err := s.DB().Query(`SELECT id, type, status, total, done, token_used
		FROM jobs ORDER BY created_at DESC LIMIT 50`)
	if err != nil {
		return fail(out, errOut, err, ExitBuildFailed)
	}
	defer rows.Close()
	// One flat query: nesting GetJob's QueryRow inside an open cursor would
	// deadlock under SetMaxOpenConns(1) (same trap as query.Search).
	var jobs []map[string]any
	for rows.Next() {
		var id, typ, status string
		var total, done, tokens int
		if rows.Scan(&id, &typ, &status, &total, &done, &tokens) == nil {
			jobs = append(jobs, map[string]any{
				"id": id, "type": typ, "status": status,
				"total": total, "done": done, "tokenUsed": tokens,
			})
		}
	}
	return writeJSON(out, map[string]any{"jobs": jobs})
}

// writeJSON encodes a command result. Go's nil slices serialize as `null`,
// but the desktop renderer treats Repo Wiki collection fields as arrays and
// reads `.length` on them ("Cannot read properties of null (reading
// 'length')"). Normalize at this single output boundary so every subcommand
// (list/search/guide/graph/jobs/overlay/card/...) returns `[]` for an empty
// collection, including future ones. UseNumber keeps int64 counters lossless
// across the marshal/unmarshal round trip.
func writeJSON(out io.Writer, v any) int {
	b, err := json.Marshal(v)
	if err != nil {
		return ExitBuildFailed
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var tree any
	if err := dec.Decode(&tree); err != nil {
		return ExitBuildFailed
	}
	if err := json.NewEncoder(out).Encode(emptyArrays(tree)); err != nil {
		return ExitBuildFailed
	}
	return ExitOK
}

// emptyArrays maps JSON null values to empty arrays recursively. Repo Wiki's
// command outputs only ever contain null because of a nil slice; the protocol
// has no nullable scalars or objects that this would confuse.
func emptyArrays(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			x[k] = emptyArrays(child)
		}
		return x
	case []any:
		for i, child := range x {
			x[i] = emptyArrays(child)
		}
		return x
	case nil:
		return []any{}
	default:
		return v
	}
}

func fail(out, errOut io.Writer, err error, code int) int {
	if errors.Is(err, store.ErrSchemaMismatch) {
		_ = json.NewEncoder(out).Encode(map[string]any{"error": "schema_mismatch", "message": err.Error()})
		return ExitSchema
	}
	_ = json.NewEncoder(out).Encode(map[string]any{"error": err.Error()})
	fmt.Fprintf(errOut, "repowiki: %v\n", err)
	return code
}
