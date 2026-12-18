package runtime

import (
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/smallnest/pigo/internal/contractspec"
)

// modeTools mirrors contracts/mode-tools.json. The catalog is owned by
// host-core; this table keeps the mode boundary explicit on the sidecar side,
// and host-core pins the same file through builtin_tool_defs and
// contract_mode_allows, so both surfaces read one source of truth.
type modeTools struct {
	Agent []string `json:"agent"`
	Plan  []string `json:"plan"`
	Goal  []string `json:"goal"`
}

func TestModeToolSetsMatchContract(t *testing.T) {
	var contract modeTools
	if err := json.Unmarshal(contractspec.MustLoad(t, "mode-tools.json"), &contract); err != nil {
		t.Fatalf("contracts/mode-tools.json: %v", err)
	}
	want := map[string][]string{
		"agent": contract.Agent,
		"plan":  contract.Plan,
		"goal":  contract.Goal,
	}
	if len(hostToolNamesByMode) != len(want) {
		t.Fatalf("hostToolNamesByMode has %d modes, contract has %d", len(hostToolNamesByMode), len(want))
	}
	for mode, names := range want {
		allowed, ok := hostToolNamesByMode[mode]
		if !ok {
			t.Fatalf("hostToolNamesByMode is missing mode %q", mode)
		}
		got := make([]string, 0, len(allowed))
		for name := range allowed {
			got = append(got, name)
		}
		sort.Strings(got)
		wantNames := append([]string(nil), names...)
		sort.Strings(wantNames)
		if strings.Join(got, ",") != strings.Join(wantNames, ",") {
			t.Fatalf("%s mode tools = %v, want %v", mode, got, wantNames)
		}
	}
}

// TestSkillToolSchemaMatchesContract pins the sidecar-owned Skill schema. The
// root module asserts the same entry from its own SkillTool, so deleting one
// side's assertion cannot silently drop the contract.
func TestSkillToolSchemaMatchesContract(t *testing.T) {
	var contract struct {
		SidecarOwned []struct {
			Tool       string   `json:"tool"`
			Properties []string `json:"properties"`
			Required   []string `json:"required"`
			AssertedBy []string `json:"assertedBy"`
		} `json:"sidecarOwned"`
	}
	if err := json.Unmarshal(contractspec.MustLoad(t, "tool-schemas.json"), &contract); err != nil {
		t.Fatalf("contracts/tool-schemas.json: %v", err)
	}
	asserted := 0
	for _, entry := range contract.SidecarOwned {
		if !slices.Contains(entry.AssertedBy, "sidecar") {
			continue
		}
		if entry.Tool != SkillToolName {
			t.Fatalf("fixture expects the sidecar to assert %q, but this package defines %q", entry.Tool, SkillToolName)
		}
		var schema struct {
			Properties map[string]json.RawMessage `json:"properties"`
			Required   []string                   `json:"required"`
		}
		if err := json.Unmarshal(skillToolSchema, &schema); err != nil {
			t.Fatalf("%s schema: %v", SkillToolName, err)
		}
		got := make([]string, 0, len(schema.Properties))
		for name := range schema.Properties {
			got = append(got, name)
		}
		sort.Strings(got)
		want := append([]string(nil), entry.Properties...)
		sort.Strings(want)
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("%s properties = %v, want %v", SkillToolName, got, want)
		}
		gotRequired := append([]string(nil), schema.Required...)
		sort.Strings(gotRequired)
		wantRequired := append([]string(nil), entry.Required...)
		sort.Strings(wantRequired)
		if strings.Join(gotRequired, ",") != strings.Join(wantRequired, ",") {
			t.Fatalf("%s required = %v, want %v", SkillToolName, gotRequired, wantRequired)
		}
		asserted++
	}
	if asserted == 0 {
		t.Fatal("contracts/tool-schemas.json asserts no sidecar-owned tool")
	}
}
