// Package brief builds the <=4KB session-level workspaceBrief that the desktop
// injects into every agent.prompt (plan §8.4) and the digest.md written next to
// each root's state.db.
package brief

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/smallnest/pigo/internal/repowiki/store"
)

const DefaultMaxBytes = 4096

// RootSection renders one root's top units as Markdown. A missing build yields
// an empty section (multi-root partial semantics, plan §4.2).
func RootSection(root, dataDir string) (string, error) {
	s, err := store.Open(root, dataDir, store.ModeReadOnly)
	if err != nil {
		if errors.Is(err, store.ErrNotBuilt) {
			return "", nil
		}
		return "", err
	}
	defer s.Close()
	buildID, ok, err := s.ActiveBuildID()
	if err != nil || !ok {
		return "", err
	}
	rows, err := s.DB().Query(`SELECT c.title, c.summary, u.display_name
		FROM cards c LEFT JOIN units u ON u.id = c.unit_id AND u.build_id = c.build_id
		WHERE c.build_id = ? ORDER BY c.id LIMIT 8`, buildID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var b strings.Builder
	fmt.Fprintf(&b, "## Repo Wiki: %s\n\n", filepath.Base(root))
	n := 0
	for rows.Next() {
		var title, summary, display sql.NullString
		if err := rows.Scan(&title, &summary, &display); err != nil {
			return "", err
		}
		name := title.String
		if name == "" {
			name = display.String
		}
		fmt.Fprintf(&b, "- **%s** — %s\n", name, strings.TrimSpace(summary.String))
		n++
	}
	if n == 0 {
		fmt.Fprintf(&b, "- (尚无知识卡片)\n")
	}
	b.WriteString("\n")
	return b.String(), rows.Err()
}

// Generate aggregates the visible roots into one brief, capped at maxBytes by
// round-robin trimming across roots (plan §4.2).
func Generate(roots []string, dataDir string, maxBytes int) (string, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	sections := make([]string, 0, len(roots))
	for _, r := range roots {
		sec, err := RootSection(r, dataDir)
		if err != nil {
			return "", err
		}
		if sec != "" {
			sections = append(sections, sec)
		}
	}
	if len(sections) == 0 {
		return "# Repo Wiki\n\n(未构建知识库)\n", nil
	}
	sort.SliceStable(sections, func(i, j int) bool { return len(sections[i]) > len(sections[j]) })

	var b strings.Builder
	b.WriteString("# Repo Wiki 工作区摘要\n\n")
	for _, sec := range sections {
		if b.Len()+len(sec) > maxBytes && b.Len() > 0 {
			// Try to keep at least a truncated first section.
			room := maxBytes - b.Len()
			if room > 64 {
				r := []rune(sec)
				if len(r) > room-16 {
					b.WriteString(string(r[:room-16]) + "\n…\n")
				} else {
					b.WriteString(sec)
				}
			}
			break
		}
		b.WriteString(sec)
	}
	out := b.String()
	if len(out) > maxBytes {
		r := []rune(out)
		out = string(r[:maxBytes])
	}
	return out, nil
}

// WriteFor writes <data-dir>/roots/<hash>/digest.md for one root.
func WriteFor(root, dataDir string) (string, error) {
	s, err := store.Open(root, dataDir, store.ModeReadOnly)
	if err != nil {
		if errors.Is(err, store.ErrNotBuilt) {
			return "", nil
		}
		return "", err
	}
	defer s.Close()
	sec, err := RootSection(root, dataDir)
	if err != nil {
		return "", err
	}
	if sec == "" {
		return "", nil
	}
	digest := sec
	if len(digest) > DefaultMaxBytes {
		digest = string([]rune(digest)[:DefaultMaxBytes])
	}
	if err := os.WriteFile(filepath.Join(s.Dir, "digest.md"), []byte(digest), 0o644); err != nil {
		return "", err
	}
	return digest, nil
}
