package assistant

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestValidateModelBaseURLHTTPSUserinfoPrivateAndLoopback(t *testing.T) {
	valid := map[string]string{
		"https://api.example.com/v1/":    "https://api.example.com/v1",
		"https://API.Example.com:443/v1": "https://api.example.com:443/v1",
	}
	for raw, expected := range valid {
		normalized, err := ValidateModelBaseURL(raw, false)
		if err != nil || normalized != expected {
			t.Errorf("ValidateModelBaseURL(%q) = %q, %v; want %q", raw, normalized, err, expected)
		}
	}
	invalidProduction := []string{
		"http://api.example.com/v1",
		"https://user:pass@api.example.com/v1",
		"https://user@api.example.com/v1",
		"https://127.0.0.1/v1",
		"https://localhost/v1",
		"https://[::1]/v1",
		"https://10.0.0.5/v1",
		"https://172.16.0.1/v1",
		"https://192.168.1.10/v1",
		"https://169.254.169.254/latest",
		"https://0.0.0.0/v1",
		"https://service.local/v1",
		"https://service.internal/v1",
		"https://api.example.com/v1?x=1",
		"https://api.example.com/v1#frag",
		"ftp://api.example.com/v1",
		"not-a-url",
		"/relative",
	}
	for _, raw := range invalidProduction {
		if _, err := ValidateModelBaseURL(raw, false); !errors.Is(err, ErrInvalidModelURL) {
			t.Errorf("ValidateModelBaseURL(%q, false) error = %v, want ErrInvalidModelURL", raw, err)
		}
	}

	loopbackAllowed := map[string]string{
		"http://127.0.0.1:8080/v1": "http://127.0.0.1:8080/v1",
		"http://localhost:11434":   "http://localhost:11434",
		"https://[::1]:8443/v1":    "https://[::1]:8443/v1",
	}
	for raw, expected := range loopbackAllowed {
		normalized, err := ValidateModelBaseURL(raw, true)
		if err != nil || normalized != expected {
			t.Errorf("ValidateModelBaseURL(%q, true) = %q, %v; want %q", raw, normalized, err, expected)
		}
	}
	invalidEvenWithLoopback := []string{
		"https://10.0.0.1/v1",
		"https://169.254.169.254/v1",
		"https://user:pass@127.0.0.1/v1",
		"ftp://127.0.0.1/v1",
		"http://api.example.com/v1",
	}
	for _, raw := range invalidEvenWithLoopback {
		if _, err := ValidateModelBaseURL(raw, true); !errors.Is(err, ErrInvalidModelURL) {
			t.Errorf("ValidateModelBaseURL(%q, true) error = %v, want ErrInvalidModelURL", raw, err)
		}
	}

	conn := newFakeConn()
	productionStore := mustStore(t, conn)
	_, err := productionStore.SaveModel(7, ModelSettingsUpdate{BaseURL: "http://127.0.0.1/v1", Model: "m"})
	if !errors.Is(err, ErrInvalidModelURL) {
		t.Fatalf("production store accepted loopback: %v", err)
	}
	loopbackStore := mustStore(t, conn, WithAllowLoopback())
	if _, err := loopbackStore.SaveModel(7, ModelSettingsUpdate{BaseURL: "http://127.0.0.1/v1", Model: "m"}); err != nil {
		t.Fatalf("explicit loopback store rejected loopback: %v", err)
	}
}

func TestModelSettingsPersistEncryptedKeyAndNeverExposePlaintext(t *testing.T) {
	conn := newFakeConn()
	store := mustStore(t, conn)
	masterHex := strings.Repeat("ab", 32)
	t.Setenv(MasterKeyEnv, masterHex)
	t.Setenv(LegacyMasterKeyEnv, "")
	secret := "sk-test-ONLY-IN-MEMORY-9876543210"

	settings, err := store.SaveModel(7, ModelSettingsUpdate{
		BaseURL:  "https://api.example.com/v1/",
		Model:    "model-a",
		APIKey:   secret,
		Remember: true,
		Major:    "数学",
		Grade:    "本科",
	})
	if err != nil {
		t.Fatalf("SaveModel remember=true: %v", err)
	}
	if !settings.HasAPIKey || !settings.APIKeySet || !settings.Remember ||
		settings.BaseURL != "https://api.example.com/v1" || settings.Model != "model-a" ||
		settings.Major != "数学" || settings.Grade != "本科" || settings.UpdatedAt == "" {
		t.Fatalf("saved model settings = %#v", settings)
	}
	rawSettings, err := json.Marshal(settings)
	if err != nil {
		t.Fatalf("marshal settings: %v", err)
	}
	if strings.Contains(string(rawSettings), secret) || strings.Contains(string(rawSettings), masterHex) {
		t.Fatalf("public model JSON leaked credential: %s", rawSettings)
	}
	var decoded map[string]any
	if err := json.Unmarshal(rawSettings, &decoded); err != nil {
		t.Fatalf("unmarshal public model JSON: %v", err)
	}
	for _, forbiddenKey := range []string{"apiKey", "api_key", "ciphertext", "nonce", "masterKey"} {
		if _, exists := decoded[forbiddenKey]; exists {
			t.Fatalf("public model JSON has forbidden key %q: %s", forbiddenKey, rawSettings)
		}
	}
	if decoded["hasApiKey"] != true || decoded["apiKeySet"] != true {
		t.Fatalf("public model presence flags = %#v", decoded)
	}

	conn.mu.Lock()
	row := rowCopy(conn.models[7])
	conn.mu.Unlock()
	ciphertext, _ := row["api_key_ciphertext"].(string)
	nonce, _ := row["api_key_nonce"].(string)
	if ciphertext == "" || nonce == "" {
		t.Fatalf("remembered key did not persist ciphertext and nonce: %#v", row)
	}
	if ciphertext == secret || nonce == secret || strings.Contains(ciphertext, secret) ||
		ciphertext == masterHex || nonce == masterHex {
		t.Fatalf("database record stored raw key material: %#v", row)
	}
	if row["remember"] != true {
		t.Fatalf("remember flag not stored: %#v", row)
	}
	executed, _ := conn.snapshot()
	for _, statement := range executed {
		if strings.Contains(statement, secret) || strings.Contains(statement, masterHex) {
			t.Fatalf("credential leaked into SQL statement: %s", statement)
		}
	}
	for _, value := range conn.allArgumentText() {
		if strings.Contains(value, secret) || strings.Contains(value, masterHex) {
			t.Fatalf("credential leaked into SQL argument: %s", value)
		}
	}

	firstResolved, err := store.resolveAPIKey(7)
	if err != nil || string(firstResolved) != secret {
		t.Fatalf("resolveAPIKey = %q err=%v", firstResolved, err)
	}
	wipeBytes(firstResolved)

	// Re-saving with the same key must use a fresh nonce/ciphertext.
	if _, err := store.SaveModel(7, ModelSettingsUpdate{
		BaseURL: "https://api.example.com/v1", Model: "model-a", APIKey: secret, Remember: true,
		Major: "数学", Grade: "本科",
	}); err != nil {
		t.Fatalf("SaveModel second encryption: %v", err)
	}
	conn.mu.Lock()
	secondRow := rowCopy(conn.models[7])
	conn.mu.Unlock()
	if secondRow["api_key_nonce"] == nonce || secondRow["api_key_ciphertext"] == ciphertext {
		t.Fatal("re-encryption reused nonce or ciphertext")
	}
	secondCiphertext, _ := secondRow["api_key_ciphertext"].(string)
	secondNonce, _ := secondRow["api_key_nonce"].(string)

	// Empty APIKey preserves stored key material; repeated reads stay redacted.
	if _, err := store.SaveModel(7, ModelSettingsUpdate{
		BaseURL: "https://api.example.com/v2", Model: "model-b", APIKey: "", Remember: true,
		Major: "数学", Grade: "本科",
	}); err != nil {
		t.Fatalf("SaveModel preserve key: %v", err)
	}
	conn.mu.Lock()
	preserved := rowCopy(conn.models[7])
	conn.mu.Unlock()
	if preserved["api_key_ciphertext"] != secondCiphertext || preserved["api_key_nonce"] != secondNonce {
		t.Fatal("empty APIKey overwrote preserved ciphertext/nonce")
	}
	for repeat := 0; repeat < 3; repeat++ {
		model, err := store.GetModel(7)
		if err != nil || !model.HasAPIKey || !model.APIKeySet || !model.Remember ||
			model.BaseURL != "https://api.example.com/v2" || model.Model != "model-b" {
			t.Fatalf("repeat GetModel %d = %#v err=%v", repeat, model, err)
		}
		serialized, _ := json.Marshal(model)
		for _, forbidden := range []string{secret, masterHex, secondCiphertext, secondNonce} {
			if strings.Contains(string(serialized), forbidden) {
				t.Fatalf("repeat GetModel leaked %q: %s", forbidden, serialized)
			}
		}
	}

	if _, err := store.SaveModel(7, ModelSettingsUpdate{
		BaseURL: "https://api.example.com/v2", Model: "model-b", ClearAPIKey: true, Remember: true,
	}); err != nil {
		t.Fatalf("SaveModel clear: %v", err)
	}
	cleared, err := store.GetModel(7)
	if err != nil || cleared.HasAPIKey || cleared.APIKeySet {
		t.Fatalf("cleared model = %#v err=%v", cleared, err)
	}
	conn.mu.Lock()
	clearedRow := rowCopy(conn.models[7])
	conn.mu.Unlock()
	if clearedRow["api_key_ciphertext"] != nil || clearedRow["api_key_nonce"] != nil {
		t.Fatalf("clearApiKey left persisted key material: %#v", clearedRow)
	}
	if resolved, err := store.resolveAPIKey(7); err != nil || len(resolved) != 0 {
		t.Fatalf("resolve after clear = %q err=%v", resolved, err)
	}
}

func TestRememberFalseKeyStaysInProtectedMemoryOnly(t *testing.T) {
	conn := newFakeConn()
	store := mustStore(t, conn)
	t.Setenv(MasterKeyEnv, "")
	t.Setenv(LegacyMasterKeyEnv, "")
	secret := "sk-nonpersistent-secret-123"
	settings, err := store.SaveModel(7, ModelSettingsUpdate{
		BaseURL: "https://api.example.com/v1", Model: "m", APIKey: secret, Remember: false,
	})
	if err != nil {
		t.Fatalf("SaveModel remember=false: %v", err)
	}
	if !settings.HasAPIKey || !settings.APIKeySet || settings.Remember {
		t.Fatalf("non-persistent settings = %#v", settings)
	}
	conn.mu.Lock()
	row := rowCopy(conn.models[7])
	conn.mu.Unlock()
	if row["api_key_ciphertext"] != nil || row["api_key_nonce"] != nil {
		t.Fatalf("remember=false persisted key material: %#v", row)
	}
	for _, value := range conn.allArgumentText() {
		if strings.Contains(value, secret) {
			t.Fatalf("remember=false passed key to SQL: %s", value)
		}
	}
	for repeat := 0; repeat < 2; repeat++ {
		model, err := store.GetModel(7)
		if err != nil || !model.HasAPIKey || model.Remember {
			t.Fatalf("remember=false GetModel %d = %#v err=%v", repeat, model, err)
		}
		serialized, _ := json.Marshal(model)
		if strings.Contains(string(serialized), secret) {
			t.Fatalf("remember=false GET leaked key: %s", serialized)
		}
	}
	resolved, err := store.resolveAPIKey(7)
	if err != nil || string(resolved) != secret {
		t.Fatalf("resolve memory key = %q err=%v", resolved, err)
	}
	wipeBytes(resolved)

	if _, err := store.SaveModel(7, ModelSettingsUpdate{
		BaseURL: "https://api.example.com/v2", Model: "m2", APIKey: "", Remember: false,
	}); err != nil {
		t.Fatalf("SaveModel preserve memory key: %v", err)
	}
	preserved, err := store.resolveAPIKey(7)
	if err != nil || string(preserved) != secret {
		t.Fatalf("memory key lost on empty APIKey update: %q err=%v", preserved, err)
	}
	wipeBytes(preserved)

	// Switching remember=true migrates the memory key to encrypted storage.
	t.Setenv(MasterKeyEnv, strings.Repeat("cd", 32))
	if _, err := store.SaveModel(7, ModelSettingsUpdate{
		BaseURL: "https://api.example.com/v2", Model: "m2", APIKey: "", Remember: true,
	}); err != nil {
		t.Fatalf("switch remember true: %v", err)
	}
	conn.mu.Lock()
	persisted := rowCopy(conn.models[7])
	conn.mu.Unlock()
	if persisted["api_key_ciphertext"] == nil || persisted["api_key_nonce"] == nil {
		t.Fatalf("switch remember true did not persist: %#v", persisted)
	}
	if len(store.memoryKeys[7]) != 0 {
		t.Fatal("remember=true left key in memory after persisting")
	}
	afterPersist, err := store.resolveAPIKey(7)
	if err != nil || string(afterPersist) != secret {
		t.Fatalf("resolve persisted migrated key = %q err=%v", afterPersist, err)
	}
	wipeBytes(afterPersist)

	// Switching back removes persisted material and keeps only memory.
	if _, err := store.SaveModel(7, ModelSettingsUpdate{
		BaseURL: "https://api.example.com/v2", Model: "m2", APIKey: "", Remember: false,
	}); err != nil {
		t.Fatalf("switch remember false: %v", err)
	}
	conn.mu.Lock()
	cleared := rowCopy(conn.models[7])
	conn.mu.Unlock()
	if cleared["api_key_ciphertext"] != nil || cleared["api_key_nonce"] != nil {
		t.Fatalf("switch remember false left DB ciphertext: %#v", cleared)
	}
	afterMemory, err := store.resolveAPIKey(7)
	if err != nil || string(afterMemory) != secret {
		t.Fatalf("resolve memory key after switch = %q err=%v", afterMemory, err)
	}
	wipeBytes(afterMemory)

	if _, err := store.SaveModel(7, ModelSettingsUpdate{
		BaseURL: "https://api.example.com/v2", Model: "m2", ClearAPIKey: true, Remember: false,
	}); err != nil {
		t.Fatalf("clear memory key: %v", err)
	}
	if resolved, err := store.resolveAPIKey(7); err != nil || len(resolved) != 0 {
		t.Fatalf("clear memory key still resolves: %q err=%v", resolved, err)
	}
	if len(store.memoryKeys[7]) != 0 {
		t.Fatal("cleared memory key remains in map")
	}
}

func TestModelMasterKeyErrorsDoNotLeakSecrets(t *testing.T) {
	conn := newFakeConn()
	store := mustStore(t, conn)
	secret := "sk-master-error-secret-456"

	t.Setenv(MasterKeyEnv, "")
	t.Setenv(LegacyMasterKeyEnv, "")
	_, err := store.SaveModel(7, ModelSettingsUpdate{
		BaseURL: "https://api.example.com/v1", Model: "m", APIKey: secret, Remember: true,
	})
	if !errors.Is(err, ErrMasterKeyMissing) || strings.Contains(err.Error(), secret) {
		t.Fatalf("missing master key error = %v", err)
	}
	conn.mu.Lock()
	_, storedAfterMissing := conn.models[7]
	conn.mu.Unlock()
	if storedAfterMissing {
		t.Fatal("missing master key created a model row")
	}

	badMarker := "NOT-HEX-MARKER-UNIQUE-1234567890"
	t.Setenv(MasterKeyEnv, badMarker)
	_, err = store.SaveModel(7, ModelSettingsUpdate{
		BaseURL: "https://api.example.com/v1", Model: "m", APIKey: secret, Remember: true,
	})
	if !errors.Is(err, ErrMasterKeyInvalid) || strings.Contains(err.Error(), badMarker) || strings.Contains(err.Error(), secret) {
		t.Fatalf("invalid master key error = %v", err)
	}
	conn.mu.Lock()
	_, storedAfterInvalid := conn.models[7]
	conn.mu.Unlock()
	if storedAfterInvalid {
		t.Fatal("invalid master key created a model row")
	}

	keyA := strings.Repeat("11", 32)
	keyB := strings.Repeat("22", 32)
	t.Setenv(MasterKeyEnv, keyA)
	if _, err := store.SaveModel(7, ModelSettingsUpdate{
		BaseURL: "https://api.example.com/v1", Model: "m", APIKey: secret, Remember: true,
	}); err != nil {
		t.Fatalf("SaveModel with valid keyA: %v", err)
	}
	conn.mu.Lock()
	rowBeforeWrongKey := rowCopy(conn.models[7])
	conn.mu.Unlock()

	t.Setenv(MasterKeyEnv, keyB)
	wrongStore := mustStore(t, conn)
	if _, err := wrongStore.resolveAPIKey(7); !errors.Is(err, ErrMasterKeyMismatch) {
		t.Fatalf("wrong master key resolve error = %v", err)
	} else if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), keyA) || strings.Contains(err.Error(), keyB) {
		t.Fatalf("wrong master key error leaked material: %v", err)
	}
	if _, err := wrongStore.SaveModel(7, ModelSettingsUpdate{
		BaseURL: "https://api.example.com/v1", Model: "m", APIKey: "", Remember: false,
	}); !errors.Is(err, ErrMasterKeyMismatch) {
		t.Fatalf("wrong master key migration error = %v", err)
	}
	conn.mu.Lock()
	rowAfterWrongKey := rowCopy(conn.models[7])
	conn.mu.Unlock()
	if rowAfterWrongKey["api_key_ciphertext"] != rowBeforeWrongKey["api_key_ciphertext"] ||
		rowAfterWrongKey["api_key_nonce"] != rowBeforeWrongKey["api_key_nonce"] {
		t.Fatal("failed migration changed persisted key material")
	}
	if len(wrongStore.memoryKeys[7]) != 0 {
		t.Fatal("failed migration moved wrong key into memory")
	}
	for _, value := range conn.allArgumentText() {
		for _, forbidden := range []string{secret, keyA, keyB, badMarker} {
			if strings.Contains(value, forbidden) {
				t.Fatalf("credential leaked into SQL argument %q", forbidden)
			}
		}
	}
}

func TestModelSettingsValidationRejectsBadInputs(t *testing.T) {
	conn := newFakeConn()
	store := mustStore(t, conn, WithAllowLoopback())
	invalid := []ModelSettingsUpdate{
		{BaseURL: "https://api.example.com/v1", Model: ""},
		{BaseURL: "https://api.example.com/v1", Model: strings.Repeat("m", MaxModelNameRunes+1)},
		{BaseURL: "https://api.example.com/v1", Model: "m", Major: strings.Repeat("专", MaxMajorRunes+1)},
		{BaseURL: "https://api.example.com/v1", Model: "m", Grade: strings.Repeat("级", MaxGradeRunes+1)},
		{BaseURL: "https://api.example.com/v1", Model: "m", APIKey: "bad\nkey", Remember: true},
		{BaseURL: "https://api.example.com/v1", Model: "m", APIKey: "x", ClearAPIKey: true},
	}
	for index, update := range invalid {
		if _, err := store.SaveModel(7, update); err == nil {
			t.Errorf("invalid model update %d accepted", index)
		}
	}
	if model, err := store.GetModel(7); err != nil || model.HasAPIKey {
		t.Fatalf("invalid updates changed model state: %#v err=%v", model, err)
	}
}
