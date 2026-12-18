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
	var rows []struct {
		Insert []struct {
			Config struct {
				Models []struct {
					ID string `json:"id"`
				} `json:"models"`
			} `json:"config"`
		} `json:"insert"`
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || len(rows[0].Insert) != 1 || len(rows[0].Insert[0].Config.Models) != 1 || rows[0].Insert[0].Config.Models[0].ID != config.Model {
		t.Fatal("model text was interpreted as Cordis YAML structure")
	}
}
