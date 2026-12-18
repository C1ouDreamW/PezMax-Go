package files

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/GoAdminGroup/go-admin/internal/kadmin/platform/storage"
	"github.com/gin-gonic/gin"
)

func passMiddleware(c *gin.Context) {
	c.Next()
}

func passPermission(...string) gin.HandlerFunc {
	return passMiddleware
}

func testDependencies() Dependencies {
	return Dependencies{
		RequireAuth:       passMiddleware,
		RequireAdmin:      passMiddleware,
		RequirePermission: passPermission,
	}
}

func TestRegisterExistingUploadRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	Register(engine.Group("/api"), testDependencies())

	wanted := map[string]bool{
		"GET /api/uploads/*path": false,
		"POST /api/users/avatar": false,
	}
	for _, route := range engine.Routes() {
		key := route.Method + " " + route.Path
		if _, exists := wanted[key]; exists {
			wanted[key] = true
		}
	}
	for route, registered := range wanted {
		if !registered {
			t.Fatalf("route %s was not registered", route)
		}
	}
}

func TestRegisterManagedFileRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	Register(engine.Group("/api"), testDependencies())

	wanted := map[string]bool{
		"DELETE /api/files/:id":      false,
		"GET /api/files/:id":         false,
		"GET /api/files/:id/content": false,
		"POST /api/files":            false,
	}
	for _, route := range engine.Routes() {
		key := route.Method + " " + route.Path
		if _, exists := wanted[key]; exists {
			wanted[key] = true
		}
	}
	for route, registered := range wanted {
		if !registered {
			t.Fatalf("route %s was not registered", route)
		}
	}
}

func TestManagedFileRoutesReturn401WithoutToken(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	dependencies := testDependencies()
	dependencies.RequireAuth = func(c *gin.Context) {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": http.StatusUnauthorized})
	}
	Register(engine.Group("/api"), dependencies)
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/files", nil)

	engine.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d; body=%s", recorder.Code, http.StatusUnauthorized, recorder.Body.String())
	}
}

func TestAPIUploadURLEscapesObjectKeySegments(t *testing.T) {
	actual := apiUploadURL("avatars/20260725/avatar name.png")
	want := "/api/uploads/avatars/20260725/avatar%20name.png"
	if actual != want {
		t.Fatalf("apiUploadURL() = %q, want %q", actual, want)
	}
}

type uploadRouteStore struct {
	key         string
	body        []byte
	contentType string
	openCalls   int
}

func (s *uploadRouteStore) Put(context.Context, string, io.Reader, int64, string) error {
	return errors.New("put not implemented in test store")
}

func (s *uploadRouteStore) Open(_ context.Context, objectKey string) (io.ReadCloser, storage.ObjectInfo, error) {
	s.openCalls++
	if objectKey != s.key {
		return nil, storage.ObjectInfo{}, os.ErrNotExist
	}
	return io.NopCloser(bytes.NewReader(s.body)), storage.ObjectInfo{
		ContentType: s.contentType,
		Size:        int64(len(s.body)),
	}, nil
}

func (s *uploadRouteStore) Delete(context.Context, string) error { return nil }

func newUploadRouteEngine(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	Register(engine.Group("/api"), testDependencies())
	return engine
}

func getUploadRoute(engine *gin.Engine, path string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, path, nil)
	engine.ServeHTTP(recorder, request)
	return recorder
}

func assertPublicUploadHeaders(t *testing.T, recorder *httptest.ResponseRecorder, wantType string) {
	t.Helper()
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("Content-Type"); got != wantType {
		t.Fatalf("Content-Type = %q, want %q", got, wantType)
	}
	if got := recorder.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := recorder.Header().Get("Content-Security-Policy"); got != publicUploadCSP {
		t.Fatalf("Content-Security-Policy = %q, want %q", got, publicUploadCSP)
	}
	if got := recorder.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Fatalf("Cache-Control = %q", got)
	}
}

func TestServeUploadedFilePublicImagesIgnoreStoredContentType(t *testing.T) {
	engine := newUploadRouteEngine(t)
	original := newUploadFileService
	t.Cleanup(func() { newUploadFileService = original })

	for _, test := range []struct {
		name, objectKey, wantType string
	}{
		{"avatar", "avatars/20260725/avatar.png", "image/png"},
		{"bookmark cover", "bookmarks/401/20260725/cover.webp", "image/webp"},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := &uploadRouteStore{
				key:         test.objectKey,
				body:        []byte("<script>alert(1)</script>"),
				contentType: "text/html; charset=utf-8",
			}
			newUploadFileService = func() *fileService {
				return &fileService{local: storage.NewLocal(t.TempDir()), remote: store}
			}
			recorder := getUploadRoute(engine, "/api/uploads/"+test.objectKey)
			assertPublicUploadHeaders(t, recorder, test.wantType)
			if store.openCalls != 1 {
				t.Fatalf("open calls = %d, want 1", store.openCalls)
			}
			if recorder.Body.String() != string(store.body) {
				t.Fatalf("body = %q", recorder.Body.String())
			}
		})
	}
}

func TestServeUploadedFileRejectsKeysOutsidePublicPrefixes(t *testing.T) {
	engine := newUploadRouteEngine(t)
	original := newUploadFileService
	t.Cleanup(func() { newUploadFileService = original })

	denied := []string{
		"ebook/编程/book.pdf",
		"ebook/编程/book.png",
		"高数/QLU/期末/2025/试卷.pdf",
		"高数/QLU/期末/2025/试卷.png",
		"高数/QLU/期末/2025/notes.md",
		"高数/QLU/期末/2025/notes.txt",
		"attachments/2026/07/25/report.pdf",
		"editor-images/2026/07/25/photo.png",
		"avatars/20260725/evil.html",
		"avatars/datum/20260725/evil.svg",
		"bookmarks/401/20260725/cover.svg",
		"avatars/20260725/evil.txt",
		"attrs/20260725/avatar.png",
		"avatars",
	}
	for _, objectKey := range denied {
		t.Run(objectKey, func(t *testing.T) {
			store := &uploadRouteStore{
				key:         objectKey,
				body:        []byte("<html><script>alert(1)</script></html>"),
				contentType: "image/png",
			}
			newUploadFileService = func() *fileService {
				return &fileService{local: storage.NewLocal(t.TempDir()), remote: store}
			}
			recorder := getUploadRoute(engine, "/api/uploads/"+objectKey)
			if recorder.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want 404; body=%s", recorder.Code, recorder.Body.String())
			}
			if store.openCalls != 0 {
				t.Fatalf("non-public key reached storage (%d opens)", store.openCalls)
			}
		})
	}
}

func TestServeUploadedFileRejectsPathTraversal(t *testing.T) {
	engine := newUploadRouteEngine(t)
	original := newUploadFileService
	t.Cleanup(func() { newUploadFileService = original })

	for _, path := range []string{
		"/api/uploads/avatars/../ebook/编程/book.pdf",
		"/api/uploads/bookmarks/../attachments/report.png",
		"/api/uploads/%2e%2e/ebook/book.pdf",
		"/api/uploads/avatars/%2e%2e%20/ebook/notes.png",
		"/api/uploads/avatars/a%00b.png",
	} {
		t.Run(path, func(t *testing.T) {
			store := &uploadRouteStore{body: []byte("x"), contentType: "image/png"}
			newUploadFileService = func() *fileService {
				return &fileService{local: storage.NewLocal(t.TempDir()), remote: store}
			}
			recorder := getUploadRoute(engine, path)
			if recorder.Code == http.StatusOK {
				t.Fatalf("traversal path served with 200: %s", path)
			}
			if store.openCalls != 0 {
				t.Fatalf("traversal path reached storage (%d opens)", store.openCalls)
			}
		})
	}
}

func TestServeUploadedFileLocalFilesGetSafeImageHeaders(t *testing.T) {
	engine := newUploadRouteEngine(t)
	original := newUploadFileService
	t.Cleanup(func() { newUploadFileService = original })

	localRoot := t.TempDir()
	for _, rel := range []string{
		"avatars/20260725/avatar.png",
		"avatars/datum/20260725/datum-avatar.png",
		"bookmarks/401/20260725/cover.png",
		"avatars/20260725/evil.html",
		"bookmarks/401/20260725/cover.svg",
	} {
		target := filepath.Join(localRoot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte("<script>alert(1)</script>"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	newUploadFileService = func() *fileService {
		return &fileService{local: storage.NewLocal(localRoot)}
	}

	recorder := getUploadRoute(engine, "/api/uploads/avatars/20260725/avatar.png")
	assertPublicUploadHeaders(t, recorder, "image/png")
	if !strings.Contains(recorder.Body.String(), "<script>") {
		t.Fatalf("unexpected avatar body: %q", recorder.Body.String())
	}
	recorder = getUploadRoute(engine, "/api/uploads/avatars/datum/20260725/datum-avatar.png")
	assertPublicUploadHeaders(t, recorder, "image/png")

	for _, rel := range []string{
		"avatars/20260725/evil.html",
		"bookmarks/401/20260725/cover.svg",
	} {
		recorder = getUploadRoute(engine, "/api/uploads/"+rel)
		if recorder.Code != http.StatusNotFound {
			t.Fatalf("%s status = %d, want 404", rel, recorder.Code)
		}
	}
}
