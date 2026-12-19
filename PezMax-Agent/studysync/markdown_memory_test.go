package studysync

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMarkdownMemoryIsAuthoritativeAndExtensible(t *testing.T) {
	env := newTestEnv(t)
	dir := userDirForKey(t, env, issuerPlatform, "101")
	content := "# 学习偏好\n\n- 晚上十点后不要安排新任务。\n- 喜欢先看直觉解释，再看证明。\n- 未来的偏好可以自由追加，无需改表结构。\n"
	payload := map[string]any{"baseRevision": 0, "markdown": content}
	status, raw, _ := env.jsonRequest(http.MethodPut, "/v1/study/memory/markdown", tokenAlice, payload)
	if status != http.StatusOK {
		t.Fatalf("PUT markdown memory status=%d body=%s", status, raw)
	}
	doc := decodeInto[MemoryDocument](t, raw)
	if doc.Revision != 1 || !doc.Enabled || doc.Format != "markdown" || doc.Markdown == nil || *doc.Markdown != content {
		t.Fatalf("unexpected markdown memory response: %+v", doc)
	}
	if len(doc.Courses) != 0 || len(doc.Preferences) != 0 || doc.Grade != nil || doc.Major != "" {
		t.Fatalf("structured fields leaked into markdown memory: %+v", doc)
	}
	mdBytes, err := os.ReadFile(filepath.Join(dir, "memory.md"))
	if err != nil || string(mdBytes) != content {
		t.Fatalf("memory.md is not the canonical content err=%v content=%s", err, mdBytes)
	}
	// memory.json holds only metadata: no duplicated Markdown body in JSON.
	jsonBytes, err := os.ReadFile(filepath.Join(dir, "memory.json"))
	if err != nil {
		t.Fatalf("read memory.json: %v", err)
	}
	if strings.Contains(string(jsonBytes), "晚上十点") || strings.Contains(string(jsonBytes), `"markdown":`) {
		t.Fatalf("markdown content was duplicated into metadata JSON: %s", jsonBytes)
	}
	var meta map[string]any
	if err := json.Unmarshal(jsonBytes, &meta); err != nil || meta["format"] != "markdown" {
		t.Fatalf("metadata format not persisted: %v %v", err, meta)
	}
	status, mdRaw, _ := env.request(http.MethodGet, "/v1/study/memory.md", tokenAlice2, nil, "")
	if status != http.StatusOK || string(mdRaw) != content {
		t.Fatalf("GET memory.md status=%d body=%s", status, mdRaw)
	}
	status, ctxRaw, _ := env.jsonRequest(http.MethodGet, "/v1/study/memory/context", tokenAlice, nil)
	if status != http.StatusOK {
		t.Fatalf("context status=%d body=%s", status, ctxRaw)
	}
	ctx := decodeInto[memoryContextEnabled](t, ctxRaw)
	if !ctx.Enabled || ctx.Revision != 1 || ctx.Markdown != content || ctx.Memory.Format != "markdown" {
		t.Fatalf("unexpected markdown context: %+v", ctx)
	}

	// Revision conflicts never overwrite newer notes.
	status, conflictRaw, _ := env.jsonRequest(http.MethodPut, "/v1/study/memory/markdown", tokenAlice2, payload)
	if rev := expectError(t, status, conflictRaw, http.StatusConflict, codeRevisionConflict); rev == nil || *rev != 1 {
		t.Fatalf("revision conflict did not report current revision: %s", conflictRaw)
	}
	// Unknown fields, missing revision/content and oversized documents are rejected.
	before, _ := os.ReadFile(filepath.Join(dir, "memory.md"))
	for name, bad := range map[string]map[string]any{
		"unknown":     {"baseRevision": 1, "markdown": "x", "apiKey": "secret"},
		"no base":     {"markdown": "x"},
		"no markdown": {"baseRevision": 1},
		"huge":        {"baseRevision": 1, "markdown": strings.Repeat("偏", maxMemoryMarkdownBytes)},
	} {
		status, raw, _ = env.jsonRequest(http.MethodPut, "/v1/study/memory/markdown", tokenAlice, bad)
		if status != http.StatusBadRequest {
			t.Fatalf("%s: status=%d body=%s", name, status, raw)
		}
	}
	after, _ := os.ReadFile(filepath.Join(dir, "memory.md"))
	if string(before) != string(after) {
		t.Fatalf("rejected markdown edit changed file")
	}
	// Empty Markdown is allowed to clear memory, without changing the enabled switch.
	status, raw, _ = env.jsonRequest(http.MethodPut, "/v1/study/memory/markdown", tokenAlice, map[string]any{"baseRevision": 1, "markdown": ""})
	if status != http.StatusOK || decodeInto[MemoryDocument](t, raw).Revision != 2 {
		t.Fatalf("clear markdown memory status=%d body=%s", status, raw)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "memory.md")); err != nil || len(data) != 0 {
		t.Fatalf("cleared memory.md unexpected err=%v data=%q", err, data)
	}
	// Refill free-form Markdown; switching off preserves it and automatic remember stays rejected.
	status, raw, _ = env.jsonRequest(http.MethodPut, "/v1/study/memory/markdown", tokenAlice, map[string]any{"baseRevision": 2, "markdown": content})
	if status != http.StatusOK {
		t.Fatalf("refill markdown status=%d body=%s", status, raw)
	}
	status, raw, _ = env.jsonRequest(http.MethodPut, "/v1/study/memory/enabled", tokenAlice, map[string]any{"enabled": false, "baseRevision": 3})
	if status != http.StatusOK {
		t.Fatalf("disable status=%d body=%s", status, raw)
	}
	status, raw, _ = env.jsonRequest(http.MethodPost, "/v1/study/memory/remember", tokenAlice, memoryPayload(4, "不应自动写入", nil, nil))
	expectError(t, status, raw, http.StatusConflict, codeMemoryHibernated)
	if current := env.memoryState(tokenAlice); current.Format != "markdown" || !strings.Contains(mustRead(t, filepath.Join(dir, "memory.md")), "自由追加") {
		t.Fatalf("hibernation changed markdown memory: %+v", current)
	}
}

func TestMarkdownMemorySurvivesRestartAndDirectMarkdownEditIsCanonical(t *testing.T) {
	first := newTestEnv(t)
	dir := userDirForKey(t, first, issuerPlatform, "101")
	content := "# 学习偏好\n\n- 偏好：先直觉后证明\n- 这是一个未来才出现的偏好字段，不修改任何 Go 结构。\n"
	status, raw, _ := first.jsonRequest(http.MethodPut, "/v1/study/memory/markdown", tokenAlice, map[string]any{"baseRevision": 0, "markdown": content})
	if status != http.StatusOK {
		t.Fatalf("seed markdown status=%d body=%s", status, raw)
	}
	// Rewrite memory.md on disk to prove it is the source, not a projection.
	edited := content + "- 直接编辑 memory.md 的更正也会被读取。\n"
	if err := os.WriteFile(filepath.Join(dir, "memory.md"), []byte(edited), 0o600); err != nil {
		t.Fatalf("write canonical markdown: %v", err)
	}
	second := newTestEnvWithOptions(t, envOptions{dir: first.dir})
	status, mdRaw, _ := second.request(http.MethodGet, "/v1/study/memory.md", tokenAlice, nil, "")
	if status != http.StatusOK || string(mdRaw) != edited {
		t.Fatalf("restart lost canonical markdown status=%d body=%s", status, mdRaw)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "memory.md")); string(data) != edited {
		t.Fatalf("readMemory regenerated over canonical markdown: %s", data)
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}
