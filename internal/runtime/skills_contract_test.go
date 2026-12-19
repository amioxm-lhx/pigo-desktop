package runtime

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/smallnest/pigo/internal/contractspec"
)

// skillLimitEntry mirrors one field of contracts/skill-limits.json. The CLI
// column is authoritative here: the desktop import path normalizes to these
// rules (agentskills.io), so a change on either side has to be mirrored.
type skillLimitEntry struct {
	Host       json.RawMessage `json:"host"`
	CLI        json.RawMessage `json:"cli"`
	Unit       string          `json:"unit"`
	Difference *struct {
		Reason   string `json:"reason"`
		Decision string `json:"decision"`
	} `json:"difference"`
}

func loadSkillLimits(t *testing.T) map[string]skillLimitEntry {
	t.Helper()
	var doc struct {
		Fields map[string]skillLimitEntry `json:"fields"`
	}
	if err := json.Unmarshal(contractspec.MustLoad(t, "skill-limits.json"), &doc); err != nil {
		t.Fatalf("contracts/skill-limits.json: %v", err)
	}
	return doc.Fields
}

func TestSkillLimitsMatchTheCLIRules(t *testing.T) {
	limits := loadSkillLimits(t)
	for name, entry := range limits {
		if reflect.DeepEqual(decodeLimit(t, entry.Host), decodeLimit(t, entry.CLI)) {
			continue
		}
		if entry.Difference == nil || entry.Difference.Reason == "" || entry.Difference.Decision == "" {
			t.Fatalf("skill limit %q differs between host and CLI but has no difference {reason, decision}", name)
		}
	}

	if got, want := cliNumber(t, limits["nameMax"]), int64(maxSkillNameLength); got != float64(want) {
		t.Fatalf("nameMax cli = %v, want %d", got, want)
	}
	if got, want := cliNumber(t, limits["descriptionMax"]), int64(maxSkillDescriptionLength); got != float64(want) {
		t.Fatalf("descriptionMax cli = %v, want %d", got, want)
	}
	if got, want := cliString(t, limits["namePattern"]), skillNamePattern.String(); got != want {
		t.Fatalf("namePattern cli = %q, want %q", got, want)
	}
	if got, want := cliString(t, limits["nameHyphenRules"]), "no-leading/no-trailing/no-double-hyphen"; got != want {
		t.Fatalf("nameHyphenRules cli = %q, want %q", got, want)
	}
	if got := cliBool(t, limits["descriptionRequired"]); !got {
		t.Fatal("descriptionRequired cli must be true: the CLI skips skills without a description")
	}

	// The name limit counts bytes, not runes (the fixture records the unit).
	if err := validateSkillName(strings.Repeat("a", maxSkillNameLength)); err != nil {
		t.Fatalf("%d ASCII bytes should be valid: %v", maxSkillNameLength, err)
	}
	if err := validateSkillName(strings.Repeat("a", maxSkillNameLength+1)); err == nil {
		t.Fatalf("%d ASCII bytes must be rejected", maxSkillNameLength+1)
	}
	if err := validateSkillName(strings.Repeat("中", maxSkillNameLength/3+1)); err == nil {
		t.Fatal("a 22-rune CJK name is 66 bytes and must be rejected")
	}

	// Character set and hyphen rules.
	for _, invalid := range []string{"My_Skill", "Review", "-skill", "skill-", "my--skill", "技能"} {
		if err := validateSkillName(invalid); err == nil {
			t.Fatalf("name %q must be rejected", invalid)
		}
	}
	if err := validateSkillName("my-skill"); err != nil {
		t.Fatalf("my-skill should be valid: %v", err)
	}

	// Description is required and bounded in bytes.
	if err := validateSkillDescription("   "); err == nil {
		t.Fatal("an empty description must be rejected")
	}
	if err := validateSkillDescription(strings.Repeat("a", maxSkillDescriptionLength)); err != nil {
		t.Fatalf("%d bytes should be valid: %v", maxSkillDescriptionLength, err)
	}
	if err := validateSkillDescription(strings.Repeat("a", maxSkillDescriptionLength+1)); err == nil {
		t.Fatalf("%d bytes must be rejected", maxSkillDescriptionLength+1)
	}
}

// TestSkillDecisionReferencesResolve keeps the declarations honest: every
// difference names a decisions-log entry that still exists.
func TestSkillDecisionReferencesResolve(t *testing.T) {
	log := string(contractspec.MustDecisionLog(t))
	for name, entry := range loadSkillLimits(t) {
		if entry.Difference == nil {
			continue
		}
		title := skillDecisionTitle(t, entry.Difference.Decision)
		if !strings.Contains(log, title) {
			t.Fatalf("%s decision %q is not in decisions-log", name, title)
		}
	}
}

func skillDecisionTitle(t *testing.T, decision string) string {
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

func decodeLimit(t *testing.T, raw json.RawMessage) any {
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

func cliNumber(t *testing.T, entry skillLimitEntry) float64 {
	t.Helper()
	value := decodeLimit(t, entry.CLI)
	number, ok := value.(float64)
	if !ok {
		t.Fatalf("cli = %v, want a number", value)
	}
	return number
}

func cliString(t *testing.T, entry skillLimitEntry) string {
	t.Helper()
	value := decodeLimit(t, entry.CLI)
	text, ok := value.(string)
	if !ok {
		t.Fatalf("cli = %v, want a string", value)
	}
	return text
}

func cliBool(t *testing.T, entry skillLimitEntry) bool {
	t.Helper()
	value := decodeLimit(t, entry.CLI)
	flag, ok := value.(bool)
	if !ok {
		t.Fatalf("cli = %v, want a bool", value)
	}
	return flag
}
