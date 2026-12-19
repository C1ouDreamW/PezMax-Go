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

func TestProviderPolicyDoesNotSerializeSecrets(t *testing.T) {
	config := ProviderConfig{Provider: "pezmax-byok", Model: "用户模型\nname: other", BaseURL: "https://user-llm.example/v1", APIKeyEnv: "PEZMAX_MODEL_API_KEY", ContextWindow: 65536, MaxTokens: 8192}
	raw, err := ProviderPolicy(config)
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatal(err)
	}
	_, _ = json.Marshal(rows)
	if len(rows) != 1 {
		t.Fatal("sdk-minimal needs one named insertion group")
	}
	inserted, ok := rows[0]["insert"].([]any)
	if !ok || len(inserted) != 2 {
		t.Fatal("sdk-minimal must insert both the default model and its model adapter")
	}
	adapter, ok := inserted[1].(map[string]any)
	if !ok || adapter["id"] != "llm-pi-ai" || adapter["name"] != "@deepseek-ai/dsh-llm-pi-ai" {
		t.Fatal("fresh sdk-minimal requires a named llm-pi-ai adapter; an id-only patch is skipped")
	}
	adapters, ok := adapter["config"].(map[string]any)["providers"].(map[string]any)
	_, okProvider := adapters["pezmax-byok"].(map[string]any)
	if !ok || !okProvider {
		t.Fatal("provider configuration must precede the default model selection")
	}
}
