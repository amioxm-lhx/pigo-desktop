package runtime

import (
	"testing"

	"github.com/smallnest/pigo/desktop/sidecar/internal/protocol"
	"github.com/smallnest/pigo/internal/providercfg"
)

// This test lives in the sidecar module (plan §2.3 constraint 5): the root
// module cannot import desktop/sidecar/internal/..., so the providercfg ↔
// buildProvider contract must be asserted here and run separately via
// `cd desktop/sidecar && go test ./...`.
func TestProviderConfigContract(t *testing.T) {
	yes := true
	low := "low"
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
		"supportsVision":          true,
		"supportedThinkingLevels": []any{"low", "high"},
		"headers":                 map[string]any{"X-Vendor": "yes"},
		"modelConfig": map[string]any{
			"name":             "Model X",
			"api":              "anthropic-messages",
			"baseUrl":          "https://override.test/v1",
			"reasoning":        true,
			"toolCall":         true,
			"input":            []any{"text", "image"},
			"contextWindow":    200000,
			"maxTokens":        8192,
			"thinkingLevelMap": map[string]any{"minimal": low},
		},
	}

	c, err := providercfg.Build(raw)
	if err != nil {
		t.Fatal(err)
	}

	// The desktop row built from the same payload must agree field by field.
	pc := protocol.ProviderConfig{
		ID:                      "vendor-a",
		Name:                    "Vendor A",
		VendorKey:               "vendor-a",
		BaseURL:                 "https://example.test/v1",
		ModelID:                 "model-x",
		APIKey:                  "sk-secret",
		AuthKind:                "api_key",
		APIStyle:                "anthropic",
		SupportsReasoning:       true,
		SupportsImages:          &yes,
		SupportedThinkingLevels: []string{"low", "high"},
		Headers:                 map[string]string{"X-Vendor": "yes"},
		ModelConfig: &protocol.ModelConfig{
			Name:             "Model X",
			API:              "anthropic-messages",
			BaseURL:          "https://override.test/v1",
			Reasoning:        true,
			ToolCall:         &yes,
			Input:            []string{"text", "image"},
			ContextWindow:    200000,
			MaxTokens:        8192,
			ThinkingLevelMap: map[string]*string{"minimal": &low},
		},
	}

	if c.ID != pc.ID || c.Name != pc.Name || c.VendorKey != pc.VendorKey ||
		c.BaseURL != pc.BaseURL || c.ModelID != pc.ModelID || c.APIKey != pc.APIKey ||
		c.AuthKind != pc.AuthKind || c.APIStyle != pc.APIStyle {
		t.Fatalf("scalar contract drift:\nprovidercfg=%+v\nprotocol=%+v", c, pc)
	}
	if !c.SupportsReasoning || !pc.SupportsReasoning {
		t.Fatal("supportsReasoning drift")
	}
	if c.SupportsImages == nil || pc.SupportsImages == nil ||
		*c.SupportsImages != *pc.SupportsImages {
		t.Fatal("supportsVision drift")
	}
	if len(c.SupportedThinkingLevels) != len(pc.SupportedThinkingLevels) ||
		c.SupportedThinkingLevels[0] != pc.SupportedThinkingLevels[0] ||
		c.Headers["X-Vendor"] != pc.Headers["X-Vendor"] {
		t.Fatal("levels/headers drift")
	}
	if c.ModelConfig == nil || pc.ModelConfig == nil {
		t.Fatal("modelConfig drift")
	}
	if c.ModelConfig.Name != pc.ModelConfig.Name ||
		c.ModelConfig.API != pc.ModelConfig.API ||
		c.ModelConfig.BaseURL != pc.ModelConfig.BaseURL ||
		c.ModelConfig.ContextWindow != pc.ModelConfig.ContextWindow ||
		c.ModelConfig.MaxTokens != pc.ModelConfig.MaxTokens ||
		c.ModelConfig.Reasoning != pc.ModelConfig.Reasoning {
		t.Fatal("modelConfig scalar drift")
	}
	if c.EffectiveBaseURL() != providerBaseURL(pc) {
		t.Fatalf("base URL drift: %q != %q", c.EffectiveBaseURL(), providerBaseURL(pc))
	}

	meta := &providercfg.ModelConfig{API: c.ModelConfig.API}
	if got, want := providercfg.ResolveAPIStyle(c.APIStyle, meta),
		resolveAPIStyle(pc.APIStyle, pc.ModelConfig); got != want {
		t.Fatalf("apiStyle resolution drift: providercfg=%q sidecar=%q", got, want)
	}

	_, model, err := buildProvider(pc)
	if err != nil {
		t.Fatal(err)
	}
	if model.ID != c.ModelID || model.Provider != c.ID ||
		model.ContextWindow != c.ModelConfig.ContextWindow ||
		model.MaxOutputTokens != c.ModelConfig.MaxTokens ||
		!model.SupportsThinking || !model.SupportsImages {
		t.Fatalf("buildProvider model drift: %+v", model)
	}
}

// Every style the desktop can resolve must resolve identically on both sides.
func TestResolveAPIStyleContract(t *testing.T) {
	cases := []struct {
		style string
		api   string
	}{
		{"anthropic", ""},
		{"auto", "anthropic-messages"},
		{"responses", ""},
		{"auto", "openai-responses"},
		{"openai", ""},
		{"auto", ""},
	}
	for _, tc := range cases {
		meta := &protocol.ModelConfig{API: tc.api}
		neutral := &providercfg.ModelConfig{API: tc.api}
		got := providercfg.ResolveAPIStyle(tc.style, neutral)
		want := resolveAPIStyle(tc.style, meta)
		if got != want {
			t.Fatalf("style %q/%q: providercfg=%q sidecar=%q", tc.style, tc.api, got, want)
		}
	}
}
