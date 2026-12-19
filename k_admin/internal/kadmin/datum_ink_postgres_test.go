package kadmin

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/GoAdminGroup/go-admin/internal/kadmin/modules/datum"
	"github.com/GoAdminGroup/go-admin/modules/db"
	"github.com/gin-gonic/gin"
	_ "github.com/lib/pq"
)

// 仅由此测试文件使用：复用 db.Connection 的接口，让 handler 真跑 lib/pq。
// X-Test-User 只替代会话中间件写入的 datum_user_id；Bearer/封禁流程由现有 handler 单测覆盖。
type inkHTTPTestDB struct {
	db.Connection
	database *sql.DB
}

func (c *inkHTTPTestDB) Exec(query string, args ...interface{}) (sql.Result, error) {
	for index, count := 1, strings.Count(query, "?"); index <= count; index++ {
		query = strings.Replace(query, "?", "$"+strconv.Itoa(index), 1)
	}
	return c.database.Exec(query, args...)
}

func (c *inkHTTPTestDB) Query(query string, args ...interface{}) ([]map[string]interface{}, error) {
	for index, count := 1, strings.Count(query, "?"); index <= count; index++ {
		query = strings.Replace(query, "?", "$"+strconv.Itoa(index), 1)
	}
	rows, err := c.database.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	result := []map[string]interface{}{}
	for rows.Next() {
		values, targets := make([]interface{}, len(columns)), make([]interface{}, len(columns))
		for index := range values {
			targets[index] = &values[index]
		}
		if err := rows.Scan(targets...); err != nil {
			return nil, err
		}
		row := make(map[string]interface{}, len(columns))
		for index, column := range columns {
			row[column] = values[index]
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

func (c *inkHTTPTestDB) BeginTx() *sql.Tx {
	tx, err := c.database.Begin()
	if err != nil {
		return nil
	}
	return tx
}

func (c *inkHTTPTestDB) QueryWithTx(tx *sql.Tx, query string, args ...interface{}) ([]map[string]interface{}, error) {
	for index, count := 1, strings.Count(query, "?"); index <= count; index++ {
		query = strings.Replace(query, "?", "$"+strconv.Itoa(index), 1)
	}
	rows, err := tx.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	result := []map[string]interface{}{}
	for rows.Next() {
		values, targets := make([]interface{}, len(columns)), make([]interface{}, len(columns))
		for index := range values {
			targets[index] = &values[index]
		}
		if err := rows.Scan(targets...); err != nil {
			return nil, err
		}
		row := make(map[string]interface{}, len(columns))
		for index, column := range columns {
			row[column] = values[index]
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

func (c *inkHTTPTestDB) ExecWithTx(tx *sql.Tx, query string, args ...interface{}) (sql.Result, error) {
	for index, count := 1, strings.Count(query, "?"); index <= count; index++ {
		query = strings.Replace(query, "?", "$"+strconv.Itoa(index), 1)
	}
	return tx.Exec(query, args...)
}

func inkHTTPTestRouter(t *testing.T) (*gin.Engine, *Store) {
	t.Helper()
	dsn := os.Getenv("KADMIN_TEST_MIGRATION_DSN")
	if dsn == "" {
		t.Skip("set KADMIN_TEST_MIGRATION_DSN to the disposable PostgreSQL database")
	}
	database, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	var name string
	if err := database.QueryRow("SELECT current_database()").Scan(&name); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(name, "pezmax_system_migration_") {
		t.Fatalf("ink test database must be disposable, got %q", name)
	}
	database.SetMaxOpenConns(8)
	conn := &inkHTTPTestDB{database: database}
	if err := datum.EnsureSchema(conn); err != nil {
		t.Fatalf("initialize real ink schema: %v", err)
	}
	store := &Store{conn: conn}
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		c.Set("datum_user_id", int64(7))
		if c.GetHeader("X-Test-User") == "8" {
			c.Set("datum_user_id", int64(8))
		}
	})
	engine.GET("/datum/ink/document", store.datumInkDocument)
	engine.GET("/datum/ink/list", store.datumInkList)
	engine.GET("/datum/ink/index", store.datumInkIndex)
	engine.GET("/datum/ink/page", store.datumInkPage)
	engine.PUT("/datum/ink/page", store.datumInkSavePage)
	engine.DELETE("/datum/ink/document", store.datumInkDeleteDocument)
	return engine, store
}

func inkHTTPRequest(t *testing.T, engine *gin.Engine, method, path, user string, payload interface{}) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	if payload != nil {
		if err := json.NewEncoder(&body).Encode(payload); err != nil {
			t.Fatal(err)
		}
	}
	request := httptest.NewRequest(method, path, &body)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Test-User", user)
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	return response
}

func TestDatumInkPostgresHTTPAndPageBoundary(t *testing.T) {
	engine, store := inkHTTPTestRouter(t)
	key := "1007:" + strings.Repeat("a", 64)
	put := map[string]interface{}{
		"docKind": "file", "docKey": key, "docTitle": "高数-π", "pageNo": 2,
		"baseRevision": 0, "content": inkContent(2),
	}
	response := inkHTTPRequest(t, engine, http.MethodPut, "/datum/ink/page", "7", put)
	if response.Code != http.StatusOK || inkData(t, datumBody(t, response))["revision"].(float64) != 1 {
		t.Fatalf("real first save = %d %v", response.Code, response.Body.String())
	}
	put["content"] = inkContent(5)
	response = inkHTTPRequest(t, engine, http.MethodPut, "/datum/ink/page", "7", put)
	if response.Code != http.StatusConflict {
		t.Fatalf("real concurrent first save = %d, want 409", response.Code)
	}
	put["baseRevision"] = 1
	put["content"] = inkContent(3)
	response = inkHTTPRequest(t, engine, http.MethodPut, "/datum/ink/page", "7", put)
	if response.Code != http.StatusOK {
		t.Fatalf("real conditional update = %d %v", response.Code, response.Body.String())
	}
	put["baseRevision"] = 1
	response = inkHTTPRequest(t, engine, http.MethodPut, "/datum/ink/page", "7", put)
	if response.Code != http.StatusConflict {
		t.Fatalf("real stale update = %d, want 409", response.Code)
	}
	response = inkHTTPRequest(t, engine, http.MethodGet, "/datum/ink/document?docKind=file&docKey="+key, "8", nil)
	if response.Code != http.StatusOK || len(inkData(t, datumBody(t, response))["pages"].([]interface{})) != 0 {
		t.Fatal("another account can read the real stored note")
	}

	// 不通过宽松 fake，而让 lib/pq 真正读写恰好 2 MiB 的 JSON 字节。
	exactContent := inkContent(1)
	exactContent["pad"] = ""
	base, err := json.Marshal(exactContent)
	if err != nil {
		t.Fatal(err)
	}
	exactContent["pad"] = strings.Repeat("x", datumInkPageMaxBytes-len(base))
	exact, err := json.Marshal(exactContent)
	if err != nil || len(exact) != datumInkPageMaxBytes {
		t.Fatalf("invalid exact-boundary fixture: bytes=%d err=%v", len(exact), err)
	}
	put["pageNo"] = 3
	put["baseRevision"] = 0
	put["content"] = exactContent
	response = inkHTTPRequest(t, engine, http.MethodPut, "/datum/ink/page", "7", put)
	if response.Code != http.StatusOK {
		t.Fatalf("exact 2 MiB page rejected: %d %v", response.Code, response.Body.String())
	}
	exactContent["pad"] = exactContent["pad"].(string) + "x"
	put["pageNo"] = 4
	response = inkHTTPRequest(t, engine, http.MethodPut, "/datum/ink/page", "7", put)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("page over 2 MiB = %d, want 400", response.Code)
	}

	// 外部造成的坏内容绝不能变成 null 空页后继续保存。
	_, err = store.conn.Exec(`INSERT INTO ptmj_ink_page
		(user_id, doc_kind, doc_key, page_no, revision, content, content_size, stroke_count)
		VALUES (?, 'local', ?, 1, 1, '{"v":1', 6, 0)`, 7, strings.Repeat("b", 64))
	if err != nil {
		t.Fatal(err)
	}
	response = inkHTTPRequest(t, engine, http.MethodGet, "/datum/ink/document?docKind=local&docKey="+strings.Repeat("b", 64), "7", nil)
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("real corrupt stored page = %d, want 500", response.Code)
	}
}
