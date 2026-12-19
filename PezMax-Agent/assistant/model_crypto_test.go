package assistant

import (
	"bytes"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
)

const canonicalMasterKeyEnv = "PEZMAX_ASSISTANT_MASTER_KEY"
const legacyMasterKeyEnv = "PESMAX_ASSISTANT_MASTER_KEY"

func setBothMasterKeyEnv(t *testing.T, canonical, legacy string) {
	t.Helper()
	t.Setenv(canonicalMasterKeyEnv, canonical)
	t.Setenv(legacyMasterKeyEnv, legacy)
}

func TestModelMasterKeyEnvCanonicalAndLegacyCompatibility(t *testing.T) {
	if MasterKeyEnv != canonicalMasterKeyEnv {
		t.Fatalf("MasterKeyEnv = %q, want canonical PEZMAX spelling", MasterKeyEnv)
	}
	if LegacyMasterKeyEnv != legacyMasterKeyEnv {
		t.Fatalf("LegacyMasterKeyEnv = %q, want legacy PESMAX spelling", LegacyMasterKeyEnv)
	}

	keyHex := strings.Repeat("ab", 32)
	wantKey, err := hex.DecodeString(keyHex)
	if err != nil {
		t.Fatalf("decode fixture key: %v", err)
	}

	for _, tc := range []struct {
		name      string
		canonical string
		legacy    string
	}{
		{"canonical only", " " + keyHex + " ", ""},
		{"legacy only", "", " " + keyHex + " "},
		{"both identical", keyHex, keyHex},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setBothMasterKeyEnv(t, tc.canonical, tc.legacy)
			got, err := loadMasterKeyFromEnv()
			if err != nil {
				t.Fatalf("loadMasterKeyFromEnv: %v", err)
			}
			if !bytes.Equal(got, wantKey) {
				t.Fatalf("loaded key = %x, want %x", got, wantKey)
			}
		})
	}
}

func TestModelMasterKeyEnvConflictsAndInvalidValuesFailClosedWithoutLeak(t *testing.T) {
	keyA := strings.Repeat("11", 32)
	keyB := strings.Repeat("22", 32)
	badMarker := "NOT-HEX-MASTER-MARKER-UNIQUE-9876543210"

	for _, tc := range []struct {
		name      string
		canonical string
		legacy    string
		want      error
	}{
		{"missing", "", "", ErrMasterKeyMissing},
		{"canonical invalid", badMarker, "", ErrMasterKeyInvalid},
		{"legacy invalid", "", badMarker, ErrMasterKeyInvalid},
		{"conflicting keys", keyA, keyB, ErrMasterKeyInvalid},
		{"canonical invalid with valid legacy", badMarker, keyA, ErrMasterKeyInvalid},
		{"canonical valid with invalid legacy", keyA, badMarker, ErrMasterKeyInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setBothMasterKeyEnv(t, tc.canonical, tc.legacy)
			got, err := loadMasterKeyFromEnv()
			if !errors.Is(err, tc.want) {
				t.Fatalf("loadMasterKeyFromEnv error = %v, want %v", err, tc.want)
			}
			if got != nil {
				t.Fatalf("loadMasterKeyFromEnv returned key material on error: %x", got)
			}
			if err != nil {
				for _, forbidden := range []string{keyA, keyB, badMarker, "11", "22"} {
					if strings.Contains(err.Error(), forbidden) {
						t.Fatalf("error leaked key material %q: %v", forbidden, err)
					}
				}
			}
		})
	}
}

func TestModelLegacyMasterKeyEnvStillEncryptsAndDecryptsStoredKeys(t *testing.T) {
	conn := newFakeConn()
	store := mustStore(t, conn)
	keyHex := strings.Repeat("cd", 32)
	setBothMasterKeyEnv(t, "", keyHex)
	secret := "sk-legacy-env-stored-key-9876543210"

	if _, err := store.SaveModel(7, ModelSettingsUpdate{
		BaseURL: "https://api.example.com/v1", Model: "legacy-model",
		APIKey: secret, Remember: true,
	}); err != nil {
		t.Fatalf("SaveModel with legacy env key: %v", err)
	}
	resolved, err := store.resolveAPIKey(7)
	if err != nil || string(resolved) != secret {
		t.Fatalf("resolveAPIKey = %q err=%v", resolved, err)
	}
	wipeBytes(resolved)
	serialized, err := store.GetModel(7)
	if err != nil {
		t.Fatalf("GetModel: %v", err)
	}
	if strings.Contains(strings.Join([]string{serialized.BaseURL, serialized.Model}, " "), keyHex) ||
		strings.Contains(strings.Join([]string{serialized.BaseURL, serialized.Model}, " "), secret) {
		t.Fatalf("public model settings leaked key material: %#v", serialized)
	}
}
