package providercfg

import "testing"

func TestBuildDecodesFullProviderRow(t *testing.T) {
	enabled := true
	raw := map[string]any{
		"id":                      "vendor-a",
		"name":                    "Vendor A",
		"vendorKey":               "vendor-a",
		"baseUrl":                 "https://example.test/v1",
		"modelId":                 "model-x",
		"apiKey":                  "sk-secret",
		"authKind":                "api_key",
		"apiStyle":                "anthropic",
		"supportsReasoning":       true,
		"supportsVision":          enabled,
		"supportedThinkingLevels": []any{"low", "high"},
		"headers":                 map[string]any{"X-Vendor": "yes"},
		"modelConfig": map[string]any{
			"name":          "Model X",
			"api":           "anthropic",
			"baseUrl":       "https://override.test/v1",
			"contextWindow": 200000,
			"maxTokens":     8192,
			"input":         []any{"text", "image"},
		},
	}
	c, err := Build(raw)
	if err != nil {
		t.Fatal(err)
	}
	if c.ID != "vendor-a" || c.ModelID != "model-x" || c.APIKey != "sk-secret" {
		t.Fatalf("scalar fields lost: %+v", c)
	}
	if c.SupportsImages == nil || !*c.SupportsImages {
		t.Fatal("supportsVision pointer lost")
	}
	if len(c.SupportedThinkingLevels) != 2 || c.Headers["X-Vendor"] != "yes" {
		t.Fatalf("level/header fields lost: %+v", c)
	}
	if c.ModelConfig == nil || c.ModelConfig.ContextWindow != 200000 || len(c.ModelConfig.Input) != 2 {
		t.Fatalf("modelConfig lost: %+v", c.ModelConfig)
	}
	if got := c.EffectiveBaseURL(); got != "https://override.test/v1" {
		t.Fatalf("EffectiveBaseURL = %q, want model-level override", got)
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("full config should validate: %v", err)
	}
}

func TestBuildEmptyIsValidNoLLM(t *testing.T) {
	c, err := Build(nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.Validate() == nil {
		t.Fatal("empty config must not be usable for an LLM call without Validate")
	}
	if got := ResolveAPIStyle("", nil); got != "openai" {
		t.Fatalf("default style = %q, want openai", got)
	}
}

func TestResolveAPIStyleMatchesSidecar(t *testing.T) {
	cases := []struct {
		style string
		meta  *ModelConfig
		want  string
	}{
		{"anthropic", nil, "anthropic"},
		{"", &ModelConfig{API: "anthropic-messages"}, "anthropic"},
		{"auto", &ModelConfig{API: "openai-responses"}, "responses"},
		{"responses", nil, "responses"},
		{"resp_api", nil, "responses"},
		{"openai", nil, "openai"},
		{"auto", nil, "openai"},
		{"", nil, "openai"},
	}
	for _, tc := range cases {
		if got := ResolveAPIStyle(tc.style, tc.meta); got != tc.want {
			t.Fatalf("ResolveAPIStyle(%q, %+v) = %q, want %q", tc.style, tc.meta, got, tc.want)
		}
	}
}
