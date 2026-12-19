package studysync

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func assertNoLeak(t *testing.T, body []byte, secrets ...string) {
	t.Helper()
	text := string(body)
	for _, secret := range secrets {
		if secret != "" && strings.Contains(text, secret) {
			t.Fatalf("response leaked %q: %s", secret, text)
		}
	}
}

func TestDLCRequiresAuthenticationBeforeAvailability(t *testing.T) {
	dlcDir := t.TempDir()
	writeFile(t, filepath.Join(dlcDir, "catalog.json"), []byte(`{"keyId":"k","signature":"s","payload":"{}"}`))
	env := newTestEnvWithOptions(t, envOptions{dlcDir: dlcDir})

	status, body, _ := env.request(http.MethodGet, "/v1/dlc/catalog", "", nil, "")
	expectError(t, status, body, http.StatusUnauthorized, codeAuthRequired)
	assertNoLeak(t, body, tokenAlice, dlcDir)

	status, body, _ = env.request(http.MethodGet, "/v1/dlc/packages/study-assistant/0.1.0", "", nil, "")
	expectError(t, status, body, http.StatusUnauthorized, codeAuthRequired)
	assertNoLeak(t, body, tokenAlice, dlcDir)

	status, body, _ = env.request(http.MethodGet, "/v1/dlc/catalog", tokenMissing, nil, "")
	expectError(t, status, body, http.StatusUnauthorized, codeAuthInvalid)
	assertNoLeak(t, body, tokenMissing, dlcDir, "upstream rejected")

	// DLC disabled by configuration still requires the bearer when the
	// service itself is enabled; authenticated requests get the fixed 503.
	noDLC := newTestEnv(t)
	for _, path := range []string{"/v1/dlc/catalog", "/v1/dlc/packages/study-assistant/0.1.0"} {
		status, body, _ := noDLC.request(http.MethodGet, path, tokenAlice, nil, "")
		expectError(t, status, body, http.StatusServiceUnavailable, codeDLCUnavailable)
		assertNoLeak(t, body, tokenAlice, noDLC.dir)
	}
}

func TestDLCCatalogMissingFileAndHealthUnaffected(t *testing.T) {
	dlcDir := filepath.Join(t.TempDir(), "not-created-yet")
	env := newTestEnvWithOptions(t, envOptions{dlcDir: dlcDir})

	// Missing catalog is unavailable, not a server error, and startup must
	// not require the directory to exist.
	status, body, _ := env.request(http.MethodGet, "/v1/dlc/catalog", tokenAlice, nil, "")
	expectError(t, status, body, http.StatusServiceUnavailable, codeDLCUnavailable)
	assertNoLeak(t, body, tokenAlice, dlcDir, "not-created-yet")

	status, body, _ = env.request(http.MethodGet, "/v1/dlc/catalog", tokenBob, nil, "")
	expectError(t, status, body, http.StatusServiceUnavailable, codeDLCUnavailable)

	// Optional DLC absence never changes readiness.
	status, body, _ = env.request(http.MethodGet, "/readyz", "", nil, "")
	if status != http.StatusOK || !strings.Contains(string(body), `"ready"`) {
		t.Fatalf("readyz status=%d body=%s", status, body)
	}
	status, body, _ = env.request(http.MethodGet, "/healthz", "", nil, "")
	if status != http.StatusOK || !strings.Contains(string(body), `"ok"`) {
		t.Fatalf("healthz status=%d body=%s", status, body)
	}
}

func TestDLCCatalogServesRawBytesForAnyAuthenticatedUser(t *testing.T) {
	dlcDir := t.TempDir()
	raw := []byte("{\n  \"keyId\": \"lab-2026\",\n  \"payload\": \"{\\\"schema\\\":1,\\\"packages\\\":[]}\",\n  \"signature\": \"AA==\"\n}\n")
	writeFile(t, filepath.Join(dlcDir, "catalog.json"), raw)
	env := newTestEnvWithOptions(t, envOptions{dlcDir: dlcDir})

	for _, token := range []string{tokenAlice, tokenAlice2, tokenBob} {
		status, body, header := env.request(http.MethodGet, "/v1/dlc/catalog", token, nil, "")
		if status != http.StatusOK {
			t.Fatalf("catalog token=%s status=%d body=%s", token, status, body)
		}
		if string(body) != string(raw) {
			t.Fatalf("catalog bytes changed: got %q want %q", body, raw)
		}
		if got := header.Get("Content-Type"); got != "application/json" {
			t.Fatalf("catalog Content-Type=%q", got)
		}
		if got := header.Get("Cache-Control"); got != "no-store" {
			t.Fatalf("catalog Cache-Control=%q", got)
		}
		if got := header.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("catalog X-Content-Type-Options=%q", got)
		}
	}
}

func TestDLCPackageServesRawBytesHeadersAndSharedAcrossUsers(t *testing.T) {
	dlcDir := t.TempDir()
	content := []byte("<!DOCTYPE html>\n<html><body><h1>学习助手</h1></body></html>\n")
	writeFile(t, filepath.Join(dlcDir, "packages", "study-assistant", "0.1.0.html"), content)
	env := newTestEnvWithOptions(t, envOptions{dlcDir: dlcDir})
	sum := sha256.Sum256(content)
	wantSHA := hex.EncodeToString(sum[:])

	for _, token := range []string{tokenAlice, tokenBob} {
		status, body, header := env.request(http.MethodGet, "/v1/dlc/packages/study-assistant/0.1.0", token, nil, "")
		if status != http.StatusOK {
			t.Fatalf("package token=%s status=%d body=%s", token, status, body)
		}
		if string(body) != string(content) {
			t.Fatalf("package bytes changed: got %q want %q", body, content)
		}
		if got := header.Get("Content-Type"); got != "text/html; charset=utf-8" {
			t.Fatalf("package Content-Type=%q", got)
		}
		if got := header.Get("X-Dlc-Sha256"); got != wantSHA {
			t.Fatalf("package X-Dlc-Sha256=%q want=%q", got, wantSHA)
		}
		if got := header.Get("Cache-Control"); got != "no-store" {
			t.Fatalf("package Cache-Control=%q", got)
		}
		if got := header.Get("Content-Length"); got != strconv.Itoa(len(content)) {
			t.Fatalf("package Content-Length=%q want=%d", got, len(content))
		}
	}
}

func TestDLCPackageMissingInvalidAndTraversal(t *testing.T) {
	dlcDir := t.TempDir()
	outside := filepath.Join(filepath.Dir(dlcDir), "outside-dlc-secret.html")
	writeFile(t, outside, []byte("<!DOCTYPE html><html>secret</html>"))
	t.Cleanup(func() { _ = os.Remove(outside) })
	writeFile(t, filepath.Join(dlcDir, "packages", "study-assistant", "0.1.0.html"), []byte("<!DOCTYPE html><html>ok</html>"))
	env := newTestEnvWithOptions(t, envOptions{dlcDir: dlcDir})

	status, body, _ := env.request(http.MethodGet, "/v1/dlc/packages/study-assistant/0.2.0", tokenAlice, nil, "")
	expectError(t, status, body, http.StatusNotFound, codeDLCNotFound)
	assertNoLeak(t, body, tokenAlice, dlcDir, "0.2.0")

	badPaths := []string{
		"/v1/dlc/packages/a/0.1.0",
		"/v1/dlc/packages/A/0.1.0",
		"/v1/dlc/packages/study_assistant/0.1.0",
		"/v1/dlc/packages/study-assistant/1.0",
		"/v1/dlc/packages/study-assistant/1.0.0.0",
		"/v1/dlc/packages/study-assistant/v1.0.0",
		"/v1/dlc/packages/study-assistant/01.0.0",
		"/v1/dlc/packages/study-assistant/0.1.0.html",
		"/v1/dlc/packages/study-assistant/0.1.0/extra",
		"/v1/dlc/packages/..%2f..%2foutside-dlc-secret/0.1.0",
		"/v1/dlc/packages/study-assistant/..%2f..%2foutside-dlc-secret",
		"/v1/dlc/packages/study-assistant/1.0.0%2f..%2f..%2fcatalog.json",
		"/v1/dlc/packages/../study-assistant/0.1.0",
		"/v1/dlc/packages/%2e%2e/0.1.0",
		"/v1/dlc/packages/study-assistant/..",
	}
	for _, path := range badPaths {
		status, body, _ := env.request(http.MethodGet, path, tokenAlice, nil, "")
		if status != http.StatusBadRequest {
			t.Fatalf("path %s status=%d body=%s want 400", path, status, body)
		}
		expectError(t, status, body, http.StatusBadRequest, codeInvalidInput)
		assertNoLeak(t, body, tokenAlice, dlcDir, "outside-dlc", "catalog.json")
		if strings.Contains(string(body), "secret") {
			t.Fatalf("traversal path %s leaked outside content: %s", path, body)
		}
	}

	status, body, _ = env.request(http.MethodPost, "/v1/dlc/catalog", tokenAlice, nil, "")
	expectError(t, status, body, http.StatusMethodNotAllowed, codeMethodNotAllowed)
	status, body, _ = env.request(http.MethodPost, "/v1/dlc/packages/study-assistant/0.1.0", tokenAlice, nil, "")
	expectError(t, status, body, http.StatusMethodNotAllowed, codeMethodNotAllowed)
}

func TestDLCConfigValidationInServerOptions(t *testing.T) {
	absBase := t.TempDir()
	dataDir := t.TempDir()
	resolver := newFakeResolver()

	invalid := []string{
		"relative-dlc",
		filepath.Join(absBase, "with space"),
		filepath.Join(absBase, "with\ttab"),
		filepath.Join(absBase, "with\nnewline"),
		filepath.Join(absBase, "with\x00nul"),
	}
	for _, dlcDir := range invalid {
		if _, err := NewServer(Options{Enabled: true, DataDir: dataDir, DLCDir: dlcDir, Resolver: resolver}); err == nil {
			t.Fatalf("DLCDir %q unexpectedly accepted", dlcDir)
		}
	}

	missingDir := filepath.Join(absBase, "missing-dlc-dir")
	srv, err := NewServer(Options{Enabled: true, DataDir: dataDir, DLCDir: missingDir, Resolver: resolver})
	if err != nil {
		t.Fatalf("missing DLC directory must be allowed at startup: %v", err)
	}
	if srv == nil {
		t.Fatal("nil server")
	}
}
