package kadmin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

const expectedSecurityCSP = "default-src 'none'; frame-ancestors 'none'; base-uri 'none'"

func ginTestContext(recorder *httptest.ResponseRecorder, request *http.Request) *gin.Context {
	context, _ := gin.CreateTestContext(recorder)
	context.Request = request
	return context
}

func assertSecurityHeaders(t *testing.T, recorder *httptest.ResponseRecorder) {
	t.Helper()
	want := map[string]string{
		"X-Content-Type-Options":  "nosniff",
		"X-Frame-Options":         "DENY",
		"Referrer-Policy":         "no-referrer",
		"Content-Security-Policy": expectedSecurityCSP,
	}
	for name, value := range want {
		if got := recorder.Header().Get(name); got != value {
			t.Fatalf("%s = %q, want %q", name, got, value)
		}
	}
}

func assertHasVaryOrigin(t *testing.T, recorder *httptest.ResponseRecorder) {
	t.Helper()
	for _, value := range recorder.Header().Values("Vary") {
		for _, field := range strings.Split(value, ",") {
			if strings.EqualFold(strings.TrimSpace(field), "Origin") {
				return
			}
		}
	}
	t.Fatalf("Vary: Origin missing; Vary values = %v", recorder.Header().Values("Vary"))
}

func TestTokenFromRequestOnlyAcceptsHeaderSources(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name    string
		target  string
		headers map[string]string
		want    string
	}{
		{name: "bearer", target: "/", headers: map[string]string{"Authorization": "Bearer header-token"}, want: "header-token"},
		{name: "lowercase bearer", target: "/", headers: map[string]string{"Authorization": "bearer header-token"}, want: "header-token"},
		{name: "access token header", target: "/", headers: map[string]string{"Access-Token": "access-token"}, want: "access-token"},
		{name: "x access token header", target: "/", headers: map[string]string{"X-Access-Token": "x-access-token"}, want: "x-access-token"},
		{name: "query token rejected", target: "/api/auth/codes?token=query-token", headers: nil, want: ""},
		{name: "query token ignored when header present", target: "/api/auth/codes?token=query-token", headers: map[string]string{"Authorization": "Bearer header-token"}, want: "header-token"},
		{name: "non-bearer authorization rejected", target: "/", headers: map[string]string{"Authorization": "Basic header-token"}, want: ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, test.target, nil)
			for key, value := range test.headers {
				request.Header.Set(key, value)
			}
			context := ginTestContext(recorder, request)
			if got := tokenFromRequest(context); got != test.want {
				t.Fatalf("tokenFromRequest = %q, want %q", got, test.want)
			}
		})
	}
}

func TestRefreshTokenFromRequestOnlyAcceptsPostJSONBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name        string
		method      string
		target      string
		contentType string
		body        string
		want        string
	}{
		{name: "post json body", method: http.MethodPost, target: "/api/auth/refresh", contentType: "application/json", body: `{"refreshToken":"body-token"}`, want: "body-token"},
		{name: "post json body wins over query", method: http.MethodPost, target: "/api/auth/refresh?refreshToken=query-token", contentType: "application/json", body: `{"refreshToken":"body-token"}`, want: "body-token"},
		{name: "post query rejected", method: http.MethodPost, target: "/api/auth/refresh?refreshToken=query-token", contentType: "application/json", body: "", want: ""},
		{name: "get body rejected", method: http.MethodGet, target: "/api/auth/refresh", contentType: "application/json", body: `{"refreshToken":"body-token"}`, want: ""},
		{name: "post form rejected", method: http.MethodPost, target: "/api/auth/refresh", contentType: "application/x-www-form-urlencoded", body: "refreshToken=form-token", want: ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(test.method, test.target, strings.NewReader(test.body))
			if test.contentType != "" {
				request.Header.Set("Content-Type", test.contentType)
			}
			context := ginTestContext(recorder, request)
			if got := refreshTokenFromRequest(context); got != test.want {
				t.Fatalf("refreshTokenFromRequest = %q, want %q", got, test.want)
			}
		})
	}
}

func TestAuthEndpointsRejectQuerySuppliedTokens(t *testing.T) {
	gin.SetMode(gin.TestMode)
	redis := newFakeSecurityRedis()
	auth := newTestAuthService(redis)
	store := &Store{auth: auth, conn: newFakeDatumDB()}
	engine := gin.New()
	engine.GET("/api/auth/codes", store.requireAuth(), func(c *gin.Context) {
		success(c, true)
	})
	engine.POST("/api/auth/refresh", store.refreshToken)

	pair, err := auth.issueTokenPair(7)
	if err != nil {
		t.Fatalf("issue pair: %v", err)
	}

	codesResponse := httptest.NewRecorder()
	codesRequest := httptest.NewRequest(http.MethodGet, "/api/auth/codes?token="+pair.AccessToken, nil)
	engine.ServeHTTP(codesResponse, codesRequest)
	if codesResponse.Code != http.StatusUnauthorized {
		t.Fatalf("query access token status = %d, want 401; body = %s", codesResponse.Code, codesResponse.Body.String())
	}

	refreshResponse := httptest.NewRecorder()
	refreshRequest := httptest.NewRequest(http.MethodPost, "/api/auth/refresh?refreshToken="+pair.RefreshToken, nil)
	refreshRequest.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(refreshResponse, refreshRequest)
	if refreshResponse.Code != http.StatusUnauthorized {
		t.Fatalf("query refresh token status = %d, want 401; body = %s", refreshResponse.Code, refreshResponse.Body.String())
	}
	if userID, sessionID, err := auth.consumeSessionRefreshToken(pair.RefreshToken); err != nil || userID != 7 || sessionID != pair.SessionID {
		t.Fatalf("query refresh request unexpectedly consumed the body-channel token: (%d, %q, %v)", userID, sessionID, err)
	}
}

func TestDatumGetInfoRejectsQuerySuppliedToken(t *testing.T) {
	store, db := newDatumAuthStore(t, nil)
	seedDatumUser(t, db, "alice", "secret5", "1", false)
	engine := datumEngine(t, store)
	token := profileLogin(t, store, engine, "alice", "secret5", "cap-query")

	response := datumJSON(t, engine, http.MethodGet, "/datum/user/getInfo?token="+token, "", nil)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("query datum token status = %d, want 401; body = %s", response.Code, response.Body.String())
	}
}

func TestCORSOnlyAllowsConfiguredOriginsAndPreflight(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("KADMIN_CORS_ALLOWED_ORIGINS", "https://admin.example.com")
	engine := gin.New()
	engine.Use(SecurityHeadersMiddleware(), cors())
	engine.OPTIONS("/api/*path", func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})
	engine.GET("/api/ping", func(c *gin.Context) {
		success(c, gin.H{"ok": true})
	})
	engine.GET("/datum/ping", func(c *gin.Context) {
		success(c, gin.H{"datum": true})
	})

	allowed := httptest.NewRecorder()
	allowedRequest := httptest.NewRequest(http.MethodGet, "/api/ping", nil)
	allowedRequest.Header.Set("Origin", "https://admin.example.com")
	engine.ServeHTTP(allowed, allowedRequest)
	if allowed.Code != http.StatusOK {
		t.Fatalf("allowed origin status = %d body = %s", allowed.Code, allowed.Body.String())
	}
	if got := allowed.Header().Get("Access-Control-Allow-Origin"); got != "https://admin.example.com" {
		t.Fatalf("allowed ACAO = %q", got)
	}
	if got := allowed.Header().Get("Access-Control-Allow-Credentials"); got != "true" {
		t.Fatalf("allowed credentials = %q, want true", got)
	}
	if !strings.Contains(allowed.Header().Get("Access-Control-Allow-Headers"), "Authorization") {
		t.Fatalf("allowed headers missing Authorization: %q", allowed.Header().Get("Access-Control-Allow-Headers"))
	}
	if !strings.Contains(allowed.Header().Get("Access-Control-Allow-Methods"), http.MethodPost) {
		t.Fatalf("allowed methods missing POST: %q", allowed.Header().Get("Access-Control-Allow-Methods"))
	}
	assertHasVaryOrigin(t, allowed)
	assertSecurityHeaders(t, allowed)
	var allowedBody struct {
		Code int            `json:"code"`
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(allowed.Body.Bytes(), &allowedBody); err != nil || allowedBody.Code != 0 || allowedBody.Data["ok"] != true {
		t.Fatalf("allowed JSON body changed: %s (err=%v)", allowed.Body.String(), err)
	}

	for _, origin := range []string{"https://evil.example", "null", "https://admin.example.com/"} {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/api/ping", nil)
		request.Header.Set("Origin", origin)
		engine.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("origin %q status = %d", origin, recorder.Code)
		}
		for _, headerName := range []string{
			"Access-Control-Allow-Origin",
			"Access-Control-Allow-Credentials",
			"Access-Control-Allow-Headers",
			"Access-Control-Allow-Methods",
		} {
			if got := recorder.Header().Get(headerName); got != "" {
				t.Fatalf("origin %q unexpectedly received %s: %q", origin, headerName, got)
			}
		}
		assertHasVaryOrigin(t, recorder)
		assertSecurityHeaders(t, recorder)
	}

	preflightAllowed := httptest.NewRecorder()
	preflightRequest := httptest.NewRequest(http.MethodOptions, "/api/ping", nil)
	preflightRequest.Header.Set("Origin", "https://admin.example.com")
	preflightRequest.Header.Set("Access-Control-Request-Method", http.MethodPost)
	engine.ServeHTTP(preflightAllowed, preflightRequest)
	if preflightAllowed.Code != http.StatusNoContent {
		t.Fatalf("allowed preflight status = %d, want 204", preflightAllowed.Code)
	}
	if got := preflightAllowed.Header().Get("Access-Control-Allow-Origin"); got != "https://admin.example.com" {
		t.Fatalf("preflight allowed ACAO = %q", got)
	}
	if got := preflightAllowed.Header().Get("Access-Control-Allow-Credentials"); got != "true" {
		t.Fatalf("preflight allowed credentials = %q", got)
	}
	if !strings.Contains(preflightAllowed.Header().Get("Access-Control-Allow-Headers"), "Authorization") {
		t.Fatalf("preflight allowed headers missing Authorization: %q", preflightAllowed.Header().Get("Access-Control-Allow-Headers"))
	}
	assertHasVaryOrigin(t, preflightAllowed)

	preflightDisallowed := httptest.NewRecorder()
	disallowedRequest := httptest.NewRequest(http.MethodOptions, "/api/ping", nil)
	disallowedRequest.Header.Set("Origin", "https://evil.example")
	engine.ServeHTTP(preflightDisallowed, disallowedRequest)
	if preflightDisallowed.Code != http.StatusNoContent {
		t.Fatalf("disallowed preflight status = %d, want 204", preflightDisallowed.Code)
	}
	for _, headerName := range []string{
		"Access-Control-Allow-Origin",
		"Access-Control-Allow-Credentials",
		"Access-Control-Allow-Headers",
		"Access-Control-Allow-Methods",
	} {
		if got := preflightDisallowed.Header().Get(headerName); got != "" {
			t.Fatalf("disallowed preflight unexpectedly received %s: %q", headerName, got)
		}
	}
	assertHasVaryOrigin(t, preflightDisallowed)

	datumResponse := httptest.NewRecorder()
	datumRequest := httptest.NewRequest(http.MethodGet, "/datum/ping", nil)
	datumRequest.Header.Set("Origin", "https://admin.example.com")
	engine.ServeHTTP(datumResponse, datumRequest)
	if datumResponse.Code != http.StatusOK || datumResponse.Header().Get("Access-Control-Allow-Origin") != "https://admin.example.com" {
		t.Fatalf("datum CORS response = status %d header %q", datumResponse.Code, datumResponse.Header().Get("Access-Control-Allow-Origin"))
	}
	assertHasVaryOrigin(t, datumResponse)
	assertSecurityHeaders(t, datumResponse)
}

func TestCORSDefaultAllowlistKeepsLocalAdminOrigins(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("KADMIN_CORS_ALLOWED_ORIGINS", "")
	engine := gin.New()
	engine.Use(cors())
	engine.GET("/api/ping", func(c *gin.Context) {
		success(c, gin.H{"ok": true})
	})

	allowed := httptest.NewRecorder()
	allowedRequest := httptest.NewRequest(http.MethodGet, "/api/ping", nil)
	allowedRequest.Header.Set("Origin", "http://127.0.0.1:18088")
	engine.ServeHTTP(allowed, allowedRequest)
	if got := allowed.Header().Get("Access-Control-Allow-Origin"); got != "http://127.0.0.1:18088" {
		t.Fatalf("default local ACAO = %q", got)
	}
	assertHasVaryOrigin(t, allowed)

	for _, origin := range []string{"http://localhost:9999", "null"} {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/api/ping", nil)
		request.Header.Set("Origin", origin)
		engine.ServeHTTP(recorder, request)
		if got := recorder.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Fatalf("origin %q must not be allowed by default; ACAO = %q", origin, got)
		}
		if got := recorder.Header().Get("Access-Control-Allow-Credentials"); got != "" {
			t.Fatalf("origin %q unexpectedly received credentials header %q", origin, got)
		}
		assertHasVaryOrigin(t, recorder)
	}
}

func TestCORSAllowsPackagedDesktopPreviewOriginOnlyForElectron(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(cors())
	engine.GET("/datum/ping", func(c *gin.Context) {
		success(c, gin.H{"desktop": true})
	})
	electronUA := "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/136.0.0.0 Electron/37.2.0 Safari/537.36"
	for _, origin := range []string{"null", "file://"} {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/datum/ping", nil)
		request.Header.Set("Origin", origin)
		request.Header.Set("User-Agent", electronUA)
		engine.ServeHTTP(recorder, request)
		if got := recorder.Header().Get("Access-Control-Allow-Origin"); got != origin {
			t.Fatalf("Electron origin %q ACAO = %q", origin, got)
		}
		if got := recorder.Header().Get("Access-Control-Allow-Credentials"); got != "true" {
			t.Fatalf("Electron origin %q credentials = %q", origin, got)
		}
		assertHasVaryOrigin(t, recorder)
	}
	for _, origin := range []string{"null", "file://"} {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/datum/ping", nil)
		request.Header.Set("Origin", origin)
		request.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0) Chrome/136.0.0.0 Safari/537.36")
		engine.ServeHTTP(recorder, request)
		if got := recorder.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Fatalf("browser origin %q must not be allowed; ACAO = %q", origin, got)
		}
	}
}

func TestSecurityHeadersKeepDesktopFramedPreviewEmbeddable(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(SecurityHeadersMiddleware())
	for _, path := range []string{"/datum/ebook/content", "/datum/file/content", "/datum/knowledge/content"} {
		engine.GET(path, func(c *gin.Context) {
			c.Header("Content-Security-Policy", datumPreviewCSP)
			c.Header("X-Content-Type-Options", "nosniff")
			c.Status(http.StatusOK)
		})
	}
	for _, path := range []string{"/datum/ebook/content", "/datum/file/content", "/datum/knowledge/content"} {
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		if got := recorder.Header().Get("X-Frame-Options"); got != "" {
			t.Fatalf("%s X-Frame-Options = %q, must not block the Electron iframe", path, got)
		}
		if got := recorder.Header().Get("Content-Security-Policy"); got != datumPreviewCSP {
			t.Fatalf("%s Content-Security-Policy = %q, want handler CSP", path, got)
		}
		if got := recorder.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("%s X-Content-Type-Options = %q", path, got)
		}
	}
}

func TestSecurityHeadersApplyToAPIAndDatumJSONWithoutChangingBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(SecurityHeadersMiddleware())
	engine.GET("/api/json", func(c *gin.Context) {
		success(c, gin.H{"value": "unchanged"})
	})
	engine.GET("/datum/json", func(c *gin.Context) {
		fail(c, http.StatusUnauthorized, "denied")
	})

	for _, test := range []struct {
		path       string
		status     int
		bodyNeedle string
	}{
		{path: "/api/json", status: http.StatusOK, bodyNeedle: `"value":"unchanged"`},
		{path: "/datum/json", status: http.StatusUnauthorized, bodyNeedle: `"message":"denied"`},
	} {
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, test.path, nil))
		if recorder.Code != test.status {
			t.Fatalf("%s status = %d, want %d", test.path, recorder.Code, test.status)
		}
		assertSecurityHeaders(t, recorder)
		var decoded map[string]any
		if err := json.Unmarshal(recorder.Body.Bytes(), &decoded); err != nil {
			t.Fatalf("%s body is not valid JSON after middleware: %s (%v)", test.path, recorder.Body.String(), err)
		}
		if !strings.Contains(recorder.Body.String(), test.bodyNeedle) {
			t.Fatalf("%s JSON body changed: %s", test.path, recorder.Body.String())
		}
		if contentType := recorder.Header().Get("Content-Type"); !strings.Contains(contentType, "application/json") {
			t.Fatalf("%s Content-Type = %q, want application/json", test.path, contentType)
		}
	}
}

func TestUploadsStaticServesFilesOnlyAndAddsSecurityHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "alpha.pdf"), []byte("pdf-fixture"), 0o644); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(root, "nested")
	if err := os.Mkdir(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "file.txt"), []byte("nested-fixture"), 0o644); err != nil {
		t.Fatal(err)
	}

	engine := gin.New()
	RegisterUploadsStatic(engine, root, func(c *gin.Context) {
		c.Header("X-Upload-Middleware", "applied")
		c.Next()
	})

	notFoundPaths := []string{
		"/uploads",
		"/uploads/",
		"/uploads/nested",
		"/uploads/nested/",
		"/uploads/missing.txt",
	}
	for _, path := range notFoundPaths {
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		if recorder.Code != http.StatusNotFound {
			t.Fatalf("%s status = %d, want 404; body = %s", path, recorder.Code, recorder.Body.String())
		}
		assertSecurityHeaders(t, recorder)
		if got := recorder.Header().Get("X-Upload-Middleware"); got != "applied" {
			t.Fatalf("%s upload middleware = %q", path, got)
		}
	}

	for _, test := range []struct {
		path string
		body string
	}{
		{path: "/uploads/alpha.pdf", body: "pdf-fixture"},
		{path: "/uploads/nested/file.txt", body: "nested-fixture"},
	} {
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, test.path, nil))
		if recorder.Code != http.StatusOK {
			t.Fatalf("%s status = %d, want 200; body = %s", test.path, recorder.Code, recorder.Body.String())
		}
		if recorder.Body.String() != test.body {
			t.Fatalf("%s body = %q, want %q", test.path, recorder.Body.String(), test.body)
		}
		assertSecurityHeaders(t, recorder)
		if got := recorder.Header().Get("X-Upload-Middleware"); got != "applied" {
			t.Fatalf("%s upload middleware = %q", test.path, got)
		}
	}

	head := httptest.NewRecorder()
	engine.ServeHTTP(head, httptest.NewRequest(http.MethodHead, "/uploads/alpha.pdf", nil))
	if head.Code != http.StatusOK {
		t.Fatalf("HEAD /uploads/alpha.pdf status = %d, want 200", head.Code)
	}
	assertSecurityHeaders(t, head)

	pathCases := []struct {
		input string
		want  string
		ok    bool
	}{
		{input: "/alpha.pdf", want: "alpha.pdf", ok: true},
		{input: "alpha.pdf", want: "alpha.pdf", ok: true},
		{input: "/nested/file.txt", want: "nested/file.txt", ok: true},
		{input: "", ok: false},
		{input: "/", ok: false},
		{input: "/../secret.txt", ok: false},
		{input: "/nested/../alpha.pdf", ok: false},
		{input: "/nested//file.txt", ok: false},
		{input: "/nested\\file.txt", ok: false},
		{input: "/./alpha.pdf", ok: false},
		{input: "/nested/", ok: false},
	}
	for _, test := range pathCases {
		got, ok := safeUploadsRelativePath(test.input)
		if ok != test.ok || (test.ok && got != test.want) {
			t.Fatalf("safeUploadsRelativePath(%q) = (%q, %v), want (%q, %v)", test.input, got, ok, test.want, test.ok)
		}
	}
}
