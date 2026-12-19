package runtime

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant"
	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistantdsh"
)

func assistantdshPublicEventMessage() assistantdsh.PublicEvent {
	return assistantdsh.PublicEvent{Kind: assistant.EventKindMessage, Role: "assistant", Text: "ok"}
}

func assistantdshPublicEventProgress() assistantdsh.PublicEvent {
	return assistantdsh.PublicEvent{Kind: assistant.EventKindProgress, Code: "searching", Label: "查找", State: "running"}
}

func assistantdshPublicEventOther() assistantdsh.PublicEvent {
	return assistantdsh.PublicEvent{Kind: assistant.EventKindTurn, State: "completed"}
}

func TestEncodeHostConfigUsesFixedCatalogEndpointAndTokenEnv(t *testing.T) {
	const catalog = "http://127.0.0.1:9033"
	raw, err := encodeHostConfig(catalog, assistant.Profile{Major: "计算机", Grade: "大一", Subjects: []string{"高等数学", "线性代数"}, Goal: "期末考试"})
	if err != nil {
		t.Fatal(err)
	}
	var host struct {
		Catalog struct {
			BaseURL  string `json:"baseUrl"`
			TokenEnv string `json:"tokenEnv"`
		} `json:"catalog"`
		StudyProfile struct {
			Text     string `json:"text"`
			MaxChars int    `json:"maxChars"`
		} `json:"studyProfile"`
	}
	if err := json.Unmarshal([]byte(raw), &host); err != nil {
		t.Fatal(err)
	}
	if host.Catalog.BaseURL != catalog || host.Catalog.TokenEnv != CatalogTokenEnv {
		t.Fatalf("catalog config = %#v", host.Catalog)
	}
	if host.StudyProfile.MaxChars != studyProfileMaxChars || !strings.Contains(host.StudyProfile.Text, "高等数学") || !strings.Contains(host.StudyProfile.Text, "期末考试") {
		t.Fatalf("study profile = %#v", host.StudyProfile)
	}
	if strings.Contains(raw, "apiKey") || strings.Contains(raw, "secret") || strings.Contains(raw, "Bearer") {
		t.Fatal("host config must not contain credential fragments")
	}
	fallback, err := encodeHostConfig(catalog, assistant.Profile{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fallback, "尚未设置专业、年级或课程") {
		t.Fatalf("empty profile fallback missing: %s", fallback)
	}
}

func TestStartWorkerRejectsUnsafeConversationAndOwnerBeforeFiles(t *testing.T) {
	root := t.TempDir()
	supervisor := &supervisor{config: Config{
		NodePath:   filepath.Join(root, "node"),
		CLIPath:    filepath.Join(root, "cli", "bin.js"),
		BundleDir:  filepath.Join(root, "bundle"),
		StorageDir: filepath.Join(root, "storage"),
		CatalogURL: "http://127.0.0.1:9033",
	}}
	profile := assistant.Profile{}
	model := assistant.WorkerModel{APIKey: "fixture-key", Model: "fixture-model", BaseURL: "https://fixture.invalid/v1"}
	for _, test := range []struct {
		name           string
		ownerID        int64
		conversationID string
	}{
		{"relative escape", 7, "../outside"},
		{"absolute escape", 7, `C:\outside`},
		{"separator", 7, "a/b"},
		{"empty", 7, ""},
		{"invalid owner", 0, "c1"},
	} {
		if _, err := supervisor.startWorker(context.Background(), test.ownerID, test.conversationID, profile, model, "token", "session"); err == nil {
			t.Errorf("%s: unsafe identity must be rejected", test.name)
		}
	}
	if entries, err := filepath.Glob(filepath.Join(root, "storage", "*", "*")); err != nil {
		t.Fatal(err)
	} else if len(entries) != 0 {
		t.Fatalf("unsafe identity created storage paths: %#v", entries)
	}
}
