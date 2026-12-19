package kadmin

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/GoAdminGroup/go-admin/plugins/admin/models"
	"github.com/gin-gonic/gin"
)

type dictRecordingDB struct {
	*fakeDatumDB
	dictTypes map[string]map[string]interface{}
	dictData  map[string]map[string]interface{}
}

func newDictRecordingDB(base *fakeDatumDB) *dictRecordingDB {
	return &dictRecordingDB{
		fakeDatumDB: base,
		dictTypes:   make(map[string]map[string]interface{}),
		dictData:    make(map[string]map[string]interface{}),
	}
}

func (d *dictRecordingDB) Query(query string, args ...interface{}) ([]map[string]interface{}, error) {
	switch {
	case strings.Contains(query, "FROM goadmin_dict_type WHERE code = ?"):
		code := toDatumString(args[0])
		if row, ok := d.dictTypes[code]; ok {
			return []map[string]interface{}{row}, nil
		}
		return nil, nil
	case strings.Contains(query, "FROM goadmin_dict_data WHERE dict_type = ? AND value = ?"):
		key := toDatumString(args[0]) + ":" + toDatumString(args[1])
		if row, ok := d.dictData[key]; ok {
			return []map[string]interface{}{row}, nil
		}
		return nil, nil
	default:
		return d.fakeDatumDB.Query(query, args...)
	}
}

func (d *dictRecordingDB) Exec(query string, args ...interface{}) (sql.Result, error) {
	switch {
	case strings.Contains(query, "INSERT INTO goadmin_dict_type"):
		code := toDatumString(args[1])
		d.dictTypes[code] = map[string]interface{}{
			"id":          int64(len(d.dictTypes) + 1),
			"name":        toDatumString(args[0]),
			"code":        code,
			"description": toDatumString(args[2]),
			"status":      int64(1),
		}
		return fakeDatumResult{rows: 1}, nil
	case strings.Contains(query, "INSERT INTO goadmin_dict_data"):
		code := toDatumString(args[0])
		val := toDatumString(args[2])
		d.dictData[code+":"+val] = map[string]interface{}{
			"id":         int64(len(d.dictData) + 1),
			"dict_type":  code,
			"label":      toDatumString(args[1]),
			"value":      val,
			"color":      toDatumString(args[3]),
			"is_default": args[4],
			"sort":       args[5],
			"status":     int64(1),
			"remark":     toDatumString(args[6]),
		}
		return fakeDatumResult{rows: 1}, nil
	case strings.Contains(query, "UPDATE goadmin_dict_type"), strings.Contains(query, "UPDATE goadmin_dict_data"):
		return fakeDatumResult{rows: 0}, nil
	default:
		return d.fakeDatumDB.Exec(query, args...)
	}
}

// TestBanEnforcementUnaffectedByDictionaryMisconfiguration 验证 R3 方案 A 的核心安全底线：
// 运行时封号与解封判断仅以 ptmj_user.status（'0' 封禁 / '1' 正常）为唯一真源，
// 即使管理员停用、篡改或整组误删 ptmj_user_status 字典项，被封禁账号也绝不会被意外放行。
func TestBanEnforcementUnaffectedByDictionaryMisconfiguration(t *testing.T) {
	store, baseDB := newDatumAuthStore(t, nil)
	wrappedDB := newDictRecordingDB(baseDB)
	store.conn = wrappedDB

	if err := ensurePlatformStatusDictionary(wrappedDB); err != nil {
		t.Fatalf("ensurePlatformStatusDictionary: %v", err)
	}
	if _, ok := wrappedDB.dictTypes[platformUserStatusDictCode]; !ok {
		t.Fatalf("expected %s dictionary type to be seeded", platformUserStatusDictCode)
	}
	if wrappedDB.dictData[platformUserStatusDictCode+":1"]["label"] != "正常" ||
		wrappedDB.dictData[platformUserStatusDictCode+":0"]["label"] != "封禁" {
		t.Fatalf("unexpected seeded dictionary items: %+v", wrappedDB.dictData)
	}

	seedDatumUser(t, baseDB, "alice", "secret5", "1", false)
	engine := datumEngine(t, store)

	// 每次场景独立签发活跃会话后再置为封禁态（首次命中停用拦截后服务端会主动销毁该会话）。
	assertBanned := func(stage string, capUUID string) {
		t.Helper()
		baseDB.users["alice"].Status = "1"
		token := datumBookmarkLogin(t, engine, store, "alice", "secret5")
		baseDB.users["alice"].Status = "0"

		infoRec := datumJSON(t, engine, http.MethodGet, "/datum/user/getInfo", token, nil)
		if infoRec.Code != http.StatusUnauthorized || !strings.Contains(infoRec.Body.String(), "停用") {
			t.Fatalf("[%s] banned session was allowed: status=%d body=%s", stage, infoRec.Code, infoRec.Body.String())
		}
		seedDatumCaptcha(t, store, capUUID)
		loginRec := datumJSON(t, engine, http.MethodPost, "/datum/user/login", "", map[string]string{
			"username": "alice", "password": "secret5", "code": "123456", "uuid": capUUID,
		})
		if loginRec.Code != http.StatusForbidden || !strings.Contains(loginRec.Body.String(), "停用") {
			t.Fatalf("[%s] banned user login status=%d body=%s, want 403", stage, loginRec.Code, loginRec.Body.String())
		}
	}

	// 场景 1：仅停用封禁字典项（status=2），验证存量会话与重新登录均被拦截。
	wrappedDB.dictData[platformUserStatusDictCode+":0"]["status"] = int64(2)
	assertBanned("disabled_dict_item", "cap-dict-ban-1")

	// 场景 2：篡改封禁字典项键值（value="9"），验证封号判断不受字典取值变化影响。
	wrappedDB.dictData[platformUserStatusDictCode+":0"]["value"] = "9"
	assertBanned("mutated_dict_value", "cap-dict-ban-2")

	// 场景 3：整组删除状态字典项与字典类型，验证封禁状态依然即时生效。
	delete(wrappedDB.dictData, platformUserStatusDictCode+":0")
	delete(wrappedDB.dictData, platformUserStatusDictCode+":1")
	delete(wrappedDB.dictTypes, platformUserStatusDictCode)
	assertBanned("deleted_dict_type", "cap-dict-ban-3")
}

// TestDictionaryDataReadScopeRestrictedForPlatformUserRole 验证仅持平台用户权限的操作人
// 只能读取 ptmj_user_status 字典，省略 dictType 或请求其他字典类型时均以 403 拒绝。
func TestDictionaryDataReadScopeRestrictedForPlatformUserRole(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := &Store{}
	platformOnlyUser := models.UserModel{
		UserName: "operator_p3",
		Permissions: []models.PermissionModel{
			{Slug: "system:platform_user:list"},
		},
	}

	check := func(query string) bool {
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Request = httptest.NewRequest(http.MethodGet, "/api/dictionaries/data"+query, nil)
		ctx.Set("vben_user", platformOnlyUser)
		return store.canReadDictionaryType(ctx, strings.TrimSpace(ctx.Query("dictType")))
	}

	if !check("?dictType=ptmj_user_status") {
		t.Fatal("expected platform_user:list to read ptmj_user_status")
	}
	if check("") {
		t.Fatal("expected empty dictType to be forbidden for platform_user:list-only operator")
	}
	if check("?dictType=sys_status") {
		t.Fatal("expected sys_status to be forbidden for platform_user:list-only operator")
	}
}
