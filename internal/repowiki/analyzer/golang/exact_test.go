package golang

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
)

// streamOf concatenates go list -json documents the way `go list ./...`
// emits them (newline-delimited JSON objects, no enclosing array).
func streamOf(t *testing.T, pkgs ...listPackage) []byte {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, p := range pkgs {
		if err := enc.Encode(p); err != nil {
			t.Fatal(err)
		}
	}
	return buf.Bytes()
}

// TestParseDependenciesMapsIntraRepoEdges verifies the pure parsing half of
// exact mode without spawning the local Go toolchain. This is the regression
// guard for the bug where unitFromDir returned "dir:" (no dot) for the root
// package, so edges could never resolve to a symbol row.
func TestParseDependenciesMapsIntraRepoEdges(t *testing.T) {
	root := t.TempDir()
	svc := filepath.Join(root, "service")
	internal := filepath.Join(root, "internal", "util")

	stream := streamOf(t,
		listPackage{
			ImportPath: "example.com/go-mini",
			Dir:        root,
			// External stdlib + self-import + duplicate must all be ignored.
			Imports: []string{
				"example.com/go-mini/service",
				"example.com/go-mini/service",
				"fmt",
				"example.com/go-mini",
			},
		},
		listPackage{
			ImportPath: "example.com/go-mini/service",
			Dir:        svc,
			Imports:    []string{"strings", "example.com/go-mini/internal/util"},
		},
		listPackage{
			ImportPath: "example.com/go-mini/internal/util",
			Dir:        internal,
			Imports:    []string{"example.com/go-mini/service"},
		},
	)

	got := parseDependencies(root, stream)
	want := map[string]string{
		"dir:.=>dir:service":             "example.com/go-mini/service",
		"dir:service=>dir:internal/util": "example.com/go-mini/internal/util",
		"dir:internal/util=>dir:service": "example.com/go-mini/service",
	}
	if len(got) != len(want) {
		t.Fatalf("got %d edges, want %d: %+v", len(got), len(want), got)
	}
	for _, e := range got {
		key := e.FromUnit + "=>" + e.ToUnit
		imp, ok := want[key]
		if !ok {
			t.Errorf("unexpected edge %+v", e)
			continue
		}
		if e.ImportPath != imp {
			t.Errorf("edge %s ImportPath = %q, want %q", key, e.ImportPath, imp)
		}
	}
}

func TestParseDependenciesMalformedStreamIsEmpty(t *testing.T) {
	if got := parseDependencies(t.TempDir(), []byte("{not json")); got != nil {
		t.Fatalf("malformed stream produced edges: %+v", got)
	}
	if got := parseDependencies(t.TempDir(), nil); got != nil {
		t.Fatalf("empty stream produced edges: %+v", got)
	}
}

// TestExactDependenciesDegradesWhenToolchainUnavailable proves the exact-mode
// fallback returns no edges instead of failing the build when the local go
// binary cannot be spawned (the 360/LiteSandbox situation on this machine).
func TestExactDependenciesDegradesWhenToolchainUnavailable(t *testing.T) {
	orig := listRunner
	defer func() { listRunner = orig }()
	listRunner = func(string) ([]byte, error) {
		return nil, errors.New("fork/exec go.exe: Access is denied")
	}
	deps, err := ExactDependencies(t.TempDir())
	if err != nil {
		t.Fatalf("ExactDependencies must not fail the build: %v", err)
	}
	if len(deps) != 0 {
		t.Fatalf("fallback produced edges: %+v", deps)
	}
}

// TestExactDependenciesUsesInjectedStream makes the full public entry point
// testable offline: with a working runner the same edges come back.
func TestExactDependenciesUsesInjectedStream(t *testing.T) {
	orig := listRunner
	defer func() { listRunner = orig }()
	root := t.TempDir()
	svc := filepath.Join(root, "service")
	listRunner = func(string) ([]byte, error) {
		return streamOf(t,
			listPackage{ImportPath: "example.com/m", Dir: root,
				Imports: []string{"example.com/m/service", "fmt"}},
			listPackage{ImportPath: "example.com/m/service", Dir: svc},
		), nil
	}
	deps, err := ExactDependencies(root)
	if err != nil || len(deps) != 1 {
		t.Fatalf("ExactDependencies = (%+v, %v), want 1 edge", deps, err)
	}
	if deps[0].FromUnit != "dir:." || deps[0].ToUnit != "dir:service" {
		t.Fatalf("edge unit ids = %q -> %q", deps[0].FromUnit, deps[0].ToUnit)
	}
}
