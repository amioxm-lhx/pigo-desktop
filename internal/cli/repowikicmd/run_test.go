package repowikicmd

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func fixtureRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", "..", "testdata", "go-mini"))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestVersionAndUsage(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Run([]string{"version", "--json"}, strings.NewReader(""), &out, &errOut); code != ExitOK {
		t.Fatalf("version exit = %d, stderr=%q", code, errOut.String())
	}
	var v map[string]any
	if err := json.Unmarshal(out.Bytes(), &v); err != nil {
		t.Fatalf("version is not JSON: %q (%v)", out.String(), err)
	}
	for _, key := range []string{"version", "schemaVer", "engineVer", "promptVer", "protocolVersion"} {
		if _, ok := v[key]; !ok {
			t.Fatalf("version payload missing %q: %v", key, v)
		}
	}

	out.Reset()
	errOut.Reset()
	if code := Run(nil, strings.NewReader(""), &out, &errOut); code != ExitUsage {
		t.Fatalf("no-args exit = %d, want ExitUsage", code)
	}
	if !strings.Contains(errOut.String(), "usage:") {
		t.Fatalf("no-args did not print usage: %q", errOut.String())
	}
}

func TestUnknownFlagIsUsageError(t *testing.T) {
	var out, errOut bytes.Buffer
	code := Run([]string{
		"build", "--root", t.TempDir(), "--data-dir", t.TempDir(),
		"--provider-config", "-",
	}, strings.NewReader(""), &out, &errOut)
	if code != ExitUsage {
		t.Fatalf("--provider-config must be rejected (exit %d)", code)
	}
}

func TestServeRequiresMcpAndRoot(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Run([]string{"serve", "--data-dir", t.TempDir()}, strings.NewReader(""), &out, &errOut); code != ExitUsage {
		t.Fatalf("serve without --mcp/--root exit = %d", code)
	}
}

func TestCLIBuildStatusSearchCardRoundTrip(t *testing.T) {
	root := fixtureRoot(t)
	data := t.TempDir()
	var out, errOut bytes.Buffer

	if code := Run([]string{
		"build", "--root", root, "--data-dir", data, "--no-llm", "--events=ndjson",
	}, strings.NewReader(""), &out, &errOut); code != ExitOK {
		t.Fatalf("build exit = %d, stdout=%q stderr=%q", code, out.String(), errOut.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) == 0 {
		t.Fatal("build emitted no NDJSON events")
	}
	for _, line := range lines {
		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("build event %q is not JSON: %v", line, err)
		}
	}

	out.Reset()
	if code := Run([]string{"status", "--root", root, "--data-dir", data, "--json"},
		strings.NewReader(""), &out, &errOut); code != ExitOK {
		t.Fatalf("status exit = %d, stderr=%q", code, errOut.String())
	}
	var st struct {
		Built bool `json:"built"`
		Cards int  `json:"cards"`
	}
	if err := json.Unmarshal(out.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if !st.Built || st.Cards == 0 {
		t.Fatalf("status = %+v, want a built index", st)
	}

	out.Reset()
	if code := Run([]string{"search", "--root", root, "--data-dir", data,
		"--query", "会话摘要", "--json"}, strings.NewReader(""), &out, &errOut); code != ExitOK {
		t.Fatalf("search exit = %d, stderr=%q", code, errOut.String())
	}
	var hits struct {
		Hits []any `json:"hits"`
	}
	if err := json.Unmarshal(out.Bytes(), &hits); err != nil {
		t.Fatal(err)
	}
	if len(hits.Hits) == 0 {
		t.Fatal("CJK phrase search returned no hits through the CLI")
	}

	out.Reset()
	if code := Run([]string{"card", "--root", root, "--data-dir", data,
		"--unit", "dir:.", "--json"}, strings.NewReader(""), &out, &errOut); code != ExitOK {
		t.Fatalf("card exit = %d, stderr=%q", code, errOut.String())
	}
	var card struct {
		Title   string `json:"title"`
		Summary string `json:"summary"`
	}
	if err := json.Unmarshal(out.Bytes(), &card); err != nil {
		t.Fatal(err)
	}
	if card.Title == "" {
		t.Fatalf("card payload has no title: %s", out.String())
	}
}

// P1/P2 command surface: guide, graph, overlay, jobs must all be routable and
// return JSON without a provider or any credentials.
func TestP1P2CommandSurface(t *testing.T) {
	root := fixtureRoot(t)
	data := t.TempDir()
	var out, errOut bytes.Buffer

	run := func(args ...string) string {
		t.Helper()
		out.Reset()
		errOut.Reset()
		code := Run(args, strings.NewReader(""), &out, &errOut)
		if code != ExitOK {
			t.Fatalf("repowiki %v exit = %d, stdout=%q stderr=%q", args, code, out.String(), errOut.String())
		}
		return out.String()
	}

	run("build", "--root", root, "--data-dir", data, "--no-llm", "--exact", "--events=ndjson")

	pages := run("guide", "--root", root, "--data-dir", data)
	var listed struct {
		Pages []struct {
			Slug string `json:"slug"`
		} `json:"pages"`
	}
	if err := json.Unmarshal([]byte(pages), &listed); err != nil {
		t.Fatalf("guide listing is not JSON: %q (%v)", pages, err)
	}
	if len(listed.Pages) != 3 {
		t.Fatalf("guide pages = %d, want 3", len(listed.Pages))
	}
	body := run("guide", "--root", root, "--data-dir", data, "--slug", "overview")
	if !strings.Contains(body, "# Repository overview") {
		t.Fatalf("guide body missing: %q", body)
	}

	graph := run("graph", "--root", root, "--data-dir", data)
	if !strings.Contains(graph, "nodes") || !strings.Contains(graph, "stats") {
		t.Fatalf("graph payload missing nodes/stats: %q", graph)
	}
	graphOut := t.TempDir()
	exported := run("graph", "--root", root, "--data-dir", data, "--out", graphOut)
	if !strings.Contains(exported, "graph.json") {
		t.Fatalf("graph export did not report graph.json: %q", exported)
	}

	run("overlay", "--root", root, "--data-dir", data, "--op", "set",
		"--unit", "dir:.", "--text", "user note", "--source-hash", "abc")
	ov := run("overlay", "--root", root, "--data-dir", data, "--op", "list")
	if !strings.Contains(ov, "dir:.") {
		t.Fatalf("overlay list missing unit: %q", ov)
	}
	stale := run("overlay", "--root", root, "--data-dir", data, "--op", "stale")
	if !strings.Contains(stale, "dir:.") {
		t.Fatalf("overlay stale missing unit (hash mismatch expected): %q", stale)
	}
	run("overlay", "--root", root, "--data-dir", data, "--op", "delete", "--unit", "dir:.")

	jobs := run("jobs", "--root", root, "--data-dir", data)
	if !strings.Contains(jobs, "\"jobs\"") {
		t.Fatalf("jobs payload missing: %q", jobs)
	}
}

// A provider payload without privacyConsent must NOT trigger a network call:
// the build still succeeds with structure-only cards.
func TestProviderWithoutConsentStaysStructureOnly(t *testing.T) {
	root := fixtureRoot(t)
	data := t.TempDir()
	payload := `{"roots":[],"provider":{"modelId":"fake","apiStyle":"openai","baseUrl":"http://127.0.0.1:1/v1","apiKey":"k"},"budget":{"privacyConsent":false}}` + "\n"
	var out, errOut bytes.Buffer
	if code := Run([]string{
		"build", "--root", root, "--data-dir", data, "--no-llm", "--events=ndjson",
	}, strings.NewReader(payload), &out, &errOut); code != ExitOK {
		t.Fatalf("build exit = %d, stderr=%q", code, errOut.String())
	}
	out.Reset()
	if code := Run([]string{"card", "--root", root, "--data-dir", data, "--unit", "dir:.", "--json"},
		strings.NewReader(""), &out, &errOut); code != ExitOK {
		t.Fatalf("card exit = %d, stderr=%q", code, errOut.String())
	}
	var card struct {
		Confidence string `json:"confidence"`
	}
	if err := json.Unmarshal(out.Bytes(), &card); err != nil {
		t.Fatal(err)
	}
	if card.Confidence == "semantic" {
		t.Fatal("build went semantic without privacyConsent")
	}
}
