package assistantdsh

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestMinimalPolicyKeepsOnlyRequiredSurfaces(t *testing.T) {
	raw, err := MinimalPolicy(`C:\scratch\pezmax`)
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if json.Unmarshal(raw, &rows) != nil {
		t.Fatal("minimal policy must also be JSON for parser-free generation")
	}
	text := string(raw)
	for _, id := range []string{"session-log-deepseek", "pty", "terminal-bash", "terminal-pwsh", "persistent-bash", "persistent-pwsh", "mcp-resources", "compaction-basic"} {
		if !strings.Contains(text, `"id": "`+id+`"`) {
			t.Errorf("missing intentional disabled row %q", id)
		}
	}
	if !strings.Contains(text, `"mode": "read-only"`) || !strings.Contains(text, `C:\\scratch\\pezmax`) {
		t.Fatal("explicit sandbox and workspace are required")
	}
}

func TestProviderPolicyRegistersNamedAdapterInInsertWithProviderAndKeyEnv(t *testing.T) {
	const model = "用户模型\nname: other"
	const baseURL = "https://user-llm.example/v1"
	const keyEnv = "PEZMAX_MODEL_API_KEY"
	config := ProviderConfig{Provider: "pezmax-byok", Model: model, BaseURL: baseURL, APIKeyEnv: keyEnv, ContextWindow: 65536, MaxTokens: 8192}
	raw, err := ProviderPolicy(config)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	var rows []map[string]any
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatal("sdk-minimal needs one named insertion group")
	}
	if _, hasIDOnly := rows[0]["id"]; hasIDOnly {
		t.Fatal("fresh sdk-minimal adapter must be inserted by name, not patched by id alone")
	}
	inserted, ok := rows[0]["insert"].([]any)
	if !ok || len(inserted) != 2 {
		t.Fatal("sdk-minimal must insert both the default model and its model adapter in one layer")
	}
	var defaultRow, adapter map[string]any
	for _, value := range inserted {
		row, ok := value.(map[string]any)
		if !ok {
			t.Fatal("inserted rows must be objects")
		}
		switch row["id"] {
		case "agent-default-model":
			defaultRow = row
		case "llm-pi-ai":
			adapter = row
		default:
			t.Fatalf("unexpected inserted row %#v", row["id"])
		}
	}
	if defaultRow == nil || defaultRow["name"] != "@deepseek-ai/dsh-agent-default-model" {
		t.Fatal("default model must be registered by its package name in the same insertion layer")
	}
	if adapter == nil || adapter["name"] != "@deepseek-ai/dsh-llm-pi-ai" {
		t.Fatal("fresh sdk-minimal requires a named llm-pi-ai adapter; an id-only patch is skipped")
	}
	defaultConfig, ok := defaultRow["config"].(map[string]any)
	if !ok || defaultConfig["provider"] != "pezmax-byok" || defaultConfig["model"] != model {
		t.Fatalf("unexpected default model config: %#v", defaultRow["config"])
	}
	adapterConfig, ok := adapter["config"].(map[string]any)
	if !ok {
		t.Fatal("adapter config must be an object")
	}
	providers, ok := adapterConfig["providers"].(map[string]any)
	if !ok {
		t.Fatal("adapter config must declare providers")
	}
	provider, ok := providers["pezmax-byok"].(map[string]any)
	if !ok {
		t.Fatal("provider configuration must be keyed by the configured provider id")
	}
	if provider["apiKeyEnv"] != keyEnv {
		t.Fatalf("provider apiKeyEnv = %#v, want %q", provider["apiKeyEnv"], keyEnv)
	}
	if provider["baseURL"] != baseURL || provider["api"] != "openai-completions" || provider["displayName"] != "PezMax BYOK" {
		t.Fatalf("unexpected provider route: %#v", provider)
	}
	models, ok := provider["models"].([]any)
	if !ok || len(models) != 1 {
		t.Fatalf("provider models = %#v", provider["models"])
	}
	entry, ok := models[0].(map[string]any)
	if !ok || entry["id"] != model || entry["name"] != model || entry["contextWindow"] != float64(65536) || entry["maxTokens"] != float64(8192) || entry["reasoningEfforts"] != false {
		t.Fatalf("unexpected model entry: %#v", models[0])
	}
	// Credentials are referenced by environment variable name only. No literal
	// secret field or YAML-injected row may appear in the serialized policy.
	for _, forbidden := range []string{`"apiKey"`, `"apiKeyValue"`, `"secret"`, "fixture-secret-value"} {
		if strings.Contains(text, forbidden) {
			t.Errorf("provider policy serialized forbidden fragment %q", forbidden)
		}
	}
}

func TestProviderPolicyRejectsIncompleteInputsAndLimits(t *testing.T) {
	valid := ProviderConfig{Provider: "pezmax-byok", Model: "fixture", BaseURL: "https://fixture.invalid/v1", APIKeyEnv: "PEZMAX_MODEL_API_KEY", ContextWindow: 65536, MaxTokens: 8192}
	cases := []struct {
		name string
		edit func(*ProviderConfig)
	}{
		{"missing provider", func(c *ProviderConfig) { c.Provider = "" }},
		{"missing model", func(c *ProviderConfig) { c.Model = "" }},
		{"missing base url", func(c *ProviderConfig) { c.BaseURL = "" }},
		{"missing key env", func(c *ProviderConfig) { c.APIKeyEnv = "" }},
		{"zero context", func(c *ProviderConfig) { c.ContextWindow = 0 }},
		{"zero max tokens", func(c *ProviderConfig) { c.MaxTokens = 0 }},
		{"max tokens exceed context", func(c *ProviderConfig) { c.ContextWindow = 4096; c.MaxTokens = 8192 }},
		{"max tokens too high", func(c *ProviderConfig) { c.ContextWindow = 200000; c.MaxTokens = 65537 }},
	}
	for _, test := range cases {
		config := valid
		test.edit(&config)
		if _, err := ProviderPolicy(config); err == nil {
			t.Errorf("%s: expected validation error", test.name)
		}
	}
}
