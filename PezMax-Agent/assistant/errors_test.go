package assistant

import (
	"fmt"
	"strings"
	"testing"
)

func TestAssistantModelKeyPublicErrorCodeMatchesDesktopMappingWithoutLeak(t *testing.T) {
	// The desktop StudyAssistant maps this exact public identifier to the
	// master-key help copy. Changing it without updating that caller silently
	// degrades the message to generic requestFailed.
	const want = "ASSISTANT_MASTER_KEY"
	if CodeMasterKey != want {
		t.Fatalf("CodeMasterKey = %q, want %q", CodeMasterKey, want)
	}

	secretMarker := "sk-master-code-secret-marker-123456"
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"missing", fmt.Errorf("%w: %s", ErrMasterKeyMissing, secretMarker)},
		{"invalid", fmt.Errorf("%w: %s", ErrMasterKeyInvalid, secretMarker)},
		{"mismatch", fmt.Errorf("%w: %s", ErrMasterKeyMismatch, secretMarker)},
	} {
		got := ErrorCode(tc.err)
		if got != want {
			t.Errorf("%s ErrorCode = %q, want %q", tc.name, got, want)
		}
		if strings.Contains(got, secretMarker) || strings.Contains(got, "MASTER_KEY_VALUE") {
			t.Errorf("%s public code leaked secret material: %q", tc.name, got)
		}
	}
	if got := ErrorCode(nil); got != "" {
		t.Fatalf("ErrorCode(nil) = %q, want empty", got)
	}
}
