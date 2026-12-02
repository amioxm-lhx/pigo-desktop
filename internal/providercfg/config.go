// Package providercfg holds the neutral provider configuration shared by the
// Repo Wiki CLI (which receives it as one stdin JSON object) and the desktop
// sidecar (which has an equivalent protocol.ProviderConfig row). Keeping the
// shape here lets the sidecar contract test prove the two never drift
// (plan §2.3 constraint 5 / §13 "Provider 契约").
//
// It deliberately imports no provider driver: this is data, not a client.
package providercfg

import (
	"encoding/json"
	"fmt"
	"strings"
)

// ModelConfig mirrors the models.dev metadata the desktop resolves for a row.
type ModelConfig struct {
	Name             string            `json:"name,omitempty"`
	API              string            `json:"api,omitempty"`
	BaseURL          string            `json:"baseUrl,omitempty"`
	Reasoning        bool              `json:"reasoning,omitempty"`
	ToolCall         *bool             `json:"toolCall,omitempty"`
	ThinkingLevelMap map[string]*string `json:"thinkingLevelMap,omitempty"`
	Input            []string          `json:"input,omitempty"`
	ContextWindow    int               `json:"contextWindow,omitempty"`
	MaxTokens        int               `json:"maxTokens,omitempty"`
	Headers          map[string]string `json:"headers,omitempty"`
}

// Config is the full provider row. APIKey is the only credential and must be
// supplied through the build input's stdin payload, never argv or a file.
type Config struct {
	ID                      string            `json:"id"`
	Name                    string            `json:"name"`
	VendorKey               string            `json:"vendorKey,omitempty"`
	BaseURL                 string            `json:"baseUrl,omitempty"`
	ModelID                 string            `json:"modelId"`
	APIKey                  string            `json:"apiKey"`
	AuthKind                string            `json:"authKind,omitempty"`
	APIStyle                string            `json:"apiStyle,omitempty"`
	SupportsReasoning       bool              `json:"supportsReasoning"`
	SupportsImages          *bool             `json:"supportsVision,omitempty"`
	SupportedThinkingLevels []string          `json:"supportedThinkingLevels,omitempty"`
	ModelConfig             *ModelConfig      `json:"modelConfig,omitempty"`
	Headers                 map[string]string `json:"headers,omitempty"`
}

// Build decodes the `provider` object of a Repo Wiki BuildInput. Re-marshaling
// through JSON keeps nested modelConfig/headers and numeric fields correct for
// both map[string]any (CLI) and json.Number producers.
func Build(raw map[string]any) (Config, error) {
	if len(raw) == 0 {
		return Config{}, nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return Config{}, fmt.Errorf("providercfg: encode: %w", err)
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return Config{}, fmt.Errorf("providercfg: decode: %w", err)
	}
	return c, nil
}

// Validate reports whether the config can drive a model call. An empty config
// is valid: Repo Wiki then stays in --no-llm / structure-only mode.
func (c Config) Validate() error {
	if strings.TrimSpace(c.ModelID) == "" {
		return fmt.Errorf("providercfg: modelId is required when a provider is supplied")
	}
	if strings.TrimSpace(c.APIStyle) == "" && (c.ModelConfig == nil || strings.TrimSpace(c.ModelConfig.API) == "") {
		return fmt.Errorf("providercfg: apiStyle (or modelConfig.api) is required")
	}
	return nil
}

// EffectiveBaseURL prefers the model-level override, matching the desktop.
func (c Config) EffectiveBaseURL() string {
	if c.ModelConfig != nil && strings.TrimSpace(c.ModelConfig.BaseURL) != "" {
		return strings.TrimSpace(c.ModelConfig.BaseURL)
	}
	return strings.TrimSpace(c.BaseURL)
}

// ResolveAPIStyle normalizes the apiStyle/modelConfig.api pair into one of
// "anthropic", "responses", "openai". The logic is intentionally identical to
// the desktop sidecar's resolveAPIStyle (verified by provider_test.go there).
func ResolveAPIStyle(style string, meta *ModelConfig) string {
	values := []string{style}
	if meta != nil {
		values = append(values, meta.API)
	}
	for _, value := range values {
		normalized := strings.ToLower(strings.TrimSpace(value))
		switch {
		case normalized == "", normalized == "auto":
			continue
		case strings.Contains(normalized, "anthropic"):
			return "anthropic"
		case strings.Contains(normalized, "response"), strings.Contains(normalized, "resp_api"):
			return "responses"
		default:
			return "openai"
		}
	}
	return "openai"
}
