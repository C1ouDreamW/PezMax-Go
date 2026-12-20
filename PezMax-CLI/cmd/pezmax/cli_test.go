package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func execute(t *testing.T, args []string, stdin string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(args, strings.NewReader(stdin), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func decodeObject(t *testing.T, value string) map[string]any {
	t.Helper()
	var decoded map[string]any
	if err := json.Unmarshal([]byte(value), &decoded); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, value)
	}
	return decoded
}

func testEnvironment(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("PEZMAX_CONFIG", filepath.Join(dir, "config.json"))
	t.Setenv("PEZMAX_BASE_URL", "")
	t.Setenv("PEZMAX_TOKEN", "")
	return dir
}

func TestSearchSendsValidatedFiltersAndHidesPrivateFields(t *testing.T) {
	testEnvironment(t)
	var called int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called++
		if r.Method != http.MethodGet || r.URL.Path != "/datum/file/list" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		query := r.URL.Query()
		if query.Get("keyword") != "高数" || query.Get("fileSubject") != "高等数学" ||
			query.Get("fileSchool") != "示例大学" || query.Get("fileType") != "1" ||
			query.Get("yearFrom") != "2022" || query.Get("yearTo") != "2026" ||
			query.Get("pageNum") != "1" || query.Get("pageSize") != "2" {
			t.Errorf("unexpected query: %v", query)
		}
		if r.Header.Get("Authorization") != "" {
			t.Errorf("public search should not send a token")
		}
		_, _ = io.WriteString(w, `{"code":0,"message":"ok","total":5,"rows":[
			{"fileId":1001,"fileName":"2024 高等数学期末.pdf","fileSubject":"高等数学","fileSchool":"示例大学","fileYear":2024,"fileType":1,"fileSize":2048,"fileFormat":"pdf","fileUrl":"https://secret.invalid/a?sig=keep-me-private","userId":42,"reviewer":"admin"},
			{"fileId":1002,"fileName":"2023 高数期中.pdf","fileSubject":"高等数学","fileSchool":"示例大学","fileYear":2023,"fileType":2,"fileSize":1024,"fileFormat":"pdf","fileUrl":"https://secret.invalid/b","userId":42}
		]}`)
	}))
	defer server.Close()

	code, stdout, stderr := execute(t, []string{
		"--base-url", server.URL,
		"search", "高数", "--subject", "高等数学", "--school", "示例大学",
		"--type", "期末", "--year-from", "2022", "--year-to", "2026", "--limit", "2",
	}, "")
	if code != 0 || stderr != "" {
		t.Fatalf("search failed: code=%d stderr=%s", code, stderr)
	}
	if called != 1 {
		t.Fatalf("expected one call, got %d", called)
	}
	result := decodeObject(t, stdout)
	if result["ok"] != true || result["total"] != float64(5) || result["hasMore"] != true {
		t.Fatalf("unexpected result: %v", result)
	}
	items, _ := result["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("expected two items: %v", result["items"])
	}
	first, _ := items[0].(map[string]any)
	if first["resourceId"] != "file-1001" || first["fileTypeName"] != "期末" {
		t.Fatalf("unexpected first resource: %v", first)
	}
	for _, forbidden := range []string{"secret.invalid", "keep-me-private", "userId", "reviewer", "fileUrl"} {
		if strings.Contains(stdout, forbidden) {
			t.Fatalf("search output leaked %q: %s", forbidden, stdout)
		}
	}
	stored := decodeObject(t, stdout)["query"].(map[string]any)
	if stored["fileType"] != float64(1) || stored["limit"] != float64(2) {
		t.Fatalf("resolved query not reflected: %v", stored)
	}
}

func TestSearchRequiresAConditionAndValidBounds(t *testing.T) {
	testEnvironment(t)
	code, _, stderr := execute(t, []string{"--base-url", "http://127.0.0.1:1", "search"}, "")
	if code != 2 || !strings.Contains(stderr, "INVALID_ARGUMENT") {
		t.Fatalf("expected usage failure, got code=%d stderr=%s", code, stderr)
	}
	code, _, stderr = execute(t, []string{"--base-url", "http://127.0.0.1:1", "search", "x", "--year-from", "2025", "--year-to", "2020"}, "")
	if code != 2 || !strings.Contains(stderr, "起始年份不能晚于结束年份") {
		t.Fatalf("expected year bound failure, got code=%d stderr=%s", code, stderr)
	}
	code, _, stderr = execute(t, []string{"--base-url", "http://127.0.0.1:1", "search", "x", "--type", "8"}, "")
	if code != 2 || !strings.Contains(stderr, "INVALID_ARGUMENT") {
		t.Fatalf("expected type failure, got code=%d stderr=%s", code, stderr)
	}
	if strings.Contains(stderr, "127.0.0.1") {
		t.Fatalf("local validation should not attempt a connection or echo the URL: %s", stderr)
	}
}

func TestShowUsesFixedPathAndStripsURL(t *testing.T) {
	testEnvironment(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/datum/file/1001" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		_, _ = io.WriteString(w, `{"code":0,"data":{"fileId":1001,"fileName":"高数.pdf","fileSubject":"数学","fileFormat":"pdf","fileUrl":"https://secret.invalid/file","userId":7}}`)
	}))
	defer server.Close()
	code, stdout, stderr := execute(t, []string{"--base-url", server.URL, "show", "file-1001"}, "")
	if code != 0 || stderr != "" {
		t.Fatalf("show failed code=%d stderr=%s", code, stderr)
	}
	result := decodeObject(t, stdout)
	resource := result["resource"].(map[string]any)
	if resource["resourceId"] != "file-1001" || resource["title"] != "高数.pdf" {
		t.Fatalf("unexpected resource: %v", resource)
	}
	if strings.Contains(stdout, "secret.invalid") || strings.Contains(stdout, "userId") {
		t.Fatalf("show leaked private fields: %s", stdout)
	}
}

func TestDownloadRequiresLoginAndSavesSanitizedFile(t *testing.T) {
	testEnvironment(t)
	dir := t.TempDir()
	t.Setenv("PEZMAX_TOKEN", "")
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Error(w, `{"code":401,"message":"no auth"}`, http.StatusUnauthorized)
	}))
	defer server.Close()
	t.Setenv("PEZMAX_BASE_URL", server.URL)
	code, _, stderr := execute(t, []string{"download", "file-1001", "--out", dir}, "")
	if code != 3 || !strings.Contains(stderr, "AUTH_REQUIRED") {
		t.Fatalf("expected auth requirement, code=%d stderr=%s", code, stderr)
	}
	if requests.Load() != 0 {
		t.Fatalf("download without a token should not make a request")
	}

	t.Setenv("PEZMAX_TOKEN", "test-token")
	content := []byte("first exam paper")
	hash := sha256.Sum256(content)
	server.Close()
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch r.URL.Path {
		case "/datum/file/1001":
			_, _ = io.WriteString(w, `{"code":0,"data":{"fileId":1001,"fileName":"高数/期末?真题.pdf","fileFormat":"pdf","fileSize":16}}`)
		case "/datum/download/file":
			if r.Header.Get("Authorization") != "Bearer test-token" {
				t.Errorf("missing bearer header")
			}
			if r.URL.Query().Get("fileId") != "1001" {
				t.Errorf("unexpected file id: %s", r.URL.Query().Get("fileId"))
			}
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = w.Write(content)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("PEZMAX_BASE_URL", server.URL)
	code, stdout, stderr := execute(t, []string{"download", "file-1001", "--out", dir}, "")
	if code != 0 || stderr != "" {
		t.Fatalf("download failed code=%d stderr=%s", code, stderr)
	}
	result := decodeObject(t, stdout)
	path, _ := result["path"].(string)
	if result["ok"] != true || result["alreadyPresent"] != false || result["bytes"] != float64(len(content)) || result["sha256"] != hex.EncodeToString(hash[:]) {
		t.Fatalf("unexpected download result: %v", result)
	}
	if base := filepath.Base(path); !strings.HasPrefix(base, "file-1001-") || filepath.Ext(base) != ".pdf" {
		t.Fatalf("unexpected safe filename: %s", base)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != string(content) {
		t.Fatalf("downloaded bytes differ: %v", err)
	}
	if strings.Contains(stdout, "test-token") || strings.Contains(stderr, "test-token") {
		t.Fatalf("token leaked into output")
	}

	code, stdout, stderr = execute(t, []string{"download", "file-1001", "--out", dir}, "")
	if code != 0 || stderr != "" {
		t.Fatalf("idempotent download failed: code=%d stderr=%s", code, stderr)
	}
	if decodeObject(t, stdout)["alreadyPresent"] != true {
		t.Fatalf("expected alreadyPresent on repeated identical download: %s", stdout)
	}

	content = []byte("different exam content")
	code, _, stderr = execute(t, []string{"download", "file-1001", "--out", dir}, "")
	if code != 5 || !strings.Contains(stderr, "DEST_EXISTS") {
		t.Fatalf("expected overwrite refusal, code=%d stderr=%s", code, stderr)
	}
	code, stdout, stderr = execute(t, []string{"download", "file-1001", "--out", dir, "--force"}, "")
	if code != 0 || stderr != "" {
		t.Fatalf("forced download failed: code=%d stderr=%s", code, stderr)
	}
	if decodeObject(t, stdout)["alreadyPresent"] != false {
		t.Fatalf("forced download should report replacement: %s", stdout)
	}
	data, _ = os.ReadFile(path)
	if string(data) != string(content) {
		t.Fatalf("forced download did not replace content")
	}
}

func TestAuthLoginStoresSessionWithoutPrintingTokenAndStatusVerifiesIt(t *testing.T) {
	dir := testEnvironment(t)
	configPath := filepath.Join(dir, "config.json")
	var getInfoCalls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/datum/user/captchaImage":
			_, _ = io.WriteString(w, `{"code":0,"data":{"captchaEnabled":false,"uuid":"","img":""}}`)
		case "/datum/user/login":
			if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
				t.Errorf("unexpected login request")
			}
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["username"] != "student" || body["password"] != "secret-password" {
				t.Errorf("unexpected credentials sent: %v", body)
			}
			_, _ = io.WriteString(w, `{"code":0,"data":{"token":"session-123","expiresAt":12345}}`)
		case "/datum/user/getInfo":
			getInfoCalls++
			if r.Header.Get("Authorization") != "Bearer session-123" {
				t.Errorf("bad status authorization")
			}
			_, _ = io.WriteString(w, `{"code":0,"data":{"user":{"userId":77,"userName":"student"},"roles":[],"permissions":[]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	code, stdout, stderr := execute(t, []string{"--base-url", server.URL, "auth", "login", "--username", "student"}, "secret-password\n")
	if code != 0 || stderr == "" {
		t.Fatalf("login failed code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	if strings.Contains(stdout, "session-123") || strings.Contains(stderr, "secret-password") || strings.Contains(stdout, "secret-password") {
		t.Fatalf("login output leaked a secret")
	}
	result := decodeObject(t, stdout)
	if result["loggedIn"] != true || result["username"] != "student" {
		t.Fatalf("unexpected login result: %v", result)
	}
	cfgBytes, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("config not written: %v", err)
	}
	cfg, _ := readFileConfig(configPath)
	if cfg.BaseURL != server.URL || cfg.Token != "session-123" || cfg.ExpiresAt != 12345 {
		t.Fatalf("config was not saved correctly: %+v", cfg)
	}
	if strings.Contains(string(cfgBytes), "secret-password") {
		t.Fatalf("config must not contain the password")
	}

	t.Setenv("PEZMAX_CONFIG", configPath)
	code, stdout, stderr = execute(t, []string{"auth", "status"}, "")
	if code != 0 || stderr != "" {
		t.Fatalf("status failed code=%d stderr=%s", code, stderr)
	}
	status := decodeObject(t, stdout)
	if status["authenticated"] != true || getInfoCalls != 1 {
		t.Fatalf("unexpected status: %v (calls=%d)", status, getInfoCalls)
	}
	user, _ := status["user"].(map[string]any)
	if user["userName"] != "student" {
		t.Fatalf("unexpected user in status: %v", user)
	}
	if strings.Contains(stdout, "session-123") {
		t.Fatalf("status output leaked token")
	}
}

func TestNormalizeBaseURLRejectsCredentialsAndQuery(t *testing.T) {
	valid, err := normalizeBaseURL(" HTTPS://example.test/prefix/// ")
	if err != nil || valid != "https://example.test/prefix" {
		t.Fatalf("unexpected normalization %q %v", valid, err)
	}
	for _, value := range []string{"ftp://example.test", "https://user:pass@example.test", "https://example.test/?a=1", "https://example.test/#x", ""} {
		if _, err := normalizeBaseURL(value); err == nil {
			t.Fatalf("expected invalid base URL: %q", value)
		}
	}
}

func TestDownloadFilenameSanitizesUnsafeTitle(t *testing.T) {
	name, err := downloadFileName(Resource{ResourceID: "file-7", Title: "第一套/高数:期末?卷*<>|", Format: "PDF"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(name, "file-7-") || !strings.HasSuffix(name, ".pdf") {
		t.Fatalf("unexpected name: %q", name)
	}
	for _, forbidden := range []string{"/", "\\", ":", "?", "*", "<", ">", "|"} {
		if strings.Contains(name, forbidden) {
			t.Fatalf("filename still has %q: %q", forbidden, name)
		}
	}
}
