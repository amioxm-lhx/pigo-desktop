package repowiki

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	cardspkg "github.com/smallnest/pigo/internal/repowiki/brief"
	"github.com/smallnest/pigo/internal/repowiki/cards"
)

// snapshot lists every path under root so a build can be proven read-only.
func snapshot(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(path string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return out
}

func TestEndToEndGoMini(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", "testdata", "go-mini"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("P0 fixture testdata/go-mini is missing: %v", err)
	}
	data := t.TempDir()
	before := snapshot(t, root)

	var events []Event
	err = Build(context.Background(), BuildOptions{
		Roots:   []string{root},
		DataDir: data,
		NoLLM:   true,
		Emit:    func(e Event) { events = append(events, e) },
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(events) == 0 || events[0].Type != "started" {
		t.Fatalf("missing NDJSON build events: %+v", events)
	}

	st, err := Status(root, data)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Built || st.Cards == 0 || st.Units == 0 {
		t.Fatalf("status after build = %+v, want a built non-empty index", st)
	}

	items, err := List(root, data)
	if err != nil || len(items) == 0 {
		t.Fatalf("List = %d items, err=%v", len(items), err)
	}

	// CJK phrase recall, ASCII subwords and impact terms (plan §12 / §13).
	for _, q := range []string{"会话摘要", "代码检索", "全文 BM25", "workspace", "brief", "impact"} {
		hits, err := Search(root, data, q, 10, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) == 0 {
			t.Fatalf("Search(%q) returned 0 hits", q)
		}
	}

	card, err := GetCard(root, data, "dir:.")
	if err != nil {
		t.Fatal(err)
	}
	body, err := cards.LoadBody(card)
	if err != nil {
		t.Fatal(err)
	}
	if len(body.Evidence) == 0 && len(card.Evidence) == 0 {
		t.Fatal("structure card has no evidence")
	}
	evidence := body.Evidence
	if len(evidence) == 0 {
		evidence = card.Evidence
	}
	for _, ev := range evidence {
		if err := cards.ValidateEvidence(root, ev); err != nil {
			t.Fatalf("invalid evidence %+v: %v", ev, err)
		}
	}

	text, err := cardspkg.Generate([]string{root}, data, 4096)
	if err != nil {
		t.Fatal(err)
	}
	if len(text) == 0 || len(text) > 4096 {
		t.Fatalf("brief length = %d, want 1..4096", len(text))
	}

	n, err := Export(root, data, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		t.Fatal("Export wrote no files")
	}

	if after := snapshot(t, root); !reflect.DeepEqual(before, after) {
		t.Fatalf("build wrote into the workspace (read-only violated)\nbefore=%v\nafter=%v", before, after)
	}
}

func TestIncrementalSkipsUnchangedTree(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", "testdata", "go-mini"))
	if err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	opts := BuildOptions{Roots: []string{root}, DataDir: data, NoLLM: true, Incremental: true}
	if err := Build(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	var skipped bool
	opts.Emit = func(e Event) {
		if e.Skipped {
			skipped = true
		}
	}
	if err := Build(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	if !skipped {
		t.Fatal("incremental rebuild did not report a skipped unchanged tree")
	}
}

func TestStatusNotBuilt(t *testing.T) {
	root := t.TempDir()
	data := t.TempDir()
	st, err := Status(root, data)
	if err != nil {
		t.Fatal(err)
	}
	if st.Built {
		t.Fatal("Status must report built=false for a never-built root")
	}
}
