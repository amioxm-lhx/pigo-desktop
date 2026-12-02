package golang

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// DepPair is one intra-repository import edge in unit-id space.
type DepPair struct {
	FromUnit   string `json:"fromUnit"`
	ToUnit     string `json:"toUnit"`
	ImportPath string `json:"importPath"`
}

type listPackage struct {
	ImportPath string   `json:"ImportPath"`
	Dir        string   `json:"Dir"`
	Imports    []string `json:"Imports"`
	Module     *struct {
		Path string `json:"Path"`
	} `json:"Module"`
}

// listRunner produces the concatenated `go list -json ./...` stream for root.
// Keeping it injectable lets the pure parsing logic be tested on hosts where
// the local Go toolchain cannot be spawned (e.g. endpoint protection blocking
// child processes), without "green" tests that silently assert an empty edge
// set. parseDependencies is the unit-testable half.
var listRunner = func(root string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "list", "-e", "-json", "./...")
	cmd.Dir = root
	cmd.Env = append(os.Environ(),
		"GOTOOLCHAIN=local", "GOPROXY=off", "GOFLAGS=-mod=readonly")
	return cmd.Output()
}

// ExactDependencies is the P1 "exact mode" dependency graph. It uses the local
// Go toolchain's `go list -json` (offline, GOTOOLCHAIN=local) rather than
// golang.org/x/tools/go/packages: the latter is not vendored in this repo and
// would add a hard build dependency, while `go list` yields the same import
// graph for the intra-repository edges Repo Wiki needs. The x/tools variant
// can replace this implementation without changing DepPair.
func ExactDependencies(root string) ([]DepPair, error) {
	out, err := listRunner(root)
	if err != nil {
		// A broken/incomplete module or a toolchain that cannot be spawned
		// still builds structure cards; exact mode contributes no edges.
		return nil, nil
	}
	return parseDependencies(root, out), nil
}

// parseDependencies turns a `go list -json` stream into intra-repository
// DepPairs. Exported only through tests in this package; kept separate so the
// mapping rules (unit ids, self-edge suppression, dedup) are verifiable offline.
func parseDependencies(root string, out []byte) []DepPair {
	dec := json.NewDecoder(strings.NewReader(string(out)))
	type entry struct {
		unit string
		pkg  listPackage
	}
	byImport := map[string]string{}
	var entries []entry
	for {
		var p listPackage
		if err := dec.Decode(&p); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil
		}
		if p.ImportPath == "" {
			continue
		}
		unit := unitFromDir(root, p.Dir)
		byImport[p.ImportPath] = unit
		entries = append(entries, entry{unit: unit, pkg: p})
	}
	var out2 []DepPair
	seen := map[string]bool{}
	for _, e := range entries {
		for _, imp := range e.pkg.Imports {
			to, ok := byImport[imp]
			if !ok || to == e.unit {
				continue
			}
			key := e.unit + "=>" + to
			if seen[key] {
				continue
			}
			seen[key] = true
			out2 = append(out2, DepPair{FromUnit: e.unit, ToUnit: to, ImportPath: imp})
		}
	}
	return out2
}

// unitFromDir must produce exactly the same ids as ingest.Units ("dir:" +
// pathDir), otherwise P1 dependency edges can never resolve to a symbol row.
// For a root package filepath.Rel(root, root) == ".", and ingest.pathDir also
// returns "." for top-level files, so the root unit is "dir:." — not "dir:".
func unitFromDir(root, dir string) string {
	if dir == "" {
		return "dir:."
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "dir:."
	}
	rel = filepath.ToSlash(rel)
	if rel == "." {
		return "dir:."
	}
	return "dir:" + rel
}
