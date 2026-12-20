package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// This is a cheap packaging check, not a model-quality evaluation: it keeps the
// skill discoverable (valid frontmatter) and its progressive-disclosure links
// present whenever the CLI/docs change.
func TestExamReviewSkillPackageIsDiscoverable(t *testing.T) {
	skillDir := filepath.Join("..", "..", "..", "skills", "exam-review")
	raw, err := os.ReadFile(filepath.Join(skillDir, "SKILL.md"))
	if err != nil {
		t.Fatalf("read SKILL.md: %v", err)
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		t.Fatalf("SKILL.md must start with YAML frontmatter")
	}
	end := strings.Index(text[4:], "\n---\n")
	if end < 0 {
		t.Fatalf("SKILL.md frontmatter is not closed")
	}
	frontmatter := text[4 : 4+end]
	if !regexp.MustCompile(`(?m)^name: exam-review$`).MatchString(frontmatter) {
		t.Fatalf("frontmatter must declare the kebab-case name exam-review")
	}
	if !regexp.MustCompile(`(?m)^description: Use when .{40,}$`).MatchString(frontmatter) {
		t.Fatalf("frontmatter must declare a model-facing Use when description")
	}
	refs := regexp.MustCompile(`references/[a-z0-9-]+\.md`).FindAllString(text, -1)
	if len(refs) < 3 {
		t.Fatalf("expected at least three progressive-disclosure references, got %v", refs)
	}
	seen := map[string]bool{}
	for _, ref := range refs {
		if seen[ref] {
			continue
		}
		seen[ref] = true
		info, err := os.Stat(filepath.Join(skillDir, filepath.FromSlash(ref)))
		if err != nil || info.IsDir() || info.Size() == 0 {
			t.Fatalf("referenced skill resource is missing or empty: %s", ref)
		}
	}
	for _, phrase := range []string{"不是真题", "AUTH_REQUIRED", "pezmax auth login", "resourceId", "workspace inventory"} {
		if !strings.Contains(text, phrase) {
			t.Fatalf("SKILL.md lost a critical guardrail: %q", phrase)
		}
	}
}
