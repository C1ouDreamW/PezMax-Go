package bookmark

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/GoAdminGroup/go-admin/modules/db"
	"github.com/gin-gonic/gin"
)

type paginationTestConn struct {
	db.Connection
	err        error
	queryCount int
	lastSelect []interface{}
}

func (c *paginationTestConn) Query(query string, args ...interface{}) ([]map[string]interface{}, error) {
	c.queryCount++
	if c.err != nil {
		return nil, c.err
	}
	if strings.Contains(query, "count(*)") {
		return []map[string]interface{}{{"count": int64(1)}}, nil
	}
	if strings.Contains(query, "LIMIT ? OFFSET ?") {
		c.lastSelect = append([]interface{}{}, args...)
	}
	return nil, nil
}

func paginationTestEngine(t *testing.T, conn *paginationTestConn, path string) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.GET(path, (&handler{repo: newRepository(conn)}).list)
	return engine
}

func TestListPaginationExtremePageRejected(t *testing.T) {
	conn := &paginationTestConn{}
	engine := paginationTestEngine(t, conn, "/bookmarks")
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/bookmarks?page=9223372036854775807&pageSize=100", nil))
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400, body = %s", recorder.Code, recorder.Body.String())
	}
	if conn.queryCount != 0 {
		t.Fatalf("invalid pagination reached database: %d queries", conn.queryCount)
	}
	if body := recorder.Body.String(); strings.Contains(body, "pq:") || strings.Contains(body, "OFFSET must not be negative") {
		t.Fatalf("response leaks database error: %s", body)
	}
}

func TestListPaginationNormalPageAndGenericError(t *testing.T) {
	conn := &paginationTestConn{}
	engine := paginationTestEngine(t, conn, "/bookmarks")
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/bookmarks?page=2&pageSize=10", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body = %s", recorder.Code, recorder.Body.String())
	}
	if len(conn.lastSelect) < 2 || conn.lastSelect[len(conn.lastSelect)-2] != 10 || conn.lastSelect[len(conn.lastSelect)-1] != 10 {
		t.Fatalf("limit/offset args = %#v, want [10, 10]", conn.lastSelect)
	}

	leak := "pq: OFFSET must not be negative"
	conn.err = errors.New(leak)
	recorder = httptest.NewRecorder()
	engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/bookmarks?page=1&pageSize=20", nil))
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500, body = %s", recorder.Code, recorder.Body.String())
	}
	if body := recorder.Body.String(); strings.Contains(body, "pq:") || strings.Contains(body, "OFFSET") || strings.Contains(body, "negative") {
		t.Fatalf("response leaks database error: %s", body)
	}

	recorder = httptest.NewRecorder()
	engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/bookmarks?stats=1&page=1&pageSize=20", nil))
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("stats status = %d, want 500, body = %s", recorder.Code, recorder.Body.String())
	}
	if body := recorder.Body.String(); strings.Contains(body, "pq:") || strings.Contains(body, "OFFSET") || strings.Contains(body, "negative") {
		t.Fatalf("stats response leaks database error: %s", body)
	}
}
