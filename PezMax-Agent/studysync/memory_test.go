package studysync

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMemoryDefaultsJsonMarkdownSameWrite(t *testing.T) {
	env := newTestEnv(t)
	aliceDir := userDirForKey(t, env, issuerPlatform, "101")

	// Fresh user defaults: enabled=true, revision=0, empty arrays (not null).
	status, raw, _ := env.jsonRequest(http.MethodGet, "/v1/study/memory", tokenAlice, nil)
	if status != http.StatusOK {
		t.Fatalf("GET memory status=%d body=%s", status, raw)
	}
	doc := decodeInto[MemoryDocument](t, raw)
	if !doc.Enabled || doc.Revision != 0 || doc.Major != "" || doc.Grade != nil ||
		doc.Courses == nil || len(doc.Courses) != 0 || doc.Preferences == nil || len(doc.Preferences) != 0 {
		t.Fatalf("unexpected default memory: %+v", doc)
	}
	for _, want := range []string{`"enabled":true`, `"revision":0`, `"courses":[]`, `"preferences":[]`} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("default memory JSON %s missing %s", raw, want)
		}
	}

	// Default Markdown view is authenticated and readable.
	status, mdRaw, headers := env.request(http.MethodGet, "/v1/study/memory.md", tokenAlice, nil, "")
	if status != http.StatusOK || !strings.HasPrefix(headers.Get("Content-Type"), "text/markdown") {
		t.Fatalf("GET memory.md status=%d headers=%v body=%s", status, headers, mdRaw)
	}
	if !strings.Contains(string(mdRaw), "# 学习记忆") || !strings.Contains(string(mdRaw), "修订：0") ||
		!strings.Contains(string(mdRaw), "已启用") {
		t.Fatalf("default markdown unexpected: %s", mdRaw)
	}
	status, mdRaw, _ = env.request(http.MethodGet, "/v1/study/memory.md", "", nil, "")
	expectError(t, status, mdRaw, http.StatusUnauthorized, codeAuthRequired)

	courses, prefs := sampleCourseAndPrefs()
	payload := memoryPayload(0, "计算机科学与技术", courses, prefs)
	payload["grade"] = map[string]any{"value": "大二", "asOfTerm": "2026秋"}
	status, raw, _ = env.jsonRequest(http.MethodPut, "/v1/study/memory", tokenAlice, payload)
	if status != http.StatusOK {
		t.Fatalf("PUT memory status=%d body=%s", status, raw)
	}
	updated := decodeInto[MemoryDocument](t, raw)
	if updated.Revision != 1 || !updated.Enabled || updated.UpdatedAt == "" ||
		updated.Major != "计算机科学与技术" || updated.Grade == nil || updated.Grade.Value != "大二" ||
		updated.Grade.AsOfTerm != "2026秋" || len(updated.Courses) != 1 || len(updated.Preferences) != 1 {
		t.Fatalf("unexpected updated memory: %+v", updated)
	}

	// JSON and Markdown are both materialized in the same locked write.
	jsonBytes, err := os.ReadFile(filepath.Join(aliceDir, "memory.json"))
	if err != nil {
		t.Fatalf("read memory.json: %v", err)
	}
	mdBytes, err := os.ReadFile(filepath.Join(aliceDir, "memory.md"))
	if err != nil {
		t.Fatalf("read memory.md: %v", err)
	}
	onDisk := decodeInto[MemoryDocument](t, jsonBytes)
	if onDisk.Revision != 1 || onDisk.Major != "计算机科学与技术" ||
		len(onDisk.Courses) != 1 || onDisk.Preferences[0].Value != "红旗飘飘、花里胡哨" {
		t.Fatalf("memory.json mismatch: %+v", onDisk)
	}
	mdText := string(mdBytes)
	for _, want := range []string{
		"计算机科学与技术", "大二", "2026秋", "高等数学", "course_gaoshu_2026",
		"2026秋", "active", "2027-01-10T09:00:00+08:00", "attempt_regular_1",
		"regular", "planned", "期末考试", "pref_ppt_style", "ppt.style",
		"红旗飘飘、花里胡哨", "PPT", "用户明确要求", "修订：1", updated.UpdatedAt,
	} {
		if !strings.Contains(mdText, want) {
			t.Fatalf("memory.md missing %q:\n%s", want, mdText)
		}
	}
	status, servedMD, _ := env.request(http.MethodGet, "/v1/study/memory.md", tokenAlice2, nil, "")
	if status != http.StatusOK || string(servedMD) != mdText {
		t.Fatalf("served markdown mismatch status=%d", status)
	}

	// Enabled context carries content and the same Markdown projection.
	status, raw, _ = env.jsonRequest(http.MethodGet, "/v1/study/memory/context", tokenAlice, nil)
	if status != http.StatusOK {
		t.Fatalf("context status=%d body=%s", status, raw)
	}
	ctx := decodeInto[memoryContextEnabled](t, raw)
	if !ctx.Enabled || ctx.Revision != 1 || ctx.Memory.Major != "计算机科学与技术" || ctx.Markdown != mdText {
		t.Fatalf("unexpected enabled context: %+v", ctx)
	}

	// Remember advances revision and updates both projections.
	rememberPayload := memoryPayload(1, "软件工程", courses, prefs)
	status, raw, _ = env.jsonRequest(http.MethodPost, "/v1/study/memory/remember", tokenAlice, rememberPayload)
	if status != http.StatusOK {
		t.Fatalf("remember status=%d body=%s", status, raw)
	}
	remembered := decodeInto[MemoryDocument](t, raw)
	if remembered.Revision != 2 || remembered.Major != "软件工程" {
		t.Fatalf("unexpected remember result: %+v", remembered)
	}
	mdBytes, err = os.ReadFile(filepath.Join(aliceDir, "memory.md"))
	if err != nil || !strings.Contains(string(mdBytes), "软件工程") || !strings.Contains(string(mdBytes), "修订：2") {
		t.Fatalf("memory.md not regenerated after remember: err=%v md=%s", err, mdBytes)
	}

	// Stale baseRevision conflicts include currentRevision and do not overwrite.
	beforeJSON, _ := os.ReadFile(filepath.Join(aliceDir, "memory.json"))
	beforeMD, _ := os.ReadFile(filepath.Join(aliceDir, "memory.md"))
	status, raw, _ = env.jsonRequest(http.MethodPut, "/v1/study/memory", tokenAlice, memoryPayload(1, "覆盖失败", nil, nil))
	rev := expectError(t, status, raw, http.StatusConflict, codeRevisionConflict)
	if rev == nil || *rev != 2 {
		t.Fatalf("REVISION_CONFLICT currentRevision=%v want 2 body=%s", rev, raw)
	}
	status, raw, _ = env.jsonRequest(http.MethodPost, "/v1/study/memory/remember", tokenAlice, memoryPayload(1, "自动覆盖失败", nil, nil))
	rev = expectError(t, status, raw, http.StatusConflict, codeRevisionConflict)
	if rev == nil || *rev != 2 {
		t.Fatalf("remember conflict currentRevision=%v want 2 body=%s", rev, raw)
	}
	status, raw, _ = env.jsonRequest(http.MethodPut, "/v1/study/memory/enabled", tokenAlice, map[string]any{
		"enabled": false, "baseRevision": 1,
	})
	rev = expectError(t, status, raw, http.StatusConflict, codeRevisionConflict)
	if rev == nil || *rev != 2 {
		t.Fatalf("enabled conflict currentRevision=%v want 2 body=%s", rev, raw)
	}
	afterJSON, _ := os.ReadFile(filepath.Join(aliceDir, "memory.json"))
	afterMD, _ := os.ReadFile(filepath.Join(aliceDir, "memory.md"))
	if string(beforeJSON) != string(afterJSON) || string(beforeMD) != string(afterMD) {
		t.Fatalf("conflict modified memory files")
	}
}

func TestMemoryHibernationKeepsDataManualEditAndReopen(t *testing.T) {
	env := newTestEnv(t)
	aliceDir := userDirForKey(t, env, issuerPlatform, "101")
	courses, prefs := sampleCourseAndPrefs()

	status, raw, _ := env.jsonRequest(http.MethodPut, "/v1/study/memory", tokenAlice, memoryPayload(0, "初始专业", courses, prefs))
	if status != http.StatusOK {
		t.Fatalf("PUT memory status=%d body=%s", status, raw)
	}
	status, raw, _ = env.jsonRequest(http.MethodPut, "/v1/study/memory/enabled", tokenAlice, map[string]any{
		"enabled": false, "baseRevision": 1,
	})
	if status != http.StatusOK {
		t.Fatalf("disable memory status=%d body=%s", status, raw)
	}
	offDoc := decodeInto[MemoryDocument](t, raw)
	if offDoc.Enabled || offDoc.Revision != 2 || offDoc.Major != "初始专业" || len(offDoc.Courses) != 1 {
		t.Fatalf("disable changed or dropped content: %+v", offDoc)
	}

	beforeJSON, _ := os.ReadFile(filepath.Join(aliceDir, "memory.json"))
	beforeMD, _ := os.ReadFile(filepath.Join(aliceDir, "memory.md"))

	// Agent remember while disabled: 409 MEMORY_HIBERNATED, no file write.
	status, raw, _ = env.jsonRequest(http.MethodPost, "/v1/study/memory/remember", tokenAlice, memoryPayload(2, "自动写入应拒绝", nil, nil))
	expectError(t, status, raw, http.StatusConflict, codeMemoryHibernated)
	afterJSON, _ := os.ReadFile(filepath.Join(aliceDir, "memory.json"))
	afterMD, _ := os.ReadFile(filepath.Join(aliceDir, "memory.md"))
	if string(beforeJSON) != string(afterJSON) || string(beforeMD) != string(afterMD) {
		t.Fatalf("hibernated remember modified files")
	}
	still := env.memoryState(tokenAlice)
	if still.Revision != 2 || still.Major != "初始专业" || still.Enabled {
		t.Fatalf("hibernated remember changed state: %+v", still)
	}

	// Disabled context exposes only enabled/revision, never memory content.
	status, raw, _ = env.jsonRequest(http.MethodGet, "/v1/study/memory/context", tokenAlice, nil)
	if status != http.StatusOK {
		t.Fatalf("disabled context status=%d body=%s", status, raw)
	}
	offCtx := decodeInto[memoryContextDisabled](t, raw)
	if offCtx.Enabled || offCtx.Revision != 2 {
		t.Fatalf("unexpected disabled context: %+v", offCtx)
	}
	var contextKeys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &contextKeys); err != nil {
		t.Fatalf("context decode: %v", err)
	}
	if len(contextKeys) != 2 || contextKeys["enabled"] == nil || contextKeys["revision"] == nil {
		t.Fatalf("disabled context leaked extra keys: %s", raw)
	}
	for _, forbidden := range []string{"初始专业", "高等数学", "preferences", "markdown", "memory"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("disabled context leaked %q: %s", forbidden, raw)
		}
	}

	// Management view and Markdown still show the retained record.
	status, raw, _ = env.jsonRequest(http.MethodGet, "/v1/study/memory", tokenAlice, nil)
	management := decodeInto[MemoryDocument](t, raw)
	if management.Major != "初始专业" || len(management.Courses) != 1 || management.Enabled {
		t.Fatalf("management view dropped hibernated content: %+v", management)
	}
	status, mdRaw, _ := env.request(http.MethodGet, "/v1/study/memory.md", tokenAlice, nil, "")
	if status != http.StatusOK || !strings.Contains(string(mdRaw), "初始专业") || !strings.Contains(string(mdRaw), "已关闭") {
		t.Fatalf("hibernated markdown status=%d body=%s", status, mdRaw)
	}

	// Manual user edit is allowed while disabled and persists text + Markdown.
	status, raw, _ = env.jsonRequest(http.MethodPut, "/v1/study/memory", tokenAlice, memoryPayload(2, "手动纠正", nil, nil))
	if status != http.StatusOK {
		t.Fatalf("manual edit while disabled status=%d body=%s", status, raw)
	}
	manual := decodeInto[MemoryDocument](t, raw)
	if manual.Enabled || manual.Revision != 3 || manual.Major != "手动纠正" ||
		manual.Courses == nil || len(manual.Courses) != 0 || manual.Preferences == nil || len(manual.Preferences) != 0 {
		t.Fatalf("manual disabled edit unexpected: %+v", manual)
	}
	mdBytes, err := os.ReadFile(filepath.Join(aliceDir, "memory.md"))
	if err != nil || !strings.Contains(string(mdBytes), "手动纠正") || !strings.Contains(string(mdBytes), "已关闭") ||
		!strings.Contains(string(mdBytes), "修订：3") {
		t.Fatalf("manual disabled edit did not update markdown: err=%v md=%s", err, mdBytes)
	}

	// Remember still rejected while disabled, even with the current revision.
	beforeJSON, _ = os.ReadFile(filepath.Join(aliceDir, "memory.json"))
	status, raw, _ = env.jsonRequest(http.MethodPost, "/v1/study/memory/remember", tokenAlice, memoryPayload(3, "仍应拒绝", nil, nil))
	expectError(t, status, raw, http.StatusConflict, codeMemoryHibernated)
	afterJSON, _ = os.ReadFile(filepath.Join(aliceDir, "memory.json"))
	if string(beforeJSON) != string(afterJSON) {
		t.Fatalf("remember wrote while disabled after manual edit")
	}

	// Reopen: context returns the retained manual content again, remember works.
	status, raw, _ = env.jsonRequest(http.MethodPut, "/v1/study/memory/enabled", tokenAlice, map[string]any{
		"enabled": true, "baseRevision": 3,
	})
	if status != http.StatusOK {
		t.Fatalf("re-enable status=%d body=%s", status, raw)
	}
	reopened := decodeInto[MemoryDocument](t, raw)
	if !reopened.Enabled || reopened.Revision != 4 || reopened.Major != "手动纠正" {
		t.Fatalf("reopen unexpected: %+v", reopened)
	}
	status, raw, _ = env.jsonRequest(http.MethodGet, "/v1/study/memory/context", tokenAlice, nil)
	onCtx := decodeInto[memoryContextEnabled](t, raw)
	if !onCtx.Enabled || onCtx.Revision != 4 || onCtx.Memory.Major != "手动纠正" ||
		!strings.Contains(onCtx.Markdown, "手动纠正") {
		t.Fatalf("reopened context unexpected: %+v", onCtx)
	}
	status, raw, _ = env.jsonRequest(http.MethodPost, "/v1/study/memory/remember", tokenAlice, memoryPayload(4, "重新自动记忆", nil, nil))
	if status != http.StatusOK {
		t.Fatalf("remember after reopen status=%d body=%s", status, raw)
	}
	if final := env.memoryState(tokenAlice); final.Revision != 5 || !final.Enabled || final.Major != "重新自动记忆" {
		t.Fatalf("final memory unexpected: %+v", final)
	}

	// Toggling the same state still increments revision as documented.
	status, raw, _ = env.jsonRequest(http.MethodPut, "/v1/study/memory/enabled", tokenAlice, map[string]any{
		"enabled": true, "baseRevision": 5,
	})
	if status != http.StatusOK {
		t.Fatalf("same-state toggle status=%d body=%s", status, raw)
	}
	if sameState := decodeInto[MemoryDocument](t, raw); sameState.Revision != 6 || !sameState.Enabled {
		t.Fatalf("same-state toggle did not bump revision: %+v", sameState)
	}
}

func TestMemoryStrictRejectionUnknownAndInvalid(t *testing.T) {
	env := newTestEnv(t)
	aliceDir := userDirForKey(t, env, issuerPlatform, "101")
	jsonPath := filepath.Join(aliceDir, "memory.json")
	mdPath := filepath.Join(aliceDir, "memory.md")

	// provider/apiKey on an otherwise valid first write must be rejected before disk.
	badFirst := memoryPayload(0, "不应入盘", nil, nil)
	badFirst["provider"] = "openai"
	badFirst["apiKey"] = "sk-secret-never-store"
	status, raw, _ := env.jsonRequest(http.MethodPut, "/v1/study/memory", tokenAlice, badFirst)
	expectError(t, status, raw, http.StatusBadRequest, codeInvalidInput)
	if _, err := os.Stat(jsonPath); !os.IsNotExist(err) {
		t.Fatalf("rejected first PUT created memory.json: %v", err)
	}
	if _, err := os.Stat(mdPath); !os.IsNotExist(err) {
		t.Fatalf("rejected first PUT created memory.md: %v", err)
	}
	if strings.Contains(string(raw), "sk-secret-never-store") || strings.Contains(string(raw), "未入盘") {
		t.Fatalf("invalid response echoed input: %s", raw)
	}

	// Establish current revision 1.
	status, raw, _ = env.jsonRequest(http.MethodPut, "/v1/study/memory", tokenAlice, memoryPayload(0, "有效专业", nil, nil))
	if status != http.StatusOK {
		t.Fatalf("seed PUT status=%d body=%s", status, raw)
	}
	beforeJSON, _ := os.ReadFile(jsonPath)
	beforeMD, _ := os.ReadFile(mdPath)
	assertUnchanged := func(t *testing.T) {
		t.Helper()
		afterJSON, _ := os.ReadFile(jsonPath)
		afterMD, _ := os.ReadFile(mdPath)
		if string(afterJSON) != string(beforeJSON) || string(afterMD) != string(beforeMD) {
			t.Fatalf("rejected request modified memory files")
		}
		doc := env.memoryState(tokenAlice)
		if doc.Revision != 1 || doc.Major != "有效专业" {
			t.Fatalf("rejected request changed state: %+v", doc)
		}
	}

	unknownCases := []struct {
		name string
		path string
		body any
	}{
		{"put provider", "/v1/study/memory", func() map[string]any {
			p := memoryPayload(1, "x", nil, nil)
			p["provider"] = "openai"
			p["apiKey"] = "sk-secret"
			return p
		}()},
		{"put revision", "/v1/study/memory", func() map[string]any {
			p := memoryPayload(1, "x", nil, nil)
			p["revision"] = 9
			return p
		}()},
		{"put enabled", "/v1/study/memory", func() map[string]any {
			p := memoryPayload(1, "x", nil, nil)
			p["enabled"] = false
			return p
		}()},
		{"put updatedAt", "/v1/study/memory", func() map[string]any {
			p := memoryPayload(1, "x", nil, nil)
			p["updatedAt"] = "2026-01-01T00:00:00Z"
			return p
		}()},
		{"remember apiKey", "/v1/study/memory/remember", func() map[string]any {
			p := memoryPayload(1, "x", nil, nil)
			p["apiKey"] = "sk-secret"
			return p
		}()},
		{"enabled provider", "/v1/study/memory/enabled", map[string]any{
			"enabled": false, "baseRevision": 1, "provider": "openai",
		}},
		{"enabled apiKey", "/v1/study/memory/enabled", map[string]any{
			"enabled": false, "baseRevision": 1, "apiKey": "sk-secret",
		}},
		{"missing baseRevision", "/v1/study/memory", map[string]any{
			"major": "x", "grade": nil, "courses": []any{}, "preferences": []any{},
		}},
		{"null baseRevision", "/v1/study/memory", map[string]any{
			"baseRevision": nil, "major": "x",
		}},
		{"negative baseRevision", "/v1/study/memory", memoryPayload(-1, "x", nil, nil)},
		{"float baseRevision", "/v1/study/memory", `{"baseRevision":1.5,"major":"x","courses":[],"preferences":[]}`},
		{"string baseRevision", "/v1/study/memory", `{"baseRevision":"1","major":"x","courses":[],"preferences":[]}`},
		{"nested course unknown", "/v1/study/memory", func() map[string]any {
			p := memoryPayload(1, "x", []Course{{ID: "c1", Name: "n", Term: "t", Status: "active"}}, nil)
			p["courses"] = []any{map[string]any{
				"id": "c1", "name": "n", "term": "t", "status": "active",
				"provider": "openai",
			}}
			return p
		}()},
		{"nested attempt apiKey", "/v1/study/memory", func() map[string]any {
			p := memoryPayload(1, "x", nil, nil)
			p["courses"] = []any{map[string]any{
				"id": "c1", "name": "n", "term": "t", "status": "active",
				"attempts": []any{map[string]any{
					"id": "a1", "kind": "regular", "status": "planned", "apiKey": "sk-secret",
				}},
			}}
			return p
		}()},
		{"nested pref model", "/v1/study/memory", func() map[string]any {
			p := memoryPayload(1, "x", nil, nil)
			p["preferences"] = []any{map[string]any{
				"id": "p1", "topic": "t", "value": "v", "model": "gpt",
			}}
			return p
		}()},
		{"enabled missing field", "/v1/study/memory/enabled", map[string]any{"baseRevision": 1}},
	}
	for _, tc := range unknownCases {
		t.Run(tc.name, func(t *testing.T) {
			status, raw, _ := env.jsonRequest(mustMethod(tc.path), tc.path, tokenAlice, tc.body)
			expectError(t, status, raw, http.StatusBadRequest, codeInvalidInput)
			assertUnchanged(t)
		})
	}

	courses, prefs := sampleCourseAndPrefs()
	invalidCases := []struct {
		name string
		body any
	}{
		{"course status", func() any {
			p := memoryPayload(1, "x", courses, prefs)
			p["courses"] = []Course{{ID: "c1", Name: "n", Term: "t", Status: "passed"}}
			return p
		}()},
		{"attempt kind", func() any {
			p := memoryPayload(1, "x", nil, nil)
			p["courses"] = []Course{{ID: "c1", Name: "n", Term: "t", Status: "active", Attempts: []Attempt{{ID: "a1", Kind: "makeup", Status: "planned"}}}}
			return p
		}()},
		{"attempt status", func() any {
			p := memoryPayload(1, "x", nil, nil)
			p["courses"] = []Course{{ID: "c1", Name: "n", Term: "t", Status: "active", Attempts: []Attempt{{ID: "a1", Kind: "regular", Status: "failed"}}}}
			return p
		}()},
		{"course examAt no timezone", func() any {
			p := memoryPayload(1, "x", nil, nil)
			p["courses"] = []Course{{ID: "c1", Name: "n", Term: "t", Status: "active", ExamAt: "2027-01-10 09:00:00"}}
			return p
		}()},
		{"course examAt date only", func() any {
			p := memoryPayload(1, "x", nil, nil)
			p["courses"] = []Course{{ID: "c1", Name: "n", Term: "t", Status: "active", ExamAt: "2027-01-10"}}
			return p
		}()},
		{"attempt examAt no timezone", func() any {
			p := memoryPayload(1, "x", nil, nil)
			p["courses"] = []Course{{ID: "c1", Name: "n", Term: "t", Status: "active",
				Attempts: []Attempt{{ID: "a1", Kind: "regular", Status: "planned", ExamAt: "2027-01-10T09:00:00"}}}}
			return p
		}()},
		{"major too long", memoryPayload(1, strings.Repeat("专", 70), nil, nil)},
		{"course name too long", func() any {
			p := memoryPayload(1, "x", nil, nil)
			p["courses"] = []Course{{ID: "c1", Name: strings.Repeat("名", 70), Term: "t", Status: "active"}}
			return p
		}()},
		{"course id unsafe", func() any {
			p := memoryPayload(1, "x", nil, nil)
			p["courses"] = []Course{{ID: "../escape", Name: "n", Term: "t", Status: "active"}}
			return p
		}()},
		{"duplicate course ids", func() any {
			p := memoryPayload(1, "x", nil, nil)
			p["courses"] = []Course{
				{ID: "c1", Name: "n", Term: "t", Status: "active"},
				{ID: "c1", Name: "n2", Term: "t", Status: "done"},
			}
			return p
		}()},
		{"duplicate attempt ids", func() any {
			p := memoryPayload(1, "x", nil, nil)
			p["courses"] = []Course{{ID: "c1", Name: "n", Term: "t", Status: "active", Attempts: []Attempt{
				{ID: "a1", Kind: "regular", Status: "planned"},
				{ID: "a1", Kind: "retake", Status: "planned"},
			}}}
			return p
		}()},
		{"too many courses", func() any {
			p := memoryPayload(1, "x", nil, nil)
			list := make([]Course, 0, maxCourses+1)
			for i := 0; i <= maxCourses; i++ {
				list = append(list, Course{ID: "c" + string(rune('a'+i%26)) + strings.Repeat("x", i), Name: "n", Term: "t", Status: "active"})
			}
			p["courses"] = list
			return p
		}()},
		{"too many attempts", func() any {
			p := memoryPayload(1, "x", nil, nil)
			attempts := make([]Attempt, 0, maxAttemptsPerCourse+1)
			for i := 0; i <= maxAttemptsPerCourse; i++ {
				attempts = append(attempts, Attempt{ID: "a" + strings.Repeat("x", i), Kind: "regular", Status: "planned"})
			}
			p["courses"] = []Course{{ID: "c1", Name: "n", Term: "t", Status: "active", Attempts: attempts}}
			return p
		}()},
		{"grade missing asOfTerm", func() any {
			p := memoryPayload(1, "x", nil, nil)
			p["grade"] = map[string]any{"value": "大二"}
			return p
		}()},
		{"empty pref topic", func() any {
			p := memoryPayload(1, "x", nil, nil)
			p["preferences"] = []Preference{{ID: "p1", Topic: "", Value: "v"}}
			return p
		}()},
		{"duplicate pref ids", func() any {
			p := memoryPayload(1, "x", nil, nil)
			p["preferences"] = []Preference{
				{ID: "p1", Topic: "t", Value: "v"},
				{ID: "p1", Topic: "t2", Value: "v2"},
			}
			return p
		}()},
		{"courses wrong type", "/v1/study/memory"},
	}
	// Fix the wrong-type case into a raw JSON string.
	invalidCases[len(invalidCases)-1].body = `{"baseRevision":1,"major":"x","grade":null,"courses":{},"preferences":[]}`
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			status, raw, _ := env.jsonRequest(http.MethodPut, "/v1/study/memory", tokenAlice, tc.body)
			expectError(t, status, raw, http.StatusBadRequest, codeInvalidInput)
			assertUnchanged(t)
		})
	}

	// Remember validation also rejects invalid content without disk writes.
	status, raw, _ = env.jsonRequest(http.MethodPost, "/v1/study/memory/remember", tokenAlice,
		memoryPayload(1, "x", []Course{{ID: "c1", Name: "n", Term: "t", Status: "bogus"}}, nil))
	expectError(t, status, raw, http.StatusBadRequest, codeInvalidInput)
	assertUnchanged(t)

	// Secret/unknown inputs never reach any file under the user directory.
	_ = filepath.Walk(aliceDir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		data, _ := os.ReadFile(path)
		for _, banned := range []string{"sk-secret", "provider", "apiKey"} {
			if strings.Contains(string(data), banned) {
				t.Fatalf("file %s contains rejected field/value %q", filepath.Base(path), banned)
			}
		}
		return nil
	})
}

func mustMethod(path string) string {
	if strings.HasSuffix(path, "/enabled") {
		return http.MethodPut
	}
	if strings.HasSuffix(path, "/remember") {
		return http.MethodPost
	}
	return http.MethodPut
}
