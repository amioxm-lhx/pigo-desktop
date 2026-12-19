package agenttool

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/smallnest/pigo/internal/contractspec"
)

// budgets mirrors contracts/budgets.json: each entry carries the host value, the
// CLI value, and the declaration required when they differ. host-core asserts
// its own budgets against the same file.
type budgetEntry struct {
	Host       json.RawMessage `json:"host"`
	CLI        json.RawMessage `json:"cli"`
	Difference *struct {
		Reason   string `json:"reason"`
		Decision string `json:"decision"`
	} `json:"difference"`
}

func loadBudgets(t *testing.T) map[string]map[string]budgetEntry {
	t.Helper()
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(contractspec.MustLoad(t, "budgets.json"), &raw); err != nil {
		t.Fatalf("contracts/budgets.json: %v", err)
	}
	groups := make(map[string]map[string]budgetEntry, len(raw))
	for name, value := range raw {
		if strings.HasPrefix(name, "$") {
			continue
		}
		var fields map[string]budgetEntry
		if err := json.Unmarshal(value, &fields); err != nil {
			t.Fatalf("contracts/budgets.json: group %q: %v", name, err)
		}
		groups[name] = fields
	}
	return groups
}

// TestBudgetDifferencesAreDeclared enforces the fixture rule: a field the two
// surfaces answer differently must say why and where the decision lives.
func TestBudgetDifferencesAreDeclared(t *testing.T) {
	for group, fields := range loadBudgets(t) {
		for name, entry := range fields {
			if reflect.DeepEqual(decodeRaw(t, entry.Host), decodeRaw(t, entry.CLI)) {
				continue
			}
			if entry.Difference == nil || entry.Difference.Reason == "" || entry.Difference.Decision == "" {
				t.Fatalf("%s.%s differs between host and CLI but has no difference {reason, decision}", group, name)
			}
		}
	}
}

// TestCLIBudgetsMatchConstants pins the Go constants to the fixture's cli column.
func TestCLIBudgetsMatchConstants(t *testing.T) {
	budgets := loadBudgets(t)
	cases := []struct {
		group string
		field string
		want  int64
	}{
		{"read", "defaultWindowLines", readToolMaxLines},
		{"read", "maxLines", readToolMaxLines},
		{"read", "maxLineChars", readToolMaxLineLen},
		{"grep", "defaultHeadLimit", searchDefaultHeadLimit},
		{"grep", "maxHeadLimit", searchMaxResults},
		{"bash", "defaultTimeoutMs", bashDefaultTimeout.Milliseconds()},
		{"bash", "maxTimeoutMs", bashMaxTimeout.Milliseconds()},
		{"bash", "maxOutputBytes", bashMaxOutputBytes},
		{"resultBudget", "executorMaxBytes", toolResultMaxBytes},
	}
	if bashMaxTimeout != 6*time.Hour {
		t.Fatalf("bashMaxTimeout = %v, fixture records 6h", bashMaxTimeout)
	}
	for _, tc := range cases {
		fields, ok := budgets[tc.group]
		if !ok {
			t.Fatalf("contracts/budgets.json has no group %q", tc.group)
		}
		entry, ok := fields[tc.field]
		if !ok {
			t.Fatalf("contracts/budgets.json has no field %s.%s", tc.group, tc.field)
		}
		if got := decodeRaw(t, entry.CLI); got != float64(tc.want) {
			t.Fatalf("%s.%s cli = %v, want %d", tc.group, tc.field, got, tc.want)
		}
	}
}

// TestBudgetDecisionsResolve keeps the declarations honest: every difference
// names a decisions-log entry, and that entry must still exist. The line number
// is a locator only, so it is deliberately not asserted.
func TestBudgetDecisionsResolve(t *testing.T) {
	log := string(contractspec.MustDecisionLog(t))
	for group, fields := range loadBudgets(t) {
		for name, entry := range fields {
			if entry.Difference == nil {
				continue
			}
			title := decisionTitle(t, entry.Difference.Decision)
			if !strings.Contains(log, title) {
				t.Fatalf("%s.%s decision %q is not in decisions-log", group, name, title)
			}
		}
	}
}

func decisionTitle(t *testing.T, decision string) string {
	t.Helper()
	start := strings.Index(decision, `"`)
	if start < 0 {
		t.Fatalf("decision %q must quote a decisions-log entry title", decision)
	}
	rest := decision[start+1:]
	end := strings.Index(rest, `"`)
	if end <= 0 {
		t.Fatalf("decision %q must quote a decisions-log entry title", decision)
	}
	return rest[:end]
}

func decodeRaw(t *testing.T, raw json.RawMessage) any {
	t.Helper()
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return value
}
