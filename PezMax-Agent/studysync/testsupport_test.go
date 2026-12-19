package studysync

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant"
	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant/identity"
)

const (
	tokenAlice     = "token-alice-one"
	tokenAlice2    = "token-alice-two"
	tokenBob       = "token-bob-one"
	tokenCarer     = "token-carer-one"
	tokenMissing   = "token-unmapped"
	tokenBad       = "token-upstream-bad"
	issuerPlatform = "https://platform.example"
)

type fakeResolver struct {
	mu     sync.Mutex
	tokens map[string]assistant.Identity
	errors map[string]error
	calls  []string
}

func newFakeResolver() *fakeResolver {
	return &fakeResolver{
		tokens: map[string]assistant.Identity{
			tokenAlice:  {Issuer: issuerPlatform, Subject: "101"},
			tokenAlice2: {Issuer: issuerPlatform, Subject: "101"},
			tokenBob:    {Issuer: issuerPlatform, Subject: "202"},
			tokenCarer:  {Issuer: issuerPlatform, Subject: "101"},
		},
		errors: map[string]error{},
	}
}

func (f *fakeResolver) Resolve(ctx context.Context, token string) (assistant.Identity, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, token)
	if err, ok := f.errors[token]; ok {
		return assistant.Identity{}, err
	}
	if ident, ok := f.tokens[token]; ok {
		return ident, nil
	}
	// Error text deliberately embeds the token and "secret" to prove the
	// handler never echoes resolver diagnostics.
	return assistant.Identity{}, fmt.Errorf("%w: upstream rejected bearer %s with secret body", identity.ErrUnauthenticated, token)
}

func (f *fakeResolver) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

type testEnv struct {
	t        *testing.T
	dir      string
	resolver *fakeResolver
	server   *Server
	httpSrv  *httptest.Server
}

type envOptions struct {
	maxArtifactBytes int64
	userLimitBytes   int64
	resolver         assistant.IdentityResolver
	dir              string
	dlcDir           string
}

func newTestEnv(t *testing.T) *testEnv {
	return newTestEnvWithOptions(t, envOptions{})
}

func newTestEnvWithOptions(t *testing.T, opts envOptions) *testEnv {
	t.Helper()
	dir := opts.dir
	if dir == "" {
		dir = t.TempDir()
	}
	resolver := opts.resolver
	var fake *fakeResolver
	if resolver == nil {
		fake = newFakeResolver()
		resolver = fake
	}
	server, err := NewServer(Options{
		Enabled:               true,
		DataDir:               dir,
		DLCDir:                opts.dlcDir,
		Resolver:              resolver,
		MaxArtifactBytes:      opts.maxArtifactBytes,
		UserStorageLimitBytes: opts.userLimitBytes,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	httpSrv := httptest.NewServer(server)
	env := &testEnv{t: t, dir: dir, resolver: fake, server: server, httpSrv: httpSrv}
	t.Cleanup(httpSrv.Close)
	return env
}

func (e *testEnv) request(method, path, token string, body []byte, contentType string) (int, []byte, http.Header) {
	e.t.Helper()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, e.httpSrv.URL+path, reader)
	if err != nil {
		e.t.Fatalf("NewRequest: %v", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := e.httpSrv.Client().Do(req)
	if err != nil {
		e.t.Fatalf("HTTP %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatalf("read response: %v", err)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		e.t.Errorf("%s %s Cache-Control=%q, want no-store", method, path, got)
	}
	return resp.StatusCode, data, resp.Header
}

func (e *testEnv) jsonRequest(method, path, token string, payload any) (int, []byte, http.Header) {
	e.t.Helper()
	var body []byte
	if payload != nil {
		switch v := payload.(type) {
		case []byte:
			body = v
		case string:
			body = []byte(v)
		default:
			var err error
			body, err = json.Marshal(payload)
			if err != nil {
				e.t.Fatalf("marshal payload: %v", err)
			}
		}
	}
	return e.request(method, path, token, body, "application/json")
}

func decodeInto[T any](t *testing.T, data []byte) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("decode %T from %q: %v", out, string(data), err)
	}
	return out
}

func errorPayload(t *testing.T, data []byte) (code string, currentRevision *int64) {
	t.Helper()
	var resp struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		CurrentRevision *int64 `json:"currentRevision"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		t.Fatalf("decode error payload %q: %v", string(data), err)
	}
	if resp.Error.Code == "" || resp.Error.Message == "" {
		t.Fatalf("error payload missing fixed code/message: %q", string(data))
	}
	return resp.Error.Code, resp.CurrentRevision
}

func expectError(t *testing.T, status int, data []byte, wantStatus int, wantCode string) *int64 {
	t.Helper()
	if status != wantStatus {
		t.Fatalf("status=%d want=%d body=%s", status, wantStatus, string(data))
	}
	code, rev := errorPayload(t, data)
	if code != wantCode {
		t.Fatalf("error code=%q want=%q body=%s", code, wantCode, string(data))
	}
	return rev
}

func (e *testEnv) createSession(token, title string) Session {
	e.t.Helper()
	payload := map[string]any{}
	if title != "" {
		payload["title"] = title
	}
	status, body, _ := e.jsonRequest(http.MethodPost, "/v1/study/sessions", token, payload)
	if status != http.StatusCreated {
		e.t.Fatalf("create session status=%d body=%s", status, body)
	}
	session := decodeInto[Session](e.t, body)
	if session.ID == "" || session.Version != 1 {
		e.t.Fatalf("unexpected created session: %+v", session)
	}
	return session
}

func (e *testEnv) getSession(token, sid string) Session {
	e.t.Helper()
	status, body, _ := e.jsonRequest(http.MethodGet, "/v1/study/sessions/"+sid, token, nil)
	if status != http.StatusOK {
		e.t.Fatalf("get session status=%d body=%s", status, body)
	}
	return decodeInto[Session](e.t, body)
}

func (e *testEnv) createTurn(token, sid, requestID, deviceID, text string) (int, turnAcceptedResponse, []byte) {
	e.t.Helper()
	status, body, _ := e.jsonRequest(http.MethodPost, "/v1/study/sessions/"+sid+"/turns", token, map[string]any{
		"requestId": requestID, "deviceId": deviceID, "text": text,
	})
	var accepted turnAcceptedResponse
	if status == http.StatusAccepted {
		accepted = decodeInto[turnAcceptedResponse](e.t, body)
	}
	return status, accepted, body
}

func (e *testEnv) startTurn(token, sid, tid, deviceID string, generation int64) (int, []byte) {
	e.t.Helper()
	status, body, _ := e.jsonRequest(http.MethodPost, "/v1/study/sessions/"+sid+"/turns/"+tid+"/start", token, map[string]any{
		"deviceId": deviceID, "generation": generation,
	})
	return status, body
}

func (e *testEnv) finishTurn(token, sid, tid, deviceID string, generation int64, state string, extra map[string]any) (int, []byte) {
	e.t.Helper()
	payload := map[string]any{"deviceId": deviceID, "generation": generation, "state": state}
	for k, v := range extra {
		payload[k] = v
	}
	status, body, _ := e.jsonRequest(http.MethodPost, "/v1/study/sessions/"+sid+"/turns/"+tid+"/finish", token, payload)
	return status, body
}

func (e *testEnv) stopTurn(token, sid, tid, deviceID string, generation int64) (int, []byte) {
	e.t.Helper()
	status, body, _ := e.jsonRequest(http.MethodPost, "/v1/study/sessions/"+sid+"/turns/"+tid+"/stop", token, map[string]any{
		"deviceId": deviceID, "generation": generation,
	})
	return status, body
}

func (e *testEnv) takeoverTurn(token, sid, requestID, deviceID, text string) (int, []byte, turnAcceptedResponse) {
	e.t.Helper()
	status, body, _ := e.jsonRequest(http.MethodPost, "/v1/study/sessions/"+sid+"/takeover", token, map[string]any{
		"requestId": requestID, "deviceId": deviceID, "text": text,
	})
	var accepted turnAcceptedResponse
	if status == http.StatusAccepted {
		accepted = decodeInto[turnAcceptedResponse](e.t, body)
	}
	return status, body, accepted
}

func (e *testEnv) uploadArtifact(token, filename, title string, content []byte) (int, []byte, http.Header) {
	e.t.Helper()
	var buf bytes.Buffer
	boundary := "studysync-test-boundary"
	buf.WriteString("--" + boundary + "\r\n")
	buf.WriteString(`Content-Disposition: form-data; name="file"; filename="` + filename + "\"\r\n")
	buf.WriteString("Content-Type: application/octet-stream\r\n\r\n")
	buf.Write(content)
	buf.WriteString("\r\n")
	if title != "" {
		buf.WriteString("--" + boundary + "\r\n")
		buf.WriteString("Content-Disposition: form-data; name=\"title\"\r\n\r\n")
		buf.WriteString(title)
		buf.WriteString("\r\n")
	}
	buf.WriteString("--" + boundary + "--\r\n")
	return e.request(http.MethodPost, "/v1/study/artifacts", token, buf.Bytes(), "multipart/form-data; boundary="+boundary)
}

func (e *testEnv) downloadArtifact(token, id string) (int, []byte, http.Header) {
	e.t.Helper()
	return e.request(http.MethodGet, "/v1/study/artifacts/"+id, token, nil, "")
}

func (e *testEnv) memoryState(token string) MemoryDocument {
	e.t.Helper()
	status, body, _ := e.jsonRequest(http.MethodGet, "/v1/study/memory", token, nil)
	if status != http.StatusOK {
		e.t.Fatalf("GET memory status=%d body=%s", status, body)
	}
	return decodeInto[MemoryDocument](e.t, body)
}

func memoryPayload(baseRevision int64, major string, courses []Course, prefs []Preference) map[string]any {
	return map[string]any{
		"baseRevision": baseRevision,
		"major":        major,
		"grade":        nil,
		"courses":      courses,
		"preferences":  prefs,
	}
}

func userDirForKey(t *testing.T, env *testEnv, issuer, subject string) string {
	t.Helper()
	key, ok := userKeyFor(assistant.Identity{Issuer: issuer, Subject: subject})
	if !ok {
		t.Fatal("userKeyFor failed")
	}
	return filepath.Join(env.dir, "users", key)
}

func sampleCourseAndPrefs() ([]Course, []Preference) {
	courses := []Course{{
		ID: "course_gaoshu_2026", Name: "高等数学", Term: "2026秋", Status: "active",
		ExamAt: "2027-01-10T09:00:00+08:00",
		Attempts: []Attempt{{
			ID: "attempt_regular_1", Kind: "regular", Status: "planned",
			ExamAt: "2027-01-10T09:00:00+08:00", Note: "期末考试",
		}},
	}}
	prefs := []Preference{{
		ID: "pref_ppt_style", Topic: "ppt.style", Value: "红旗飘飘、花里胡哨",
		Scope: "PPT", Source: "用户明确要求",
	}}
	return courses, prefs
}

func validSourceList() []Source {
	location := 2
	return []Source{
		{ID: "s1", Kind: "web", Title: "课程主页", Href: "https://example.invalid/course"},
		{ID: "s2", Kind: "catalog_file", Title: "期末试卷结构", ResourceID: "1007", Revision: strings.Repeat("a", 64)},
		{ID: "s3", Kind: "catalog_ebook", Title: "教材电子版", ResourceID: "2008", Href: "https://example.invalid/ebook"},
		{ID: "s4", Kind: "knowledge", Title: "本机笔记", DocumentID: strings.Repeat("b", 32), Location: &location},
	}
}

func validDeviceA() string { return "device-alpha-01" }
func validDeviceB() string { return "device-beta-02" }
func validDeviceC() string { return "device-gamma-03" }
