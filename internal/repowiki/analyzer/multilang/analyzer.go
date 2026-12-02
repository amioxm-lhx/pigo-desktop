// Package multilang provides the P2 degraded analyzers for Python and
// C/C++/Java/TypeScript/Vue sources. They are deliberately syntactic (line
// regexes over the source) rather than LSP-backed: they must work with zero
// external tooling and can later be upgraded to clangd/jdtls/tsserver without
// changing the symbol contract (plan §12 P2).
package multilang

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/smallnest/pigo/internal/repowiki/model"
)

type pattern struct {
	re   *regexp.Regexp
	kind string
}

var patterns = map[string][]pattern{
	"python": {
		{regexp.MustCompile(`^\s*(?:async\s+)?def\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`), "function"},
		{regexp.MustCompile(`^\s*class\s+([A-Za-z_][A-Za-z0-9_]*)\b`), "class"},
	},
	"c": {
		{regexp.MustCompile(`^\s*(?:static\s+)?(?:inline\s+)?[A-Za-z_][\w\s\*]*?\b([A-Za-z_][A-Za-z0-9_]*)\s*\([^;]*\)\s*\{`), "function"},
		{regexp.MustCompile(`^\s*(?:typedef\s+)?(?:struct|enum|union)\s+([A-Za-z_][A-Za-z0-9_]*)\b`), "type"},
	},
	"java": {
		{regexp.MustCompile(`^\s*(?:public|private|protected|static|final|\s)*class\s+([A-Za-z_][A-Za-z0-9_]*)\b`), "class"},
		{regexp.MustCompile(`^\s*(?:public|private|protected|static|final|\s)*[A-Za-z_][\w<>\[\]]*\s+([A-Za-z_][A-Za-z0-9_]*)\s*\([^;]*\)\s*(?:throws\s+\w+\s*)?\{`), "method"},
	},
	"typescript": {
		{regexp.MustCompile(`^\s*(?:export\s+)?(?:default\s+)?(?:async\s+)?function\s+([A-Za-z_][A-Za-z0-9_]*)\b`), "function"},
		{regexp.MustCompile(`^\s*(?:export\s+)?(?:default\s+)?class\s+([A-Za-z_][A-Za-z0-9_]*)\b`), "class"},
		{regexp.MustCompile(`^\s*(?:export\s+)?(?:const|let|var)\s+([A-Za-z_][A-Za-z0-9_]*)\s*=\s*(?:\(|async)`), "function"},
	},
	"vue": {
		// A .vue SFC is itself the component. The pattern intentionally has no
		// capture group; Analyze falls back to the file's base name in that case,
		// so one component symbol is emitted per file (not one per <script> tag).
		{regexp.MustCompile(`^\s*<script[^>]*>`), "component"},
	},
}

func langOf(file model.File) string {
	switch strings.ToLower(filepath.Ext(file.Path)) {
	case ".py":
		return "python"
	case ".c", ".h", ".cc", ".cpp", ".hpp", ".cxx":
		return "c"
	case ".java":
		return "java"
	case ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs":
		return "typescript"
	case ".vue":
		return "vue"
	default:
		return ""
	}
}

// Analyze extracts declarations from non-Go sources. Go units are skipped so
// the go/ast analyzer remains the single source of truth for Go symbols.
func Analyze(root string, units []model.Unit, files []model.File) ([]model.Symbol, error) {
	byUnit := map[string][]model.File{}
	for _, f := range files {
		if lang := langOf(f); lang != "" {
			byUnit[unitFor(f.Path, units)] = append(byUnit[unitFor(f.Path, units)], f)
		}
	}
	var out []model.Symbol
	var nextID int64 = 1
	for unitID, group := range byUnit {
		for _, f := range group {
			lang := langOf(f)
			path := filepath.Join(root, filepath.FromSlash(f.Path))
			fh, err := os.Open(path)
			if err != nil {
				continue
			}
			scanner := bufio.NewScanner(fh)
			line := 0
			// One component symbol per Vue file even though the pattern has no
			// capture group; other languages emit one symbol per matched line.
			vueComponentEmitted := false
			for scanner.Scan() {
				line++
				text := scanner.Text()
				for _, p := range patterns[lang] {
					m := p.re.FindStringSubmatch(text)
					if m == nil {
						continue
					}
					if p.kind == "component" && len(m) < 2 {
						if vueComponentEmitted {
							continue
						}
						vueComponentEmitted = true
					}
					name := ""
					if len(m) >= 2 {
						name = m[1]
					} else {
						base := filepath.Base(f.Path)
						name = strings.TrimSuffix(base, filepath.Ext(base))
					}
					if name == "" {
						continue
					}
					out = append(out, model.Symbol{
						ID:        nextID,
						UnitID:    unitID,
						FilePath:  f.Path,
						SymbolKey: f.Path + "#" + p.kind + ":" + name + "@" + itoa(line),
						Name:      name,
						Kind:      p.kind,
						StartLine: line,
						EndLine:   line,
						Exported:  !strings.HasPrefix(name, "_"),
					})
					nextID++
					break
				}
			}
			_ = fh.Close()
		}
	}
	return out, nil
}

// unitFor mirrors ingest.Units/pathDir exactly: top-level files live in the
// unit whose RootDir is ".", subdirectory files in "dir:<rel>". Do NOT fold
// "." into "" — that silently attaches root files to the first unit instead.
func unitFor(path string, units []model.Unit) string {
	dir := filepath.ToSlash(filepath.Dir(path))
	for _, u := range units {
		if u.RootDir == dir {
			return u.ID
		}
	}
	if len(units) > 0 {
		return units[0].ID
	}
	return "dir:."
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
