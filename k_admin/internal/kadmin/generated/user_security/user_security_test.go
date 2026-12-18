package user_security

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/GoAdminGroup/go-admin/internal/kadmin/platform/secrets"
	"github.com/GoAdminGroup/go-admin/modules/db"
	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
)

type fakeSecurityRow struct {
	ID         int64
	UserID     int64
	Question   string
	Answer     string
	CreateBy   string
	CreateTime string
	UpdateBy   string
	UpdateTime string
	Remark     string
}

type fakeSecurityConn struct {
	db.Connection
	nextID int64
	rows   map[int64]*fakeSecurityRow
}

func newFakeSecurityConn() *fakeSecurityConn {
	return &fakeSecurityConn{
		nextID: 50,
		rows:   make(map[int64]*fakeSecurityRow),
	}
}

func (c *fakeSecurityConn) Name() string { return "postgresql" }

type secAffected int64

func (a secAffected) LastInsertId() (int64, error) { return 0, nil }
func (a secAffected) RowsAffected() (int64, error) { return int64(a), nil }

func (c *fakeSecurityConn) Query(query string, args ...interface{}) ([]map[string]interface{}, error) {
	switch {
	case strings.Contains(query, "FROM goadmin_permissions"):
		return []map[string]interface{}{{"id": int64(1)}}, nil
	case strings.Contains(query, "FROM goadmin_menu"):
		return []map[string]interface{}{{"id": int64(10)}}, nil
	case strings.Contains(query, "INSERT INTO public.ptmj_security"):
		c.nextID++
		id := c.nextID
		c.rows[id] = &fakeSecurityRow{
			ID:         id,
			UserID:     toInt64(args[0]),
			Question:   toString(args[1]),
			Answer:     toString(args[2]),
			CreateBy:   toString(args[3]),
			CreateTime: toString(args[4]),
			UpdateBy:   toString(args[5]),
			UpdateTime: toString(args[6]),
			Remark:     toString(args[7]),
		}
		return []map[string]interface{}{{"id": id}}, nil
	case strings.Contains(query, "SELECT count(*) AS count FROM public.ptmj_security"):
		if strings.Contains(strings.ToLower(query), "cast(question as text)") || strings.Contains(strings.ToLower(query), "cast(answer as text)") {
			return nil, errors.New("question/answer text search must not be exposed")
		}
		return []map[string]interface{}{{"count": int64(len(c.rows))}}, nil
	case strings.Contains(query, "FROM public.ptmj_security WHERE id = ?"):
		if strings.Contains(strings.ToLower(query), "answer") {
			return nil, errors.New("SELECT projection must not include answer")
		}
		id := toInt64(args[0])
		r, ok := c.rows[id]
		if !ok {
			return nil, nil
		}
		return []map[string]interface{}{rowWithoutAnswer(r)}, nil
	case strings.Contains(query, "FROM public.ptmj_security"):
		if strings.Contains(strings.ToLower(query), "answer") {
			return nil, errors.New("SELECT projection must not include answer")
		}
		out := make([]map[string]interface{}, 0, len(c.rows))
		for _, r := range c.rows {
			out = append(out, rowWithoutAnswer(r))
		}
		return out, nil
	default:
		return nil, nil
	}
}

func rowWithoutAnswer(r *fakeSecurityRow) map[string]interface{} {
	return map[string]interface{}{
		"id":          r.ID,
		"user_id":     r.UserID,
		"question":    r.Question,
		"create_by":   r.CreateBy,
		"create_time": r.CreateTime,
		"update_by":   r.UpdateBy,
		"update_time": r.UpdateTime,
		"remark":      r.Remark,
	}
}

func (c *fakeSecurityConn) Exec(query string, args ...interface{}) (sql.Result, error) {
	switch {
	case strings.Contains(query, "UPDATE public.ptmj_security SET user_id = ?, question = ?, answer = ?"):
		id := toInt64(args[8])
		r, ok := c.rows[id]
		if !ok {
			return secAffected(0), nil
		}
		r.UserID = toInt64(args[0])
		r.Question = toString(args[1])
		r.Answer = toString(args[2])
		r.UpdateTime = toString(args[6])
		r.Remark = toString(args[7])
		return secAffected(1), nil
	case strings.Contains(query, "UPDATE public.ptmj_security SET user_id = ?, question = ?, create_by = ?"):
		id := toInt64(args[7])
		r, ok := c.rows[id]
		if !ok {
			return secAffected(0), nil
		}
		r.UserID = toInt64(args[0])
		r.Question = toString(args[1])
		r.UpdateTime = toString(args[5])
		r.Remark = toString(args[6])
		return secAffected(1), nil
	default:
		return secAffected(1), nil
	}
}

func TestUserSecurityEncryptsQuestionsMasksListAndGatesRevealByPermission(t *testing.T) {
	t.Setenv(secrets.PrimaryKeyEnv, "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")

	gin.SetMode(gin.TestMode)
	conn := newFakeSecurityConn()
	grantedPerms := map[string]bool{
		ListPermission:   true,
		CreatePermission: true,
	}

	engine := gin.New()
	err := Register(engine.Group("/api"), Dependencies{
		Connection:  conn,
		RequireAuth: func(c *gin.Context) { c.Next() },
		RequirePermission: func(codes ...string) gin.HandlerFunc {
			return func(c *gin.Context) {
				for _, code := range codes {
					if grantedPerms[code] {
						c.Next()
						return
					}
				}
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": 403, "message": "forbidden"})
			}
		},
		RegisterAuditResource:   func(string, string, func(string) interface{}) {},
		RegisterIdempotentRoute: func(string) {},
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	call := func(method, path string, body interface{}) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		return rec
	}

	// 1. 新增密保：问题以 AES-GCM 密文落库、答案以 BCrypt 哈希落库，响应默认返回脱敏掩码并清空答案。
	createRec := call(http.MethodPost, "/api/user-security", map[string]interface{}{
		"userId":   101,
		"question": "第一所学校是？|母亲的名字是？|最喜欢的书是？",
		"answer":   "ans1|ans2|ans3",
	})
	if createRec.Code != http.StatusOK {
		t.Fatalf("create status=%d body=%s", createRec.Code, createRec.Body.String())
	}
	var createResp struct {
		Data UserSecurity `json:"data"`
	}
	_ = json.Unmarshal(createRec.Body.Bytes(), &createResp)
	id := createResp.Data.Id
	stored := conn.rows[id]
	if !secrets.IsEncrypted(stored.Question) || strings.Contains(stored.Question, "学校") {
		t.Fatalf("DB question was not encrypted: %q", stored.Question)
	}
	ansParts := strings.Split(stored.Answer, "|")
	if len(ansParts) != 3 || bcrypt.CompareHashAndPassword([]byte(ansParts[0]), []byte("ans1")) != nil {
		t.Fatalf("DB answers were not BCrypt hashed: %q", stored.Answer)
	}
	if !strings.Contains(createResp.Data.Question, "****") || strings.Contains(createResp.Data.Question, "学校") || createResp.Data.Answer != "" {
		t.Fatalf("create response was not masked: %+v", createResp.Data)
	}

	// 2. 列表与默认详情返回掩码问题；无解密权限的操作人调用 ?reveal=true 必须返回 403。
	listRec := call(http.MethodGet, "/api/user-security", nil)
	if listRec.Code != http.StatusOK || strings.Contains(listRec.Body.String(), "学校") {
		t.Fatalf("list leaked plaintext: %s", listRec.Body.String())
	}
	forbidRec := call(http.MethodGet, "/api/user-security/51?reveal=true", nil)
	if forbidRec.Code != http.StatusForbidden {
		t.Fatalf("unprivileged reveal status=%d, want 403", forbidRec.Code)
	}

	// 3. 分别授予仅解密权限（RevealPermission）与仅修改权限（UpdatePermission），验证两者均可调用 ?reveal=true 且携带 no-store 缓存头。
	grantedPerms[RevealPermission] = true
	revealRec := call(http.MethodGet, "/api/user-security/51?reveal=true", nil)
	if revealRec.Code != http.StatusOK {
		t.Fatalf("authorized reveal status=%d body=%s", revealRec.Code, revealRec.Body.String())
	}
	if revealRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", revealRec.Header().Get("Cache-Control"))
	}
	var revealResp struct {
		Data UserSecurity `json:"data"`
	}
	_ = json.Unmarshal(revealRec.Body.Bytes(), &revealResp)
	if revealResp.Data.Question != "第一所学校是？|母亲的名字是？|最喜欢的书是？" {
		t.Fatalf("revealed question = %q", revealResp.Data.Question)
	}
	delete(grantedPerms, RevealPermission)
	grantedPerms[UpdatePermission] = true
	if updateRoleReveal := call(http.MethodGet, "/api/user-security/51?reveal=true", nil); updateRoleReveal.Code != http.StatusOK {
		t.Fatalf("update-only role reveal status=%d, want 200", updateRoleReveal.Code)
	}

	// 3b. 非三组配对的密保问题或答案必须以 400 拒绝，且超过 336 UTF-8 字节的合法多字节中文三问可正常加密落库（<= 2048）。
	if badSegRec := call(http.MethodPost, "/api/user-security", map[string]interface{}{
		"userId":   303,
		"question": "只有一道题？",
		"answer":   "a1|a2|a3",
	}); badSegRec.Code != http.StatusBadRequest {
		t.Fatalf("single question segment status=%d, want 400", badSegRec.Code)
	}
	longQ := strings.Repeat("长", 140) + "？|" + strings.Repeat("问", 140) + "？|" + strings.Repeat("题", 140) + "？"
	longRec := call(http.MethodPost, "/api/user-security", map[string]interface{}{
		"userId":   304,
		"question": longQ,
		"answer":   "答一|答二|答三",
	})
	if longRec.Code != http.StatusOK {
		t.Fatalf("long multibyte Chinese question status=%d body=%s", longRec.Code, longRec.Body.String())
	}

	// 4. 历史明文记录：列表默认脱敏、授权可查看原文，编辑写回时自动加密升级且答案留空不覆盖原哈希。
	conn.rows[99] = &fakeSecurityRow{
		ID:       99,
		UserID:   202,
		Question: "旧问题甲？|旧问题乙？|旧问题丙？",
		Answer:   stored.Answer,
	}
	legacyUpdate := call(http.MethodPut, "/api/user-security/99", map[string]interface{}{
		"userId":   202,
		"question": "旧问题甲？|旧问题乙？|旧问题丙？",
		"answer":   "",
		"remark":   "写时加密升级",
	})
	if legacyUpdate.Code != http.StatusOK {
		t.Fatalf("legacy update status=%d body=%s", legacyUpdate.Code, legacyUpdate.Body.String())
	}
	if !secrets.IsEncrypted(conn.rows[99].Question) {
		t.Fatalf("legacy plaintext was not encrypted on write: %q", conn.rows[99].Question)
	}
	if conn.rows[99].Answer != stored.Answer {
		t.Fatal("blank answer on update overwrote stored BCrypt answer hash")
	}
}
