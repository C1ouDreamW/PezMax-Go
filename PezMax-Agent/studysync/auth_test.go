package studysync

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant"
	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant/identity"
)

func TestHealthAndReadinessStates(t *testing.T) {
	// Disabled service: /healthz 200, /readyz 503, authenticated API disabled.
	dir := t.TempDir()
	disabled, err := NewServer(Options{Enabled: false, DataDir: dir})
	if err != nil {
		t.Fatalf("NewServer disabled: %v", err)
	}
	disabledHTTP := httptest.NewServer(disabled)
	defer disabledHTTP.Close()
	for _, tc := range []struct {
		method, path string
		status       int
		bodyHas      string
	}{
		{http.MethodGet, "/healthz", http.StatusOK, `"ok"`},
		{http.MethodGet, "/readyz", http.StatusServiceUnavailable, `"disabled"`},
		{http.MethodGet, "/v1/study/memory", http.StatusServiceUnavailable, codeServiceDisabled},
	} {
		req, _ := http.NewRequest(tc.method, disabledHTTP.URL+tc.path, nil)
		resp, err := disabledHTTP.Client().Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", tc.method, tc.path, err)
		}
		data := readAll(t, resp)
		if resp.StatusCode != tc.status {
			t.Fatalf("%s %s status=%d want=%d body=%s", tc.method, tc.path, resp.StatusCode, tc.status, data)
		}
		if !strings.Contains(string(data), tc.bodyHas) {
			t.Fatalf("%s %s body=%s missing %q", tc.method, tc.path, data, tc.bodyHas)
		}
		if resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s missing no-store", tc.method, tc.path)
		}
		if strings.Contains(string(data), dir) {
			t.Fatalf("health/ready exposed data dir: %s", data)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("disabled service touched data dir: entries=%v err=%v", entries, err)
	}

	// Enabled service: both probes 200 without exposing paths.
	env := newTestEnv(t)
	status, body, _ := env.request(http.MethodGet, "/healthz", "", nil, "")
	if status != http.StatusOK || strings.Contains(string(body), env.dir) {
		t.Fatalf("healthz status=%d body=%s", status, body)
	}
	status, body, _ = env.request(http.MethodGet, "/readyz", "", nil, "")
	if status != http.StatusOK || !strings.Contains(string(body), `"ready"`) || strings.Contains(string(body), env.dir) {
		t.Fatalf("readyz status=%d body=%s", status, body)
	}

	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		// Read-only data dir makes readyz 503 while healthz stays 200.
		roDir := t.TempDir()
		roEnv := newTestEnvWithOptions(t, envOptions{dir: roDir})
		t.Cleanup(func() { _ = os.Chmod(roDir, 0o700) })
		if err := os.Chmod(roDir, 0o500); err != nil {
			t.Skipf("cannot chmod read-only dir: %v", err)
		}
		status, body, _ = roEnv.request(http.MethodGet, "/readyz", "", nil, "")
		if status != http.StatusServiceUnavailable || !strings.Contains(string(body), `"not_ready"`) {
			t.Fatalf("unwritable readyz status=%d body=%s", status, body)
		}
		status, body, _ = roEnv.request(http.MethodGet, "/healthz", "", nil, "")
		if status != http.StatusOK {
			t.Fatalf("unwritable healthz status=%d body=%s", status, body)
		}
	}
}

func readAll(t *testing.T, resp *http.Response) []byte {
	t.Helper()
	defer resp.Body.Close()
	data := make([]byte, 0, 256)
	buf := make([]byte, 512)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			data = append(data, buf[:n]...)
		}
		if err != nil {
			break
		}
	}
	return data
}

func TestBearerAuthMissingRejectedTamperedNoLeak(t *testing.T) {
	env := newTestEnv(t)
	const (
		rejectToken     = "token-upstream-reject"
		downToken       = "token-upstream-down"
		tamperedToken   = "token-upstream-tampered"
		unmappedToken   = "token-unmapped-special"
		secretBody      = "upstream-secret-body-do-not-echo"
		secretTokenText = "token-must-not-appear"
	)
	env.resolver.mu.Lock()
	env.resolver.errors[rejectToken] = fmt.Errorf("%w: upstream rejected %s body=%s", identity.ErrUnauthenticated, secretTokenText, secretBody)
	env.resolver.errors[downToken] = fmt.Errorf("%w: upstream down body=%s", identity.ErrUnavailable, secretBody)
	env.resolver.errors[tamperedToken] = fmt.Errorf("%w: tampered identity body=%s", identity.ErrInvalidIdentity, secretBody)
	env.resolver.mu.Unlock()

	cases := []struct {
		name   string
		token  string
		status int
		code   string
	}{
		{"missing", "", http.StatusUnauthorized, codeAuthRequired},
		{"rejected", rejectToken, http.StatusUnauthorized, codeAuthInvalid},
		{"unmapped", unmappedToken, http.StatusUnauthorized, codeAuthInvalid},
		{"unavailable", downToken, http.StatusServiceUnavailable, codeAuthUnavailable},
		{"tampered", tamperedToken, http.StatusUnauthorized, codeAuthInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, body, _ := env.jsonRequest(http.MethodGet, "/v1/study/memory", tc.token, nil)
			expectError(t, status, body, tc.status, tc.code)
			text := string(body)
			for _, leak := range []string{secretBody, secretTokenText, tc.token, "Bearer", env.dir} {
				if leak != "" && strings.Contains(text, leak) {
					t.Fatalf("auth error leaked %q: %s", leak, text)
				}
			}
		})
	}

	// Malformed and duplicate Authorization headers are rejected before resolver.
	for _, header := range []string{"Basic abc", "Bearer", "Bearer  two spaces", "Bearer token extra", "bearer   "} {
		req, _ := http.NewRequest(http.MethodGet, env.httpSrv.URL+"/v1/study/memory", nil)
		req.Header.Set("Authorization", header)
		resp, err := env.httpSrv.Client().Do(req)
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		data := readAll(t, resp)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("header %q status=%d body=%s", header, resp.StatusCode, data)
		}
		expectError(t, resp.StatusCode, data, http.StatusUnauthorized, codeAuthRequired)
	}
	req, _ := http.NewRequest(http.MethodGet, env.httpSrv.URL+"/v1/study/sessions", nil)
	req.Header.Add("Authorization", "Bearer "+tokenAlice)
	req.Header.Add("Authorization", "Bearer "+tokenAlice2)
	resp, err := env.httpSrv.Client().Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	data := readAll(t, resp)
	expectError(t, resp.StatusCode, data, http.StatusUnauthorized, codeAuthRequired)

	// Valid bearer still works and its token is not echoed in output either.
	status, body, _ := env.jsonRequest(http.MethodGet, "/v1/study/memory", tokenAlice, nil)
	if status != http.StatusOK {
		t.Fatalf("valid bearer status=%d body=%s", status, body)
	}
	if strings.Contains(string(body), tokenAlice) {
		t.Fatalf("success response echoed token: %s", body)
	}
}

func TestPlatformResolverCallsOnlyFixedGetInfoEndpoint(t *testing.T) {
	var calls atomic.Int64
	var wrongPath atomic.Int64
	platform := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/datum/user/getInfo" || r.Method != http.MethodGet {
			wrongPath.Add(1)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		switch r.Header.Get("Authorization") {
		case "Bearer good-platform-token":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"data":{"user":{"userId":555,"status":1}}}`))
		case "Bearer bad-platform-token":
			// Upstream body deliberately carries token/secret text.
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"msg":"bad-platform-token upstream-secret-body"}`))
		case "Bearer tampered-platform-token":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"data":{"user":{"userId":"555abc","status":1}}}`))
		case "Bearer down-platform-token":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`upstream-secret-body down-platform-token`))
		default:
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`unknown upstream-secret-body`))
		}
	}))
	defer platform.Close()

	resolver, err := identity.NewPlatformResolver(identity.PlatformConfig{
		RootURL:           platform.URL,
		AllowInsecureHTTP: true,
		Timeout:           2 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewPlatformResolver: %v", err)
	}
	env := newTestEnvWithOptions(t, envOptions{resolver: resolver})

	status, body, _ := env.jsonRequest(http.MethodGet, "/v1/study/memory", "good-platform-token", nil)
	if status != http.StatusOK {
		t.Fatalf("good platform token status=%d body=%s", status, body)
	}
	if strings.Contains(string(body), "good-platform-token") || strings.Contains(string(body), "555") {
		t.Fatalf("response leaked bearer or platform identity: %s", body)
	}

	for _, tc := range []struct {
		token  string
		status int
		code   string
	}{
		{"bad-platform-token", http.StatusUnauthorized, codeAuthInvalid},
		{"tampered-platform-token", http.StatusUnauthorized, codeAuthInvalid},
		{"down-platform-token", http.StatusServiceUnavailable, codeAuthUnavailable},
	} {
		status, body, _ := env.jsonRequest(http.MethodGet, "/v1/study/memory", tc.token, nil)
		expectError(t, status, body, tc.status, tc.code)
		text := string(body)
		for _, leak := range []string{tc.token, "upstream-secret-body", "555abc"} {
			if strings.Contains(text, leak) {
				t.Fatalf("platform auth error leaked %q: %s", leak, text)
			}
		}
	}
	if calls.Load() < 4 {
		t.Fatalf("expected fixed endpoint calls, got %d", calls.Load())
	}
	if wrongPath.Load() != 0 {
		t.Fatalf("resolver called non-fixed endpoint %d times", wrongPath.Load())
	}
}

func TestTokenRotationSameSubjectSameDirectoryAndUserIsolation(t *testing.T) {
	env := newTestEnv(t)

	courses, prefs := sampleCourseAndPrefs()
	payload := memoryPayload(0, "计算机科学与技术", courses, prefs)
	status, body, _ := env.jsonRequest(http.MethodPut, "/v1/study/memory", tokenAlice, payload)
	if status != http.StatusOK {
		t.Fatalf("memory put status=%d body=%s", status, body)
	}
	session := env.createSession(tokenAlice, "alice session")
	status, accepted, raw := env.createTurn(tokenAlice, session.ID, "req-alice-01", validDeviceA(), "第一问")
	if status != http.StatusAccepted {
		t.Fatalf("turn create status=%d body=%s", status, raw)
	}
	status, artBody, _ := env.uploadArtifact(tokenAlice, "note.txt", "笔记", []byte("alice artifact bytes"))
	if status != http.StatusCreated {
		t.Fatalf("artifact upload status=%d body=%s", status, artBody)
	}
	artifact := decodeInto[ArtifactMetadata](t, artBody)

	// Reissued bearer for the same subject reads the exact same data.
	doc := env.memoryState(tokenAlice2)
	if doc.Revision != 1 || doc.Major != "计算机科学与技术" {
		t.Fatalf("rotated token read different memory: %+v", doc)
	}
	gotSession := env.getSession(tokenAlice2, session.ID)
	if gotSession.ID != session.ID || len(gotSession.Turns) != 1 || gotSession.Turns[0].ID != accepted.Turn.ID {
		t.Fatalf("rotated token session mismatch: %+v", gotSession)
	}
	status, dlBytes, _ := env.downloadArtifact(tokenAlice2, artifact.ID)
	if status != http.StatusOK || string(dlBytes) != "alice artifact bytes" {
		t.Fatalf("rotated token download status=%d body=%s", status, dlBytes)
	}

	// On-disk user key is sha256(issuer + separator + subject), not token.
	entries, err := os.ReadDir(filepath.Join(env.dir, "users"))
	if err != nil {
		t.Fatalf("read users dir: %v", err)
	}
	wantKey, ok := userKeyFor(assistant.Identity{Issuer: issuerPlatform, Subject: "101"})
	if !ok {
		t.Fatal("userKeyFor failed")
	}
	if len(entries) != 1 || entries[0].Name() != wantKey {
		t.Fatalf("users entries=%v want one %q", entries, wantKey)
	}

	// Different user gets default memory and 404 for alice's resources.
	bobDoc := env.memoryState(tokenBob)
	if bobDoc.Revision != 0 || bobDoc.Major != "" || !bobDoc.Enabled {
		t.Fatalf("bob saw alice memory: %+v", bobDoc)
	}
	status, body, _ = env.jsonRequest(http.MethodGet, "/v1/study/sessions/"+session.ID, tokenBob, nil)
	expectError(t, status, body, http.StatusNotFound, codeNotFound)
	status, body, _ = env.downloadArtifact(tokenBob, artifact.ID)
	expectError(t, status, body, http.StatusNotFound, codeArtifactNotFound)
	// Bob cannot mutate alice's session either.
	status, body = env.startTurn(tokenBob, session.ID, accepted.Turn.ID, validDeviceB(), accepted.Turn.Generation)
	expectError(t, status, body, http.StatusNotFound, codeNotFound)

	// Bob's own writes go into a second distinct directory.
	status, body, _ = env.jsonRequest(http.MethodPut, "/v1/study/memory", tokenBob, memoryPayload(0, "bob major", nil, nil))
	if status != http.StatusOK {
		t.Fatalf("bob memory put status=%d body=%s", status, body)
	}
	entries, err = os.ReadDir(filepath.Join(env.dir, "users"))
	if err != nil || len(entries) != 2 {
		t.Fatalf("expected two isolated user dirs, entries=%v err=%v", entries, err)
	}
	// Alice's memory was not changed by bob.
	if env.memoryState(tokenAlice).Major != "计算机科学与技术" {
		t.Fatalf("alice memory changed by bob")
	}
	for _, body := range []string{string(body)} {
		if strings.Contains(body, env.dir) || strings.Contains(body, tokenBob) {
			t.Fatalf("bob response leaked path/token: %s", body)
		}
	}
}
