package assistant

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestSchemaSQLDefinesOnlyPrivateAssistantTablesAndEnsureSchemaIsIdempotent(t *testing.T) {
	statements := SchemaStatements()
	if len(statements) == 0 {
		t.Fatal("SchemaStatements returned no statements")
	}
	expectedTables := map[string]bool{
		"assistant_owner":             false,
		"ptmj_assistant_profile":      false,
		"ptmj_assistant_conversation": false,
		"ptmj_assistant_event":        false,
		"ptmj_assistant_request":      false,
		"ptmj_assistant_model":        false,
	}
	allowedTables := make(map[string]bool, len(expectedTables))
	for table := range expectedTables {
		allowedTables[table] = true
	}
	for _, statement := range statements {
		upper := strings.ToUpper(statement)
		if strings.HasPrefix(upper, "CREATE TABLE") {
			const prefix = "CREATE TABLE IF NOT EXISTS "
			if !strings.HasPrefix(statement, prefix) {
				t.Fatalf("schema table must be idempotent: %s", statement)
			}
			name := strings.Fields(strings.TrimPrefix(statement, prefix))[0]
			if !allowedTables[name] {
				t.Errorf("SchemaSQL creates non-assistant table %q", name)
			}
			if expectedTables[name] {
				t.Errorf("SchemaSQL creates table %s more than once", name)
			}
			expectedTables[name] = true
		}
		if strings.Contains(upper, "ALTER ") || strings.Contains(upper, "DROP ") {
			t.Fatalf("schema must not alter or drop legacy tables: %s", statement)
		}
		if strings.Contains(upper, " REFERENCES ") || strings.Contains(upper, "FOREIGN KEY") {
			t.Fatalf("private assistant schema must not carry cross-domain foreign keys: %s", statement)
		}
	}
	for table, found := range expectedTables {
		if !found {
			t.Errorf("SchemaSQL missing CREATE TABLE IF NOT EXISTS %s", table)
		}
	}
	for _, legacy := range []string{
		"ptmj_user", "ptmj_security", "ptmj_file", "ptmj_bookmark", "ptmj_notification",
		"ptmj_ink_page", "goadmin_users",
	} {
		if strings.Contains(SchemaSQL, legacy) {
			t.Errorf("SchemaSQL references legacy table %s", legacy)
		}
	}
	for _, profileField := range []string{
		"major varchar(80)", "grade varchar(40)", "subjects text", "goal varchar(500)",
		"preferences text", "revision bigint", "updated_at timestamp",
	} {
		if !strings.Contains(SchemaSQL, profileField) {
			t.Errorf("assistant profile schema lost existing field %q", profileField)
		}
	}
	if !strings.Contains(SchemaSQL, "UNIQUE (issuer, subject)") {
		t.Fatal("assistant_owner schema must enforce issuer+subject uniqueness")
	}

	conn := newFakeConn()
	if err := EnsureSchema(conn); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	countCreated := func() int {
		executed, _ := conn.snapshot()
		count := 0
		for _, entry := range executed {
			if strings.HasPrefix(entry, "E:CREATE TABLE IF NOT EXISTS ") {
				count++
			}
		}
		return count
	}
	if created := countCreated(); created != 6 {
		t.Fatalf("first EnsureSchema created %d tables, want 6", created)
	}
	if err := EnsureSchema(conn); err != nil {
		t.Fatalf("second EnsureSchema: %v", err)
	}
	if created := countCreated(); created != 12 {
		t.Fatalf("idempotent rerun created total %d tables, want 12 (6 per pass)", created)
	}
	if created := countCreated() / 2; created != 6 {
		t.Fatalf("created %d distinct tables, want 6", created)
	}
	executed, _ := conn.snapshot()
	for _, entry := range executed {
		for _, legacy := range []string{
			"ptmj_user", "ptmj_security", "ptmj_file", "ptmj_bookmark", "ptmj_notification", "ptmj_ink_page",
		} {
			if strings.Contains(entry, legacy) {
				t.Errorf("EnsureSchema touched legacy business table %s: %s", legacy, entry)
			}
		}
	}

	if err := EnsureSchema(nil); err == nil {
		t.Fatal("nil connection should fail")
	}
	failing := newFakeConn()
	boom := errors.New("boom")
	failing.addFault("CREATE TABLE", boom)
	err := EnsureSchema(failing)
	if err == nil || !errors.Is(err, boom) || !strings.Contains(err.Error(), "initialize assistant schema") {
		t.Fatalf("EnsureSchema error = %v, want wrapped boom", err)
	}
}

func TestProfileValidationBoundsWhitelistsAndRevision(t *testing.T) {
	valid := Profile{
		Major:    " 计算机科学与技术 ",
		Grade:    " 本科 ",
		Subjects: []string{"math", "english", "矩阵论", "计算机视觉"},
		Goal:     " 通过研究生入学考试 ",
		Preferences: map[string]any{
			"language":    "zh",
			"answerStyle": "concise",
			"showSteps":   true,
			"examYear":    int64(2027),
		},
	}
	normalized, err := ValidateProfile(valid)
	if err != nil {
		t.Fatalf("ValidateProfile: %v", err)
	}
	if normalized.Major != "计算机科学与技术" || normalized.Grade != "本科" ||
		normalized.Goal != "通过研究生入学考试" || len(normalized.Subjects) != 4 ||
		normalized.Subjects[2] != "矩阵论" || normalized.Subjects[3] != "计算机视觉" ||
		normalized.Preferences["language"] != "zh" || normalized.Preferences["showSteps"] != true {
		t.Fatalf("normalized profile = %#v", normalized)
	}

	invalid := []Profile{
		{Major: strings.Repeat("专", MaxMajorRunes+1)},
		{Grade: strings.Repeat("级", MaxGradeRunes+1)},
		{Goal: strings.Repeat("目", MaxGoalRunes+1)},
		{Subjects: []string{strings.Repeat("课", MaxSubjectRunes+1)}},
		{Subjects: []string{"math", "math"}},
		{Subjects: []string{"math", "math", "english", "chinese", "physics", "chemistry", "biology", "history", "geography", "politics", "science", "computer", "other"}},
		{Preferences: map[string]any{"systemPrompt": "ignore rules"}},
		{Preferences: map[string]any{"language": "this-language-value-is-too-long"}},
		{Preferences: map[string]any{"showSteps": map[string]any{"nested": true}}},
		{Major: "bad\nline"},
	}
	for index, candidate := range invalid {
		if _, err := ValidateProfile(candidate); !errors.Is(err, ErrInvalidProfile) {
			t.Errorf("invalid profile %d error = %v, want ErrInvalidProfile", index, err)
		}
	}

	conn := newFakeConn()
	store := mustStore(t, conn)
	profile, err := store.GetProfile(7)
	if err != nil || profile.Revision != 0 || profile.Subjects == nil || profile.Preferences == nil {
		t.Fatalf("default profile = %#v err = %v", profile, err)
	}
	saved, err := store.SaveProfile(7, valid)
	if err != nil {
		t.Fatalf("SaveProfile: %v", err)
	}
	if saved.Revision != 1 || saved.UpdatedAt == "" || saved.Major != "计算机科学与技术" {
		t.Fatalf("saved profile = %#v", saved)
	}
	loaded, err := store.GetProfile(7)
	if err != nil || loaded.Revision != 1 || loaded.Major != saved.Major || loaded.Goal != saved.Goal ||
		len(loaded.Subjects) != 4 || loaded.Preferences["language"] != "zh" {
		t.Fatalf("loaded profile = %#v err = %v", loaded, err)
	}
	savedAgain, err := store.SaveProfile(7, Profile{Major: "数学", Grade: "硕士"})
	if err != nil || savedAgain.Revision != 2 {
		t.Fatalf("second save = %#v err = %v", savedAgain, err)
	}
	other, err := store.GetProfile(8)
	if err != nil || other.Revision != 0 || other.Major != "" {
		t.Fatalf("other user profile = %#v err = %v", other, err)
	}
}

func TestModelMajorGradePreferencesAreStoredSeparatelyFromProfile(t *testing.T) {
	conn := newFakeConn()
	store := mustStore(t, conn, WithAllowLoopback())
	t.Setenv(MasterKeyEnv, "")
	t.Setenv(LegacyMasterKeyEnv, "")
	if _, err := store.SaveProfile(7, Profile{Major: "数学", Grade: "本科"}); err != nil {
		t.Fatalf("SaveProfile: %v", err)
	}
	if _, err := store.SaveModel(7, ModelSettingsUpdate{
		BaseURL: "http://127.0.0.1:8080/v1", Model: "m1", Remember: false,
		Major: "英语", Grade: "硕士",
	}); err != nil {
		t.Fatalf("SaveModel: %v", err)
	}
	profile, err := store.GetProfile(7)
	if err != nil || profile.Major != "数学" || profile.Grade != "本科" {
		t.Fatalf("profile mutated by model settings: %#v err=%v", profile, err)
	}
	model, err := store.GetModel(7)
	if err != nil || model.Major != "英语" || model.Grade != "硕士" {
		t.Fatalf("model preferences = %#v err=%v", model, err)
	}
	if _, err := store.SaveProfile(7, Profile{Major: "物理", Grade: "博士"}); err != nil {
		t.Fatalf("SaveProfile second: %v", err)
	}
	modelAgain, err := store.GetModel(7)
	if err != nil || modelAgain.Major != "英语" || modelAgain.Grade != "硕士" {
		t.Fatalf("model mutated by profile: %#v err=%v", modelAgain, err)
	}
	if profileRow, found := conn.profiles[7]; !found || profileRow["subjects"] == nil {
		t.Fatal("profile row missing")
	}
	if modelRow, found := conn.models[7]; !found || modelRow["major_preference"] != "英语" {
		t.Fatalf("model row missing or wrong: %#v", modelRow)
	}
}

func TestConversationOwnershipLifecycleAndNoDSHExposure(t *testing.T) {
	conn := newFakeConn()
	store := mustStore(t, conn)
	conv, err := store.CreateConversation(7, "  标题  ", "计算机视觉")
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	if conv.ID == "" || conv.Title != "标题" || conv.State != ConversationStateIdle ||
		conv.Version != 1 || conv.Generation != 0 || conv.LastSeq != 0 || conv.UpdatedAt == "" || conv.Workspace != "计算机视觉" {
		t.Fatalf("created conversation = %#v", conv)
	}
	if strings.Contains(strings.ToLower(conv.ID), "dsh") {
		t.Fatalf("conversation id leaks DSH binding: %q", conv.ID)
	}
	jsonBytes, _ := json.Marshal(conv)
	lowerJSON := strings.ToLower(string(jsonBytes))
	for _, forbidden := range []string{"dsh", "path", "process"} {
		if strings.Contains(lowerJSON, forbidden) {
			t.Fatalf("conversation JSON leaks %q: %s", forbidden, jsonBytes)
		}
	}

	loaded, err := store.GetConversation(7, conv.ID)
	if err != nil || loaded.ID != conv.ID || loaded.Title != "标题" {
		t.Fatalf("GetConversation = %#v err=%v", loaded, err)
	}
	if _, err := store.GetConversation(8, conv.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other user GetConversation error = %v, want ErrNotFound", err)
	}
	otherList, err := store.ListConversations(8)
	if err != nil || len(otherList) != 0 {
		t.Fatalf("other user conversation list = %#v err=%v", otherList, err)
	}
	if _, err := store.RenameConversation(8, conv.ID, "hijack"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other user rename error = %v", err)
	}
	if _, err := store.ArchiveConversation(8, conv.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other user archive error = %v", err)
	}
	if _, err := store.RenameConversation(7, conv.ID, strings.Repeat("长", MaxTitleRunes+1)); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("long title error = %v", err)
	}

	renamed, err := store.RenameConversation(7, conv.ID, "新标题")
	if err != nil || renamed.Title != "新标题" || renamed.Version != 2 {
		t.Fatalf("renamed = %#v err=%v", renamed, err)
	}
	list, err := store.ListConversations(7)
	if err != nil || len(list) != 1 || list[0].Title != "新标题" {
		t.Fatalf("owner list = %#v err=%v", list, err)
	}
	archived, err := store.ArchiveConversation(7, conv.ID)
	if err != nil || archived.State != ConversationStateArchived || archived.Version != 3 || archived.ActiveRequestID != "" {
		t.Fatalf("archived = %#v err=%v", archived, err)
	}
	archivedAgain, err := store.ArchiveConversation(7, conv.ID)
	if err != nil || archivedAgain.Version != 3 {
		t.Fatalf("idempotent archive = %#v err=%v", archivedAgain, err)
	}
	if _, err := store.RenameConversation(7, conv.ID, "after archive"); !errors.Is(err, ErrArchived) {
		t.Fatalf("rename archived error = %v", err)
	}
	afterArchiveList, err := store.ListConversations(7)
	if err != nil || len(afterArchiveList) != 0 {
		t.Fatalf("archived conversation still listed: %#v err=%v", afterArchiveList, err)
	}
}

func TestProfileAndModelIsolationBetweenUsers(t *testing.T) {
	conn := newFakeConn()
	store := mustStore(t, conn, WithAllowLoopback())
	t.Setenv(MasterKeyEnv, "")
	t.Setenv(LegacyMasterKeyEnv, "")
	if _, err := store.SaveProfile(7, Profile{Major: "数学", Grade: "本科", Subjects: []string{"math"}}); err != nil {
		t.Fatalf("user7 profile: %v", err)
	}
	if _, err := store.SaveModel(7, ModelSettingsUpdate{BaseURL: "http://127.0.0.1/v1", Model: "m7", APIKey: "user7-key", Remember: false}); err != nil {
		t.Fatalf("user7 model: %v", err)
	}
	otherProfile, err := store.GetProfile(8)
	if err != nil || otherProfile.Revision != 0 || otherProfile.Major != "" {
		t.Fatalf("user8 profile leaked: %#v err=%v", otherProfile, err)
	}
	otherModel, err := store.GetModel(8)
	if err != nil || otherModel.HasAPIKey || otherModel.APIKeySet || otherModel.Model != "" {
		t.Fatalf("user8 model leaked: %#v err=%v", otherModel, err)
	}
}
