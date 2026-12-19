package platform_user

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/GoAdminGroup/go-admin/internal/kadmin/platform/avatar"
	"github.com/GoAdminGroup/go-admin/modules/db"
	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
)

type fakePlatformUserRow struct {
	UserID     int64
	UserName   string
	Password   string
	Avatar     string
	Count      int64
	Status     string
	CreatBy    string
	CreateTime string
	UpdateBy   string
	UpdateTime string
	Remark     string
}

func (r *fakePlatformUserRow) outputMap() map[string]interface{} {
	return map[string]interface{}{
		"user_id": r.UserID, "user_name": r.UserName, "avatar": r.Avatar, "count": r.Count,
		"status": r.Status, "creat_by": r.CreatBy, "create_time": r.CreateTime,
		"update_by": r.UpdateBy, "update_time": r.UpdateTime, "remark": r.Remark,
	}
}

type fakePlatformResult struct{ rows int64 }

func (r fakePlatformResult) LastInsertId() (int64, error) { return 0, nil }
func (r fakePlatformResult) RowsAffected() (int64, error) { return r.rows, nil }

type fakePlatformDB struct {
	db.Connection
	nextID            int64
	rows              map[int64]*fakePlatformUserRow
	queries           []string
	passwordUpdates   int
	passwordReadCount int
}

func newFakePlatformDB() *fakePlatformDB {
	return &fakePlatformDB{nextID: 1, rows: make(map[int64]*fakePlatformUserRow)}
}

func (f *fakePlatformDB) Name() string            { return "postgresql" }
func (f *fakePlatformDB) GetDelimiter() string    { return `"` }
func (f *fakePlatformDB) GetDelimiter2() string   { return `"` }
func (f *fakePlatformDB) GetDelimiters() []string { return []string{`"`, `"`} }

func (f *fakePlatformDB) QueryWithConnection(_ string, query string, args ...interface{}) ([]map[string]interface{}, error) {
	return f.Query(query, args...)
}
func (f *fakePlatformDB) QueryWithTx(_ *sql.Tx, query string, args ...interface{}) ([]map[string]interface{}, error) {
	return f.Query(query, args...)
}
func (f *fakePlatformDB) QueryWith(_ *sql.Tx, _ string, query string, args ...interface{}) ([]map[string]interface{}, error) {
	return f.Query(query, args...)
}
func (f *fakePlatformDB) ExecWithConnection(_ string, query string, args ...interface{}) (sql.Result, error) {
	return f.Exec(query, args...)
}
func (f *fakePlatformDB) ExecWithTx(_ *sql.Tx, query string, args ...interface{}) (sql.Result, error) {
	return f.Exec(query, args...)
}
func (f *fakePlatformDB) ExecWith(_ *sql.Tx, _ string, query string, args ...interface{}) (sql.Result, error) {
	return f.Exec(query, args...)
}

func (f *fakePlatformDB) seed(id int64, username, password string) {
	if id >= f.nextID {
		f.nextID = id + 1
	}
	f.rows[id] = &fakePlatformUserRow{
		UserID: id, UserName: username, Password: password, Avatar: "avatar",
		Status: "enable", CreatBy: "seed", CreateTime: "2026-01-02 03:04:05",
		UpdateBy: "seed", UpdateTime: "2026-01-02 03:04:05", Remark: "seed",
	}
}

func (f *fakePlatformDB) Query(query string, args ...interface{}) ([]map[string]interface{}, error) {
	f.queries = append(f.queries, query)
	lower := strings.ToLower(strings.TrimSpace(query))
	switch {
	case strings.Contains(lower, "from goadmin_permissions where slug = ?"):
		return []map[string]interface{}{{"id": int64(1)}}, nil
	case strings.Contains(lower, "from goadmin_menu where uri = ?"):
		return []map[string]interface{}{{"id": int64(1)}}, nil
	case strings.Contains(lower, "select count(*) as count from public.ptmj_user"):
		return []map[string]interface{}{{"count": int64(len(f.rows))}}, nil
	case strings.Contains(lower, "select password as current_password_hash from public.ptmj_user where user_id = ?"):
		f.passwordReadCount++
		row := f.rows[toInt64(args[0])]
		if row == nil {
			return nil, nil
		}
		return []map[string]interface{}{{"current_password_hash": row.Password}}, nil
	case strings.Contains(lower, "from public.ptmj_user where lower(user_name) = lower(?)"):
		target := strings.ToLower(toString(args[0]))
		result := make([]map[string]interface{}, 0)
		for _, row := range f.rows {
			if strings.ToLower(row.UserName) == target {
				result = append(result, map[string]interface{}{"user_id": row.UserID, "user_name": row.UserName})
			}
		}
		return result, nil
	case strings.HasPrefix(lower, "insert into public.ptmj_user"):
		if strings.Contains(lower, "password") == false {
			return nil, &fakePlatformError{"insert must hash password column"}
		}
		columns := parseSQLInsertColumns(query)
		values := make(map[string]interface{})
		for i, column := range columns {
			values[column] = args[i]
		}
		userName := toString(values["user_name"])
		for _, row := range f.rows {
			if strings.EqualFold(row.UserName, userName) {
				return nil, &fakePlatformError{"duplicate key value violates unique constraint"}
			}
		}
		id := f.nextID
		f.nextID++
		f.rows[id] = &fakePlatformUserRow{
			UserID: id, UserName: userName, Password: toString(values["password"]),
			Avatar: toString(values["avatar"]), Count: toInt64(values["count"]),
			Status: toString(values["status"]), CreatBy: toString(values["creat_by"]),
			CreateTime: timeOrEmpty(values["create_time"]),
			UpdateBy:   toString(values["update_by"]),
			UpdateTime: timeOrEmpty(values["update_time"]),
			Remark:     toString(values["remark"]),
		}
		return []map[string]interface{}{{"user_id": id}}, nil
	case strings.Contains(lower, "select user_id, user_name, avatar, count, status") &&
		strings.Contains(lower, "from public.ptmj_user where user_id = ?"):
		if strings.Contains(lower, "password") {
			return nil, &fakePlatformError{"findByID projection includes password"}
		}
		row := f.rows[toInt64(args[0])]
		if row == nil {
			return nil, nil
		}
		return []map[string]interface{}{row.outputMap()}, nil
	case strings.Contains(lower, "select user_id, user_name, avatar, count, status") &&
		strings.Contains(lower, "from public.ptmj_user"):
		if strings.Contains(lower, "password") {
			return nil, &fakePlatformError{"list query references password"}
		}
		result := make([]map[string]interface{}, 0, len(f.rows))
		for id := int64(len(f.rows)) + f.nextID; id >= 1; id-- {
			if row, ok := f.rows[id]; ok {
				result = append(result, row.outputMap())
			}
		}
		return result, nil
	}
	return nil, &fakePlatformError{"unsupported query: " + query}
}

type fakePlatformError struct{ message string }

func (e *fakePlatformError) Error() string { return e.message }

func timeOrEmpty(value interface{}) string {
	if value == nil {
		return ""
	}
	return toString(value)
}

func (f *fakePlatformDB) Exec(query string, args ...interface{}) (sql.Result, error) {
	f.queries = append(f.queries, query)
	lower := strings.ToLower(strings.TrimSpace(query))
	switch {
	case strings.HasPrefix(lower, "update public.ptmj_user"):
		columns := parseSQLUpdateColumns(query)
		values := make(map[string]interface{})
		for i, column := range columns {
			values[column] = args[i]
		}
		id := toInt64(args[len(args)-1])
		row := f.rows[id]
		if row == nil {
			return fakePlatformResult{rows: 0}, nil
		}
		if userName, ok := values["user_name"]; ok {
			row.UserName = toString(userName)
		}
		if avatar, ok := values["avatar"]; ok {
			row.Avatar = toString(avatar)
		}
		if count, ok := values["count"]; ok {
			row.Count = toInt64(count)
		}
		if status, ok := values["status"]; ok {
			row.Status = toString(status)
		}
		if createBy, ok := values["creat_by"]; ok {
			row.CreatBy = toString(createBy)
		}
		if updateBy, ok := values["update_by"]; ok {
			row.UpdateBy = toString(updateBy)
		}
		if remark, ok := values["remark"]; ok {
			row.Remark = toString(remark)
		}
		if password, ok := values["password"]; ok {
			f.passwordUpdates++
			row.Password = toString(password)
		}
		return fakePlatformResult{rows: 1}, nil
	case strings.HasPrefix(lower, "delete from public.ptmj_user where user_id = ?"):
		id := toInt64(args[0])
		if _, ok := f.rows[id]; !ok {
			return fakePlatformResult{rows: 0}, nil
		}
		delete(f.rows, id)
		return fakePlatformResult{rows: 1}, nil
	}
	return fakePlatformResult{rows: 0}, nil
}

func parseSQLInsertColumns(query string) []string {
	start := strings.Index(query, "(")
	end := strings.Index(query, ")")
	raw := query[start+1 : end]
	columns := make([]string, 0)
	for _, part := range strings.Split(raw, ",") {
		columns = append(columns, strings.TrimSpace(part))
	}
	return columns
}

func parseSQLUpdateColumns(query string) []string {
	lower := strings.ToLower(query)
	setIndex := strings.Index(lower, " set ")
	whereIndex := strings.Index(lower, " where ")
	raw := query[setIndex+5 : whereIndex]
	columns := make([]string, 0)
	for _, part := range strings.Split(raw, ",") {
		eq := strings.Index(part, "=")
		columns = append(columns, strings.TrimSpace(part[:eq]))
	}
	return columns
}

func newPlatformTestServer(t *testing.T, conn *fakePlatformDB) (*gin.Engine, *[]string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	var permissionCalls []string
	engine := gin.New()
	api := engine.Group("/api")
	err := Register(api, Dependencies{
		Connection:  conn,
		RequireAuth: func(c *gin.Context) { c.Next() },
		RequirePermission: func(codes ...string) gin.HandlerFunc {
			joined := strings.Join(codes, ",")
			return func(c *gin.Context) {
				permissionCalls = append(permissionCalls, c.Request.Method+" "+c.Request.URL.Path+"="+joined)
				c.Next()
			}
		},
		RegisterAuditResource:   func(string, string, func(string) interface{}) {},
		RegisterIdempotentRoute: func(string) {},
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	return engine, &permissionCalls
}

func platformRequest(t *testing.T, engine *gin.Engine, method, path string, body interface{}) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		reader = bytes.NewReader(encoded)
	}
	request := httptest.NewRequest(method, path, reader)
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	return recorder
}

func assertNoPasswordLeak(t *testing.T, body string, hashes ...string) {
	t.Helper()
	if strings.Contains(strings.ToLower(body), `"password"`) {
		t.Fatalf("response leaks password field: %s", body)
	}
	for _, hash := range hashes {
		if hash != "" && strings.Contains(body, hash) {
			t.Fatalf("response leaks password hash %q: %s", hash, body)
		}
	}
}

func TestPlatformUserListAndDetailOmitPassword(t *testing.T) {
	conn := newFakePlatformDB()
	conn.seed(1, "alice", "hash-one")
	conn.seed(2, "bob", "hash-two")
	engine, _ := newPlatformTestServer(t, conn)

	// 即使调用方传入 password 查询参数，列表也不检索 password 列/哈希，也不输出 password。
	recorder := platformRequest(t, engine, http.MethodGet, "/api/platform-users?password=hash-one", nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	assertNoPasswordLeak(t, recorder.Body.String(), "hash-one", "hash-two")

	recorder = platformRequest(t, engine, http.MethodGet, "/api/platform-users/1", nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("detail status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	assertNoPasswordLeak(t, recorder.Body.String(), "hash-one")

	for _, query := range conn.queries {
		lower := strings.ToLower(query)
		if strings.Contains(lower, "select") && strings.Contains(lower, "password") &&
			!strings.Contains(lower, "current_password_hash") {
			t.Fatalf("list/detail query must not select or filter password: %s", query)
		}
	}
}

func TestPlatformUserCreateHashesDefaultCostAndValidates(t *testing.T) {
	conn := newFakePlatformDB()
	conn.seed(100, "seed-user", "seed-hash")
	engine, _ := newPlatformTestServer(t, conn)

	recorder := platformRequest(t, engine, http.MethodPost, "/api/platform-users", map[string]interface{}{
		"userName": "alice", "password": "AlicePass1", "status": "enable",
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("create status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	assertNoPasswordLeak(t, recorder.Body.String())
	var created struct {
		Data PlatformUser `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created: %v", err)
	}
	createdRow := conn.rows[created.Data.UserId]
	if createdRow == nil {
		t.Fatalf("created row missing: id=%d", created.Data.UserId)
	}
	if strings.Contains(createdRow.Password, "AlicePass1") {
		t.Fatalf("stored plaintext password: %q", createdRow.Password)
	}
	if cost, err := bcrypt.Cost([]byte(createdRow.Password)); err != nil || cost != bcrypt.DefaultCost {
		t.Fatalf("stored hash cost=%d err=%v, want bcrypt.DefaultCost=%d", cost, err, bcrypt.DefaultCost)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(createdRow.Password), []byte("AlicePass1")); err != nil {
		t.Fatalf("stored hash does not verify login password: %v", err)
	}

	// 提交 "$2a$..." 形式字符串时按明文重新哈希，绝不直接存外部哈希。
	spoofHash, err := bcrypt.GenerateFromPassword([]byte("SpoofPass1"), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("generate spoof hash: %v", err)
	}
	recorder = platformRequest(t, engine, http.MethodPost, "/api/platform-users", map[string]interface{}{
		"userName": "bob", "password": string(spoofHash), "status": "enable",
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("spoof password create status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	var spoofCreated struct {
		Data PlatformUser `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &spoofCreated); err != nil {
		t.Fatalf("decode spoof created: %v", err)
	}
	spoofRow := conn.rows[spoofCreated.Data.UserId]
	if spoofRow.Password == string(spoofHash) {
		t.Fatal("server stored caller-supplied hash verbatim")
	}
	if cost, err := bcrypt.Cost([]byte(spoofRow.Password)); err != nil || cost != bcrypt.DefaultCost {
		t.Fatalf("rehashed spoof cost=%d err=%v, want DefaultCost", cost, err)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(spoofRow.Password), spoofHash); err != nil {
		t.Fatalf("rehashed password must treat submitted hash string as plaintext: %v", err)
	}

	before := len(conn.rows)
	for _, payload := range []map[string]interface{}{
		{"userName": "张三", "password": "Pass1234"},
		{"userName": "ALICE", "password": "Pass1234"},
		{"userName": "mask-user", "password": PasswordMask},
		{"userName": "empty-user", "password": ""},
		{"userName": "short-user", "password": "123"},
	} {
		recorder = platformRequest(t, engine, http.MethodPost, "/api/platform-users", payload)
		if recorder.Code != http.StatusBadRequest && recorder.Code != http.StatusConflict {
			t.Fatalf("invalid create %v status=%d body=%s", payload, recorder.Code, recorder.Body.String())
		}
	}
	if len(conn.rows) != before {
		t.Fatalf("invalid creates inserted rows: before=%d after=%d", before, len(conn.rows))
	}
}

func TestPlatformUserUpdatePreservesHistoryAndRehashes(t *testing.T) {
	conn := newFakePlatformDB()
	oldHash, err := bcrypt.GenerateFromPassword([]byte("OldPass1"), bcrypt.DefaultCost)
	if err != nil {
		t.Fatalf("generate old hash: %v", err)
	}
	conn.seed(1, "alice", string(oldHash))
	conn.seed(2, "张三", "historical-chinese-hash")
	conn.seed(3, "Carol", "carol-hash")
	engine, _ := newPlatformTestServer(t, conn)

	// 编辑留空、掩码、回传当前哈希都不改密码，响应也不含 password。
	for _, password := range []string{"", PasswordMask, string(oldHash)} {
		updatesBefore := conn.passwordUpdates
		recorder := platformRequest(t, engine, http.MethodPut, "/api/platform-users/1", map[string]interface{}{
			"userName": "Alice", "password": password, "avatar": "new-avatar",
		})
		if recorder.Code != http.StatusOK {
			t.Fatalf("update password=%q status=%d body=%s", password, recorder.Code, recorder.Body.String())
		}
		assertNoPasswordLeak(t, recorder.Body.String(), string(oldHash))
		if conn.rows[1].Password != string(oldHash) || conn.passwordUpdates != updatesBefore {
			t.Fatalf("password changed for blank/mask/current-hash input %q", password)
		}
	}

	// 新密码必须 DefaultCost 重算并覆盖旧哈希。
	recorder := platformRequest(t, engine, http.MethodPut, "/api/platform-users/1", map[string]interface{}{
		"userName": "Alice", "password": "NewPass123",
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("rehash update status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	assertNoPasswordLeak(t, recorder.Body.String(), string(oldHash))
	newHash := conn.rows[1].Password
	if newHash == string(oldHash) {
		t.Fatal("new password did not replace old hash")
	}
	if cost, err := bcrypt.Cost([]byte(newHash)); err != nil || cost != bcrypt.DefaultCost {
		t.Fatalf("new hash cost=%d err=%v, want DefaultCost", cost, err)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(newHash), []byte("NewPass123")); err != nil {
		t.Fatalf("new hash invalid: %v", err)
	}

	// 历史中文用户名保留：同名编辑允许，改名成新中文名拒绝，改英文名允许且不改密码。
	updatesBefore := conn.passwordUpdates
	recorder = platformRequest(t, engine, http.MethodPut, "/api/platform-users/2", map[string]interface{}{
		"userName": "张三", "avatar": "updated",
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("edit historical Chinese status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	if conn.rows[2].UserName != "张三" || conn.rows[2].Password != "historical-chinese-hash" || conn.passwordUpdates != updatesBefore {
		t.Fatal("historical Chinese account was renamed or password changed unexpectedly")
	}
	recorder = platformRequest(t, engine, http.MethodPut, "/api/platform-users/2", map[string]interface{}{
		"userName": "李四",
	})
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("rename to new Chinese name status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	recorder = platformRequest(t, engine, http.MethodPut, "/api/platform-users/2", map[string]interface{}{
		"userName": "zhangsan",
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("rename historical Chinese to ASCII status=%d body=%s", recorder.Code, recorder.Body.String())
	}

	// 大小写不敏感重名：改成 CAROL 与已有 Carol 冲突。
	recorder = platformRequest(t, engine, http.MethodPut, "/api/platform-users/1", map[string]interface{}{
		"userName": "CAROL",
	})
	if recorder.Code != http.StatusConflict {
		t.Fatalf("case-insensitive duplicate rename status=%d body=%s", recorder.Code, recorder.Body.String())
	}

	// 用提交的 "$2a$..." 字符串作为新密码也按明文重新哈希。
	spoofHash, err := bcrypt.GenerateFromPassword([]byte("SpoofUpdate1"), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("generate spoof: %v", err)
	}
	recorder = platformRequest(t, engine, http.MethodPut, "/api/platform-users/1", map[string]interface{}{
		"userName": "Alice", "password": string(spoofHash),
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("update with spoof hash status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	rehashed := conn.rows[1].Password
	if rehashed == string(spoofHash) {
		t.Fatal("update stored caller-supplied hash verbatim")
	}
	if cost, err := bcrypt.Cost([]byte(rehashed)); err != nil || cost != bcrypt.DefaultCost {
		t.Fatalf("update rehash cost=%d err=%v", cost, err)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(rehashed), spoofHash); err != nil {
		t.Fatalf("update rehash does not treat hash string as plaintext: %v", err)
	}
}

func TestPlatformUserPasswordEndpointHashesAndRequiresUpdatePermission(t *testing.T) {
	conn := newFakePlatformDB()
	conn.seed(1, "alice", "legacy-plain-hash")
	engine, permissionCalls := newPlatformTestServer(t, conn)

	recorder := platformRequest(t, engine, http.MethodPut, "/api/platform-users/1/password", map[string]string{
		"password": "ChangedPass9",
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("password endpoint status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	assertNoPasswordLeak(t, recorder.Body.String(), "legacy-plain-hash", conn.rows[1].Password)
	changedHash := conn.rows[1].Password
	if changedHash == "legacy-plain-hash" {
		t.Fatal("password endpoint did not replace stored hash")
	}
	if cost, err := bcrypt.Cost([]byte(changedHash)); err != nil || cost != bcrypt.DefaultCost {
		t.Fatalf("password endpoint cost=%d err=%v, want DefaultCost", cost, err)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(changedHash), []byte("ChangedPass9")); err != nil {
		t.Fatalf("password endpoint hash invalid: %v", err)
	}

	foundPermission := false
	for _, call := range *permissionCalls {
		if strings.Contains(call, "PUT /api/platform-users/1/password="+UpdatePermission) {
			foundPermission = true
		}
	}
	if !foundPermission {
		t.Fatalf("password route did not use %s; calls=%v", UpdatePermission, *permissionCalls)
	}

	updatesBefore := conn.passwordUpdates
	for _, payload := range []map[string]string{
		{"password": ""},
		{"password": PasswordMask},
		{"password": "123"},
		{"password": changedHash},
	} {
		recorder = platformRequest(t, engine, http.MethodPut, "/api/platform-users/1/password", payload)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("invalid password payload %v status=%d body=%s", payload, recorder.Code, recorder.Body.String())
		}
		if conn.rows[1].Password != changedHash || conn.passwordUpdates != updatesBefore {
			t.Fatalf("invalid password payload %v changed stored hash", payload)
		}
	}

	recorder = platformRequest(t, engine, http.MethodPut, "/api/platform-users/999/password", map[string]string{
		"password": "ChangedPass9",
	})
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("missing target status=%d body=%s, want 404", recorder.Code, recorder.Body.String())
	}
}

func TestPlatformUserStatusNarrowUpdateRoute(t *testing.T) {
	conn := newFakePlatformDB()
	conn.rows[1] = &fakePlatformUserRow{
		UserID:   1,
		UserName: "alice",
		Password: "$2a$10$originalStoredHashDoNotLeak000000000000000000000000000",
		Avatar:   "http://files.example.com:29000/ptmj/avatars/alice.png",
		Count:    9,
		Status:   "1",
		Remark:   "keep-me",
	}
	conn.nextID = 2
	engine, permissionCalls := newPlatformTestServer(t, conn)

	// 1. 窄更新仅传 status，返回 200 且不含 password 字段或哈希，且不覆盖其他列。
	rec := platformRequest(t, engine, http.MethodPut, "/api/platform-users/1?fields=status", map[string]string{
		"status": "0",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("narrow status update code=%d body=%s", rec.Code, rec.Body.String())
	}
	assertNoPasswordLeak(t, rec.Body.String(), conn.rows[1].Password)
	if conn.rows[1].Status != "0" {
		t.Fatalf("status=%q want 0", conn.rows[1].Status)
	}
	if conn.rows[1].Avatar != "http://files.example.com:29000/ptmj/avatars/alice.png" ||
		conn.rows[1].Count != 9 ||
		conn.rows[1].Remark != "keep-me" ||
		conn.rows[1].Password != "$2a$10$originalStoredHashDoNotLeak000000000000000000000000000" {
		t.Fatalf("narrow status update clobbered unrelated fields: %+v", conn.rows[1])
	}

	foundPerm := false
	for _, call := range *permissionCalls {
		if strings.Contains(call, "PUT /api/platform-users/1="+UpdatePermission) {
			foundPerm = true
		}
	}
	if !foundPerm {
		t.Fatalf("status update route did not check %s; calls=%v", UpdatePermission, *permissionCalls)
	}

	// 2. 非法状态值必须返回 400 且不修改数据库。
	for _, bad := range []string{"", "2", "enable", "banned"} {
		rec = platformRequest(t, engine, http.MethodPut, "/api/platform-users/1?fields=status", map[string]string{
			"status": bad,
		})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid status %q code=%d body=%s, want 400", bad, rec.Code, rec.Body.String())
		}
		if conn.rows[1].Status != "0" {
			t.Fatalf("invalid status %q mutated stored status to %q", bad, conn.rows[1].Status)
		}
	}

	// 3. 缺少 system:platform_user:update 权限时必须拒绝并返回 403。
	gin.SetMode(gin.TestMode)
	deniedEngine := gin.New()
	api := deniedEngine.Group("/api")
	if err := Register(api, Dependencies{
		Connection:  conn,
		RequireAuth: func(c *gin.Context) { c.Next() },
		RequirePermission: func(codes ...string) gin.HandlerFunc {
			return func(c *gin.Context) {
				for _, code := range codes {
					if code == UpdatePermission {
						c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": http.StatusForbidden, "message": "forbidden"})
						return
					}
				}
				c.Next()
			}
		},
		RegisterAuditResource:   func(string, string, func(string) interface{}) {},
		RegisterIdempotentRoute: func(string) {},
	}); err != nil {
		t.Fatalf("Register deniedEngine: %v", err)
	}
	deniedRec := platformRequest(t, deniedEngine, http.MethodPut, "/api/platform-users/1?fields=status", map[string]string{
		"status": "1",
	})
	if deniedRec.Code != http.StatusForbidden {
		t.Fatalf("missing update permission code=%d body=%s, want 403", deniedRec.Code, deniedRec.Body.String())
	}
	if conn.rows[1].Status != "0" {
		t.Fatalf("unauthorized status update mutated stored status to %q", conn.rows[1].Status)
	}
}

func TestPlatformUserDefaultAvatarProvisionDegradeAndLegacyCompat(t *testing.T) {
	t.Setenv("KADMIN_MINIO_ENABLED", "true")
	t.Setenv("KADMIN_MINIO_ENDPOINT", "minio:9000")
	t.Setenv("KADMIN_MINIO_BUCKET", "ptmj")
	t.Setenv("KADMIN_MINIO_PUBLIC_BASE", "http://files.example.com:29000")

	origPut, origDel := avatar.PutDefaultObject, avatar.DeleteDefaultObject
	t.Cleanup(func() {
		avatar.PutDefaultObject = origPut
		avatar.DeleteDefaultObject = origDel
	})

	var uploadedKeys []string
	avatar.PutDefaultObject = func(_ context.Context, objectKey string, content []byte, contentType string) (string, error) {
		if len(content) == 0 || contentType != "image/png" {
			t.Fatalf("unexpected avatar upload payload len=%d contentType=%q", len(content), contentType)
		}
		uploadedKeys = append(uploadedKeys, objectKey)
		return "http://files.example.com:29000/ptmj/" + objectKey, nil
	}
	avatar.DeleteDefaultObject = func(_ context.Context, _ string) error { return nil }

	legacyConcat := "http://127.0.0.1:8080/dev-api/http://minio:9000/ptmj/avatars/legacy.png"
	conn := &fakePlatformDB{
		rows: map[int64]*fakePlatformUserRow{
			1: {
				UserID:   1,
				UserName: "legacy_user",
				Password: "stored-password-hash",
				Avatar:   legacyConcat,
				Status:   "1",
			},
		},
		nextID: 2,
	}
	engine, _ := newPlatformTestServer(t, conn)

	// 1. 留空头像创建平台用户 -> 自动上传默认 PNG 头像并落库纯 MinIO URL。
	rec := platformRequest(t, engine, http.MethodPost, "/api/platform-users", map[string]interface{}{
		"userName": "avatar_auto", "password": "ValidPass1", "status": "1",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("create auto avatar status=%d body=%s", rec.Code, rec.Body.String())
	}
	assertNoPasswordLeak(t, rec.Body.String(), "ValidPass1")
	var autoResp struct {
		Data PlatformUser `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &autoResp); err != nil {
		t.Fatalf("decode autoResp: %v", err)
	}
	if !strings.HasPrefix(autoResp.Data.Avatar, "http://files.example.com:29000/ptmj/avatars/datum/default/") {
		t.Fatalf("auto avatar=%q", autoResp.Data.Avatar)
	}
	if autoResp.Data.AvatarWarning != "" || len(uploadedKeys) != 1 {
		t.Fatalf("unexpected warning=%q uploadedKeys=%v", autoResp.Data.AvatarWarning, uploadedKeys)
	}
	if conn.rows[autoResp.Data.UserId].Avatar != autoResp.Data.Avatar {
		t.Fatalf("stored avatar=%q want %q", conn.rows[autoResp.Data.UserId].Avatar, autoResp.Data.Avatar)
	}

	// 2. MinIO 异常 -> 降级为空头像并返回 avatarWarning，不阻断建号。
	avatar.PutDefaultObject = func(_ context.Context, _ string, _ []byte, _ string) (string, error) {
		return "", errors.New("minio unavailable")
	}
	rec = platformRequest(t, engine, http.MethodPost, "/api/platform-users", map[string]interface{}{
		"userName": "avatar_degraded", "password": "ValidPass1", "status": "1",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("create degraded avatar status=%d body=%s", rec.Code, rec.Body.String())
	}
	assertNoPasswordLeak(t, rec.Body.String(), "ValidPass1")
	var degResp struct {
		Data PlatformUser `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &degResp); err != nil {
		t.Fatalf("decode degResp: %v", err)
	}
	if degResp.Data.Avatar != "" || degResp.Data.AvatarWarning == "" {
		t.Fatalf("expected degraded empty avatar + warning, got %+v", degResp.Data)
	}

	// 3. 历史「本地前缀 + MinIO 地址」拼接形态读取无损还原且不篡改数据库，编辑提交自动收敛为纯地址。
	rec = platformRequest(t, engine, http.MethodGet, "/api/platform-users/1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get legacy status=%d body=%s", rec.Code, rec.Body.String())
	}
	assertNoPasswordLeak(t, rec.Body.String(), "stored-password-hash")
	var legacyResp struct {
		Data PlatformUser `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &legacyResp); err != nil {
		t.Fatalf("decode legacyResp: %v", err)
	}
	if legacyResp.Data.Avatar != "http://files.example.com:29000/ptmj/avatars/legacy.png" {
		t.Fatalf("resolved legacy avatar=%q", legacyResp.Data.Avatar)
	}
	if conn.rows[1].Avatar != legacyConcat {
		t.Fatalf("read path mutated stored legacy avatar: %q", conn.rows[1].Avatar)
	}

	rec = platformRequest(t, engine, http.MethodPut, "/api/platform-users/1", map[string]interface{}{
		"userName": "legacy_user",
		"avatar":   legacyConcat,
		"status":   "1",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("update legacy status=%d body=%s", rec.Code, rec.Body.String())
	}
	if conn.rows[1].Avatar != "http://files.example.com:29000/ptmj/avatars/legacy.png" {
		t.Fatalf("write path did not normalize legacy avatar: %q", conn.rows[1].Avatar)
	}
}
