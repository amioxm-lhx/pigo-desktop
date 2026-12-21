// Package contractspec loads the cross-surface contract fixtures in contracts/.
//
// It is test-only. Packaged binaries (the CLI and the sidecar shipped inside the
// desktop app) run outside the repository and have no contracts/ directory, so
// production code must never import this package. Tests that need the fixtures
// from another location can point CONTRACTS_DIR at a copy.
package contractspec

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Dir returns the directory the fixtures are read from.
//
// Default resolution walks up from this source file instead of the working
// directory: `go test` runs with the package directory as cwd, and a packaged
// binary runs from an arbitrary directory, so cwd cannot be trusted. The source
// path is stable for the test binaries that use it; CONTRACTS_DIR overrides it.
func Dir() (string, error) {
	if dir := strings.TrimSpace(os.Getenv("CONTRACTS_DIR")); dir != "" {
		return dir, nil
	}
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		return "", fmt.Errorf("contractspec: cannot locate the contracts directory: runtime.Caller returned no file")
	}
	// <root>/internal/contractspec/contractspec.go -> <root>
	root := filepath.Dir(filepath.Dir(filepath.Dir(source)))
	return filepath.Join(root, "contracts"), nil
}

// Load reads one fixture by file name, e.g. "tool-schemas.json".
func Load(name string) ([]byte, error) {
	dir, err := Dir()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, name)
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("contractspec: read %s: %w", path, err)
	}
	return raw, nil
}

// DecisionLog reads the English decisions log the fixtures reference. Difference
// declarations name an entry title; tests assert the title still exists so a
// renamed or dropped decision cannot leave a dangling reference.
func DecisionLog() ([]byte, error) {
	dir, err := Dir()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(filepath.Dir(dir), "desktop", "docs", "spec", "08-meta", "decisions-log.md")
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("contractspec: read %s: %w", path, err)
	}
	return raw, nil
}

// MustLoad is Load for tests: it fails the test instead of returning an error so
// a missing or unreadable fixture reports the resolved path (the alternative is
// a downstream "empty key set" failure that hides the real cause).
func MustLoad(t interface {
	Helper()
	Fatalf(format string, args ...any)
}, name string) []byte {
	t.Helper()
	raw, err := Load(name)
	if err != nil {
		t.Fatalf("%v", err)
	}
	return raw
}

// MustDecisionLog is DecisionLog for tests, with the same fail-fast contract.
func MustDecisionLog(t interface {
	Helper()
	Fatalf(format string, args ...any)
}) []byte {
	t.Helper()
	raw, err := DecisionLog()
	if err != nil {
		t.Fatalf("%v", err)
	}
	return raw
}
