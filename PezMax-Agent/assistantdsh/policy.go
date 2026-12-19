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
	provider := map[string]any{
		"displayName": "PezMax BYOK", "apiKeyEnv": input.APIKeyEnv,
		"api": "openai-completions", "baseURL": input.BaseURL,
		"models": []map[string]any{{
			"id": input.Model, "name": input.Model,
			"contextWindow": input.ContextWindow, "maxTokens": input.MaxTokens,
			"reasoningEfforts": false,
		}},
	}
	// sdk-minimal starts without the model adapter. A non-insert configuration
	// patch targets an existing row and is warned/skipped when it is absent.
	// Register the package by name instead, alongside the default model,
	// matching the real-process smoke's fresh sdk-minimal composition.
	rows := []map[string]any{
		{"insert": []map[string]any{
			{
				"id": "agent-default-model", "name": "@deepseek-ai/dsh-agent-default-model",
				"config": map[string]string{"provider": input.Provider, "model": input.Model},
			},
			{
				"id": "llm-pi-ai", "name": "@deepseek-ai/dsh-llm-pi-ai",
				"config": map[string]any{"providers": map[string]any{input.Provider: provider}},
			},
		}},
	}
	return json.MarshalIndent(rows, "", "  ")
}
