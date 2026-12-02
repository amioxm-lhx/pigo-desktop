// Package analyzer dispatches one repository's units to the language-specific
// analyzers and merges their symbols into a single, collision-free ID space.
package analyzer

import (
	"github.com/smallnest/pigo/internal/repowiki/analyzer/golang"
	"github.com/smallnest/pigo/internal/repowiki/analyzer/multilang"
	"github.com/smallnest/pigo/internal/repowiki/model"
)

// AnalyzeAll runs go/ast for Go units and the P2 degraded analyzers for
// Python/C/Java/TS/Vue units. Symbol IDs are renumbered globally because
// `symbols` is keyed by (build_id, id) and each analyzer starts at 1.
func AnalyzeAll(root string, units []model.Unit, files []model.File) ([]model.Symbol, error) {
	goSyms, err := golang.Analyze(root, units, files)
	if err != nil {
		return nil, err
	}
	otherSyms, err := multilang.Analyze(root, units, files)
	if err != nil {
		return nil, err
	}
	out := make([]model.Symbol, 0, len(goSyms)+len(otherSyms))
	var next int64 = 1
	for _, s := range append(goSyms, otherSyms...) {
		s.ID = next
		next++
		out = append(out, s)
	}
	return out, nil
}
