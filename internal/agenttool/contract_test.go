package agenttool

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"

	"github.com/smallnest/pigo/internal/contractspec"
)

// The tool parameter surface the desktop's host-core tools expose lives in
// contracts/tool-schemas.json. The Rust side asserts builtin_tool_defs against
// the same file, so a rename or an added parameter must be mirrored here as an
// intentional edit instead of drifting between the two surfaces (audit R1).
type toolPair struct {
	Host         string   `json:"host"`
	CLI          string   `json:"cli"`
	Properties   []string `json:"properties"`
	Required     []string `json:"required"`
	CLIExtras    []string `json:"cliExtras"`
	Incompatible bool     `json:"incompatible"`
	Difference   *struct {
		Reason   string `json:"reason"`
		Decision string `json:"decision"`
	} `json:"difference"`
}

type sidecarOwnedTool struct {
	Tool       string   `json:"tool"`
	Properties []string `json:"properties"`
	Required   []string `json:"required"`
	AssertedBy []string `json:"assertedBy"`
}

type toolSchemas struct {
	Pairs        []toolPair         `json:"pairs"`
	SidecarOwned []sidecarOwnedTool `json:"sidecarOwned"`
}

func loadToolSchemas(t *testing.T) toolSchemas {
	t.Helper()
	var schemas toolSchemas
	if err := json.Unmarshal(contractspec.MustLoad(t, "tool-schemas.json"), &schemas); err != nil {
		t.Fatalf("contracts/tool-schemas.json: %v", err)
	}
	return schemas
}

// schemaSurface decodes a tool schema into its property and required name sets.
func schemaSurface(t *testing.T, tool interface {
	Name() string
	Schema() json.RawMessage
}) (properties, required []string) {
	t.Helper()
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	if err := json.Unmarshal(tool.Schema(), &schema); err != nil {
		t.Fatalf("%s schema: %v", tool.Name(), err)
	}
	for name := range schema.Properties {
		properties = append(properties, name)
	}
	sort.Strings(properties)
	required = append(required, schema.Required...)
	sort.Strings(required)
	return properties, required
}

func cliTools() map[string]interface {
	Name() string
	Schema() json.RawMessage
} {
	return map[string]interface {
		Name() string
		Schema() json.RawMessage
	}{
		"read":  &ReadTool{},
		"write": &WriteTool{},
		"grep":  &GrepTool{},
		"find":  &FindTool{},
		"bash":  &BashTool{},
		"edit":  &EditTool{},
	}
}

func TestToolSchemaContract(t *testing.T) {
	schemas := loadToolSchemas(t)
	tools := cliTools()
	for _, pair := range schemas.Pairs {
		tool, ok := tools[pair.CLI]
		if !ok {
			t.Fatalf("contract names cli tool %q, which this package does not define", pair.CLI)
		}
		if pair.Incompatible {
			// The surfaces are declared incompatible (Edit/hashline); the fixture
			// still has to say why and point at the decision.
			if pair.Difference == nil || pair.Difference.Reason == "" || pair.Difference.Decision == "" {
				t.Fatalf("%s/%s is marked incompatible without a difference declaration", pair.Host, pair.CLI)
			}
			continue
		}
		want := append(append([]string(nil), pair.Properties...), pair.CLIExtras...)
		sort.Strings(want)
		got, _ := schemaSurface(t, tool)
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("%s properties = %v, want %v (fixture %s)", pair.CLI, got, want, pair.Properties)
		}
		_, gotRequired := schemaSurface(t, tool)
		wantRequired := append([]string(nil), pair.Required...)
		sort.Strings(wantRequired)
		if strings.Join(gotRequired, ",") != strings.Join(wantRequired, ",") {
			t.Fatalf("%s required = %v, want %v", pair.CLI, gotRequired, wantRequired)
		}
	}
}

// TestSidecarOwnedToolSchemas pins tools both surfaces define on their own. The
// fixture lists who must assert them so deleting one side's assertion cannot
// silently drop the contract.
func TestSidecarOwnedToolSchemas(t *testing.T) {
	schemas := loadToolSchemas(t)
	own := map[string]interface {
		Name() string
		Schema() json.RawMessage
	}{
		"Skill": &SkillTool{},
	}
	for _, contract := range schemas.SidecarOwned {
		if !contains(contract.AssertedBy, "root-go") {
			continue
		}
		tool, ok := own[contract.Tool]
		if !ok {
			t.Fatalf("fixture expects the root module to assert %q, which this package does not define", contract.Tool)
		}
		gotProperties, gotRequired := schemaSurface(t, tool)
		wantProperties := append([]string(nil), contract.Properties...)
		sort.Strings(wantProperties)
		wantRequired := append([]string(nil), contract.Required...)
		sort.Strings(wantRequired)
		if strings.Join(gotProperties, ",") != strings.Join(wantProperties, ",") {
			t.Fatalf("%s properties = %v, want %v", contract.Tool, gotProperties, wantProperties)
		}
		if strings.Join(gotRequired, ",") != strings.Join(wantRequired, ",") {
			t.Fatalf("%s required = %v, want %v", contract.Tool, gotRequired, wantRequired)
		}
	}
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// TestReadOffsetIsZeroBased pins the one semantic difference that is easy to
// regress: host-core's Read treats offset as a 0-based line index.
func TestReadOffsetIsZeroBased(t *testing.T) {
	var schema struct {
		Properties map[string]struct {
			Description string `json:"description"`
		} `json:"properties"`
	}
	if err := json.Unmarshal((&ReadTool{}).Schema(), &schema); err != nil {
		t.Fatalf("read schema: %v", err)
	}
	if desc := schema.Properties["offset"].Description; !strings.HasPrefix(desc, "0-based") {
		t.Fatalf("offset description must document the 0-based index, got %q", desc)
	}
}
