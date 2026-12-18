package assistantdsh

import (
	"encoding/json"
	"fmt"
)

// MinimalPolicy returns a JSON patch (also valid YAML) for the shipped
// sdk-minimal surface. It starts from that small root, not the Desktop roster.
// Only row IDs present in the pinned minimal bundle are named here.
func MinimalPolicy(workspaceRoot string) ([]byte, error) {
	disabled := []string{
		"session-log-deepseek",
		"plugin-package-inventory-deepseek",
		"tool-fs",
		"pty",
		"terminal-bash",
		"terminal-pwsh",
		"persistent-bash",
		"persistent-pwsh",
		"mcp-resources",
		"jobs",
		"compaction-basic",
	}
	rows := make([]map[string]any, 0, len(disabled)+1)
	for _, id := range disabled {
		rows = append(rows, map[string]any{"id": id, "disabled": true})
	}
	rows = append(rows, map[string]any{
		"id": "sandbox-policy",
		"config": map[string]string{
			"mode":          "read-only",
			"workspaceRoot": workspaceRoot,
		},
	})
	return json.MarshalIndent(rows, "", "  ")
}

// ProviderConfig is the ordinary OpenAI-compatible BYOK route. Converting
// structs to JSON means user text cannot become another Cordis entry.
type ProviderConfig struct {
	Provider      string `json:"provider"`
	Model         string `json:"model"`
	BaseURL       string `json:"baseURL"`
	APIKeyEnv     string `json:"apiKeyEnv"`
	ContextWindow int    `json:"contextWindow"`
	MaxTokens     int    `json:"maxTokens"`
}

func ProviderPolicy(input ProviderConfig) ([]byte, error) {
	if input.Provider == "" || input.Model == "" || input.BaseURL == "" || input.APIKeyEnv == "" {
		return nil, fmt.Errorf("model provider, model, base URL and key reference are required")
	}
	if input.ContextWindow < 1 || input.ContextWindow > 1000000 || input.MaxTokens < 1 || input.MaxTokens > 65536 || input.MaxTokens > input.ContextWindow {
		return nil, fmt.Errorf("model limits are invalid")
	}
	rows := []map[string]any{{
		"insert": []map[string]any{{
			"id":   "llm-pi-ai-pezmax-byok",
			"name": "@deepseek-ai/dsh-llm-pi-ai/provider",
			"config": map[string]any{
				"provider":  input.Provider,
				"api":       "openai-completions",
				"baseURL":   input.BaseURL,
				"apiKeyEnv": input.APIKeyEnv,
				"models": []map[string]any{{
					"id": input.Model, "contextWindow": input.ContextWindow, "maxTokens": input.MaxTokens,
				}},
			},
		}},
	}}
	return json.MarshalIndent(rows, "", "  ")
}
