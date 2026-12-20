package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func writeWorkspaceFile(t *testing.T, root, rel, content string) string {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestWorkspaceInitAndInventory(t *testing.T) {
	testEnvironment(t)
	root := t.TempDir()
	code, stdout, stderr := execute(t, []string{"workspace", "init", root}, "")
	if code != 0 || stderr != "" {
		t.Fatalf("init failed code=%d stderr=%s", code, stderr)
	}
	initResultValue := decodeObject(t, stdout)
	if initResultValue["ok"] != true {
		t.Fatalf("unexpected init result: %v", initResultValue)
	}
	for _, rel := range []string{"materials", "materials/pezmax", "derived", "output", ".exam-review", ".exam-review/manifest.json"} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("missing initialized path %s: %v", rel, err)
		}
	}

	same := "duplicate content for workspace"
	writeWorkspaceFile(t, root, "materials/老师笔记.md", same)
	writeWorkspaceFile(t, root, "materials/pezmax/file-4242-高数真题.pdf", same)
	writeWorkspaceFile(t, root, "materials/other.txt", "other content")
	writeWorkspaceFile(t, root, "derived/cache.txt", "derived")
	writeWorkspaceFile(t, root, "output/report.md", "output")
	writeWorkspaceFile(t, root, ".exam-review/junk.txt", "state")

	code, stdout, stderr = execute(t, []string{"workspace", "inventory", root, "--limit", "10"}, "")
	if code != 0 || stderr != "" {
		t.Fatalf("inventory failed code=%d stderr=%s", code, stderr)
	}
	result := decodeObject(t, stdout)
	summary := result["summary"].(map[string]any)
	if summary["files"] != float64(3) || summary["duplicateGroups"] != float64(1) {
		t.Fatalf("unexpected summary: %v", summary)
	}
	byKind := summary["byKind"].(map[string]any)
	if byKind["md"] != float64(1) || byKind["pdf"] != float64(1) || byKind["txt"] != float64(1) {
		t.Fatalf("unexpected kinds: %v", byKind)
	}
	if result["omitted"] != float64(0) {
		t.Fatalf("unexpected omitted: %v", result["omitted"])
	}
	groups := result["duplicateGroups"].([]any)
	if len(groups) != 1 {
		t.Fatalf("expected one duplicate group: %v", groups)
	}
	group := groups[0].([]any)
	if len(group) != 2 || group[0] != "materials/pezmax/file-4242-高数真题.pdf" || group[1] != "materials/老师笔记.md" {
		t.Fatalf("unexpected duplicate group: %v", group)
	}

	rawManifest, err := os.ReadFile(filepath.Join(root, ".exam-review", "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest manifestDocument
	if err := json.Unmarshal(rawManifest, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.SchemaVersion != 1 || len(manifest.Sources) != 3 || manifest.Sources[0].Path != "materials/other.txt" {
		t.Fatalf("unexpected manifest: %+v", manifest)
	}
	digest := sha256.Sum256([]byte(same))
	hash := hex.EncodeToString(digest[:])
	foundPezmax := false
	for _, source := range manifest.Sources {
		if source.Path == "materials/pezmax/file-4242-高数真题.pdf" {
			foundPezmax = true
			if source.Origin != "pezmax" || source.ResourceID != "file-4242" || source.SHA256 != hash || source.Kind != "pdf" {
				t.Fatalf("unexpected pezmax source: %+v", source)
			}
		}
		for _, excluded := range []string{"derived/", "output/", ".exam-review/"} {
			if len(source.Path) >= len(excluded) && source.Path[:len(excluded)] == excluded {
				t.Fatalf("reserved path included: %s", source.Path)
			}
		}
	}
	if !foundPezmax {
		t.Fatalf("downloaded resource missing from manifest")
	}

	// Re-running init keeps files and reports which directories already exist.
	code, stdout, stderr = execute(t, []string{"workspace", "init", root}, "")
	if code != 0 || stderr != "" {
		t.Fatalf("re-init failed: code=%d stderr=%s", code, stderr)
	}
	second := decodeObject(t, stdout)
	if len(second["existing"].([]any)) != 5 || len(second["created"].([]any)) != 0 {
		t.Fatalf("unexpected second init: %v", second)
	}
	if _, err := os.Stat(filepath.Join(root, "materials", "other.txt")); err != nil {
		t.Fatalf("init removed a user file: %v", err)
	}

	// --limit bounds the detailed listing without hiding the full manifest.
	code, stdout, stderr = execute(t, []string{"workspace", "inventory", root, "--limit", "1"}, "")
	if code != 0 || stderr != "" {
		t.Fatalf("limited inventory failed code=%d stderr=%s", code, stderr)
	}
	limited := decodeObject(t, stdout)
	if len(limited["files"].([]any)) != 1 || limited["omitted"] != float64(2) {
		t.Fatalf("unexpected limited listing: %v", limited)
	}
}

func TestWorkspaceInventoryRequiresInitializedWorkspace(t *testing.T) {
	testEnvironment(t)
	root := t.TempDir()
	writeWorkspaceFile(t, root, "loose.txt", "not initialized")
	code, _, stderr := execute(t, []string{"workspace", "inventory", root}, "")
	if code != 2 || stderr == "" {
		t.Fatalf("expected uninitialized workspace error, code=%d stderr=%s", code, stderr)
	}
	if decoded := decodeObject(t, stderr); decoded["error"].(map[string]any)["code"] != "CONFIG_ERROR" {
		t.Fatalf("unexpected error: %s", stderr)
	}
}
