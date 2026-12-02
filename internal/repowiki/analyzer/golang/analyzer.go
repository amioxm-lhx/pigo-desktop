// Package golang implements the P0 Go analyzer: a pure-standard-library
// go/ast pass that records declarations, signatures and doc comments with
// exact line ranges. It deliberately does NOT do cross-package resolution
// (plan §3.1 degraded mode) — import edges and type information arrive with
// the P1 go/packages exact mode.
package golang

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strings"

	"github.com/smallnest/pigo/internal/repowiki/model"
)

// SymbolKeyFor is the stable, line-independent key (plan §6.1 fallback form).
// It is unique within a build because ordinal increments per occurrence.
func SymbolKeyFor(relPath, kind, name string, ordinal int) string {
	return fmt.Sprintf("%s#%s:%s@%d", filepath.ToSlash(relPath), kind, name, ordinal)
}

// Analyze extracts symbols for every unit. Confidence is "overview" for the
// degraded pass; the caller marks a build degraded when the toolchain is
// unavailable (see Probe).
func Analyze(root string, units []model.Unit, files []model.File) ([]model.Symbol, error) {
	unitByDir := make(map[string]string, len(units))
	for _, u := range units {
		unitByDir[u.RootDir] = u.ID
	}

	goFiles := make([]model.File, 0)
	for _, f := range files {
		if f.Lang == "go" && f.Kind == "source" && strings.HasSuffix(f.Path, ".go") {
			goFiles = append(goFiles, f)
		}
	}
	sort.Slice(goFiles, func(i, j int) bool { return goFiles[i].Path < goFiles[j].Path })

	var out []model.Symbol
	var nextID int64 = 1
	for _, f := range goFiles {
		abs := filepath.Join(root, filepath.FromSlash(f.Path))
		fset := token.NewFileSet()
		parsed, err := parser.ParseFile(fset, abs, nil, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			// A syntax error in one file must not fail the whole build.
			continue
		}
		dir := f.Path
		if i := strings.LastIndex(dir, "/"); i >= 0 {
			dir = dir[:i]
		} else {
			dir = "."
		}
		unitID := unitByDir[dir]
		ordinal := 0

		add := func(name, kind string, start, end token.Pos, doc string, exported bool) {
			sp := fset.Position(start)
			ep := fset.Position(end)
			ordinal++
			out = append(out, model.Symbol{
				ID:        nextID,
				UnitID:    unitID,
				FilePath:  f.Path,
				SymbolKey: SymbolKeyFor(f.Path, kind, name, ordinal),
				Name:      name,
				Kind:      kind,
				StartLine: sp.Line,
				EndLine:   max(ep.Line, sp.Line),
				Exported:  exported,
				Doc:       clip(doc, 200),
			})
			nextID++
		}

		for _, decl := range parsed.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				doc := ""
				if d.Doc != nil {
					doc = d.Doc.Text()
				}
				name := d.Name.Name
				if d.Recv != nil && len(d.Recv.List) > 0 {
					name = receiverName(d.Recv.List[0].Type) + "." + name
				}
				add(name, "func", d.Pos(), d.End(), doc, ast.IsExported(d.Name.Name))
			case *ast.GenDecl:
				doc := ""
				if d.Doc != nil {
					doc = d.Doc.Text()
				}
				kind := "var"
				switch d.Tok {
				case token.TYPE:
					kind = "type"
				case token.CONST:
					kind = "const"
				}
				for _, spec := range d.Specs {
					switch s := spec.(type) {
					case *ast.TypeSpec:
						sd := doc
						if s.Doc != nil {
							sd = s.Doc.Text()
						}
						if s.Comment != nil && sd == "" {
							sd = s.Comment.Text()
						}
						add(s.Name.Name, kind, s.Pos(), s.End(), sd, ast.IsExported(s.Name.Name))
					case *ast.ValueSpec:
						sd := doc
						if s.Doc != nil {
							sd = s.Doc.Text()
						}
						for _, n := range s.Names {
							add(n.Name, kind, s.Pos(), s.End(), sd, ast.IsExported(n.Name))
						}
					}
				}
			}
		}
	}
	return out, nil
}

func receiverName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.StarExpr:
		return receiverName(t.X)
	case *ast.Ident:
		return t.Name
	case *ast.IndexExpr:
		return receiverName(t.X)
	default:
		return "recv"
	}
}

func clip(s string, n int) string {
	s = strings.TrimSpace(strings.Join(strings.Fields(s), " "))
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
