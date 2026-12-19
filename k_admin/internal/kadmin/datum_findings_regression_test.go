package kadmin

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// startTestAuthRedis serves the tiny RESP subset the authService uses
// (SET for refresh tokens, EXISTS for access-token blacklist). Keeping it
// in-process makes admin-JWT regression tests runnable without docker Redis.
func startTestAuthRedis(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake auth redis: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go serveTestAuthRedisConn(conn)
		}
	}()
	return listener.Addr().String()
}

func serveTestAuthRedisConn(conn net.Conn) {
	defer conn.Close()
	reader := bufio.NewReader(conn)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		if len(line) == 0 || line[0] != '*' {
			return
		}
		count, err := strconv.Atoi(strings.TrimSpace(line[1:]))
		if err != nil {
			return
		}
		args := make([]string, 0, count)
		for index := 0; index < count; index++ {
			lengthLine, err := reader.ReadString('\n')
			if err != nil || len(lengthLine) == 0 || lengthLine[0] != '$' {
				return
			}
			length, err := strconv.Atoi(strings.TrimSpace(lengthLine[1:]))
			if err != nil {
				return
			}
			data := make([]byte, length+2)
			if _, err := io.ReadFull(reader, data); err != nil {
				return
			}
			args = append(args, string(data[:length]))
		}
		command := ""
		if len(args) > 0 {
			command = strings.ToUpper(args[0])
		}
		reply := "+OK\r\n"
		switch command {
		case "EXISTS":
			reply = ":0\r\n"
		case "DEL":
			reply = ":1\r\n"
		case "GET", "GETDEL":
			reply = "$-1\r\n"
		case "PING":
			reply = "+PONG\r\n"
		}
		if _, err := conn.Write([]byte(reply)); err != nil {
			return
		}
	}
}

// issueTestAdminToken issues a real admin JWT for the given goadmin user id
// and installs the matching authService on the store.
func issueTestAdminToken(t *testing.T, store *Store, userID int64) string {
	t.Helper()
	ensureGoAdminConfigForTests()
	auth := &authService{
		keyPrefix:  "test:admin:auth",
		redis:      &authRedisClient{address: startTestAuthRedis(t), timeout: 2 * time.Second},
		secret:     []byte("test-admin-secret"),
		accessTTL:  time.Hour,
		refreshTTL: 24 * time.Hour,
		issuer:     "test",
	}
	tokens, err := auth.issueTokenPair(userID)
	if err != nil {
		t.Fatalf("issue admin token for user %d: %v", userID, err)
	}
	store.auth = auth
	return tokens.AccessToken
}

// #5: result/fileId queues require admin JWT + report-audit permission;
// datum sessions (and low-privilege admins) must not read other users' reports.
func TestDatumReportQueuesRequireAdminPermission(t *testing.T) {
	store, _, engine, bobToken, _, bobID, _ := seedReportFixture(t)

	recorder := datumJSON(t, engine, http.MethodPost, "/datum/report", bobToken, map[string]interface{}{
		"fileId": int64(1001), "userId": bobID, "reason": "queue leak",
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("create file report = %d body %s", recorder.Code, recorder.Body.String())
	}
	recorder = datumJSON(t, engine, http.MethodPost, "/datum/bookmarkReport", bobToken, map[string]interface{}{
		"bookmarkId": int64(55), "userId": bobID, "reason": "queue leak",
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("create bookmark report = %d body %s", recorder.Code, recorder.Body.String())
	}

	queuePaths := []string{
		"/datum/report/list?result=0",
		"/datum/report/list?fileId=1001",
		"/datum/bookmarkReport/list?result=0",
		"/datum/bookmarkReport/list?bookmarkId=55",
	}
	for _, path := range queuePaths {
		if response := datumJSON(t, engine, http.MethodGet, path, "", nil); response.Code != http.StatusUnauthorized {
			t.Fatalf("anonymous %s = %d body %s", path, response.Code, response.Body.String())
		}
		if response := datumJSON(t, engine, http.MethodGet, path, bobToken, nil); response.Code != http.StatusUnauthorized {
			t.Fatalf("datum session %s = %d body %s", path, response.Code, response.Body.String())
		}
	}

	lowPrivilegeToken := issueTestAdminToken(t, store, 2)
	for _, path := range queuePaths {
		if response := datumJSON(t, engine, http.MethodGet, path, lowPrivilegeToken, nil); response.Code != http.StatusForbidden {
			t.Fatalf("low-privilege admin %s = %d body %s", path, response.Code, response.Body.String())
		}
	}

	adminToken := issueTestAdminToken(t, store, 1)
	for _, path := range []string{"/datum/report/list?result=9", "/datum/bookmarkReport/list?result=9"} {
		if response := datumJSON(t, engine, http.MethodGet, path, adminToken, nil); response.Code != http.StatusBadRequest {
			t.Fatalf("invalid result %s = %d body %s", path, response.Code, response.Body.String())
		}
	}
	for _, test := range []struct {
		path       string
		total, len int
	}{
		{"/datum/report/list?result=0", 1, 1},
		{"/datum/report/list?fileId=1001", 1, 1},
		{"/datum/bookmarkReport/list?result=0", 1, 1},
		{"/datum/bookmarkReport/list?bookmarkId=55", 1, 1},
	} {
		response := datumJSON(t, engine, http.MethodGet, test.path, adminToken, nil)
		if response.Code != http.StatusOK {
			t.Fatalf("admin %s = %d body %s", test.path, response.Code, response.Body.String())
		}
		body := datumBody(t, response)
		rows := body["rows"].([]interface{})
		if int(body["total"].(float64)) != test.total || len(rows) != test.len {
			t.Fatalf("admin %s body = %s", test.path, response.Body.String())
		}
	}

	// 普通 datum 会话的本人列表仍然可用且不会被要求管理端令牌。
	response := datumJSON(t, engine, http.MethodGet,
		"/datum/report/list?userId="+toDatumString(bobID)+"&pageNum=1&pageSize=10", bobToken, nil)
	if response.Code != http.StatusOK {
		t.Fatalf("own report list = %d body %s", response.Code, response.Body.String())
	}
	response = datumJSON(t, engine, http.MethodGet,
		"/datum/bookmarkReport/list?userId="+toDatumString(bobID)+"&pageNum=1&pageSize=10", bobToken, nil)
	if response.Code != http.StatusOK {
		t.Fatalf("own bookmark report list = %d body %s", response.Code, response.Body.String())
	}
}

// #6: ordinary datum sessions only see type-4 takedown notifications targeted
// at themselves; admins with notification manage permission see the full list.
func TestDatumNotificationType4VisibilityAndAdminManage(t *testing.T) {
	store, db, engine, aliceToken, aliceID := seedNotificationFixture(t)
	seedDatumUser(t, db, "bob", "secret5", "1", false)
	bobID := db.users["bob"].UserID
	bobToken := profileLogin(t, store, engine, "bob", "secret5", "cap-bob")

	db.notifications = append(db.notifications,
		map[string]interface{}{
			"notify_id": int64(1), "notify_type": "4", "title": "alice takedown", "content": "for alice",
			"status": "0", "sort": int64(1), "display_mode": "0",
			"upload_user_id": aliceID, "material_id": int64(1001), "material_title_snapshot": "试卷A.pdf",
		},
		map[string]interface{}{
			"notify_id": int64(2), "notify_type": "4", "title": "bob takedown", "content": "for bob",
			"status": "0", "sort": int64(2), "display_mode": "0",
			"upload_user_id": bobID, "material_id": int64(1002), "material_title_snapshot": "试卷B.pdf",
		},
		map[string]interface{}{
			"notify_id": int64(3), "notify_type": "1", "title": "public notice", "content": "everyone",
			"status": "0", "sort": int64(3), "display_mode": "0",
		},
	)

	// bob 的普通列表只应看到 public + 自己的 type4。
	response := datumJSON(t, engine, http.MethodGet, "/datum/notification/list?pageNum=1&pageSize=10", bobToken, nil)
	if response.Code != http.StatusOK {
		t.Fatalf("bob list status = %d body %s", response.Code, response.Body.String())
	}
	body := datumBody(t, response)
	if body["total"].(float64) != 2 {
		t.Fatalf("bob visible total = %v body %s", body["total"], response.Body.String())
	}
	for _, row := range body["rows"].([]interface{}) {
		item := row.(map[string]interface{})
		if item["notifyType"] == "4" && toDatumInt64(item["uploadUserId"]) != bobID {
			t.Fatalf("bob saw another user's type4 row: %v", item)
		}
	}
	response = datumJSON(t, engine, http.MethodGet, "/datum/notification/list?notifyType=4&pageNum=1&pageSize=10", bobToken, nil)
	body = datumBody(t, response)
	if body["total"].(float64) != 1 || len(body["rows"].([]interface{})) != 1 {
		t.Fatalf("bob type4 list = %s", response.Body.String())
	}

	// 他人 type4 详情按不存在处理；本人与普通通知正常返回。
	if response := datumJSON(t, engine, http.MethodGet, "/datum/notification/1", bobToken, nil); response.Code != http.StatusNotFound {
		t.Fatalf("bob foreign type4 detail = %d body %s", response.Code, response.Body.String())
	}
	if response := datumJSON(t, engine, http.MethodGet, "/datum/notification/2", bobToken, nil); response.Code != http.StatusOK {
		t.Fatalf("bob own type4 detail = %d body %s", response.Code, response.Body.String())
	}
	if response := datumJSON(t, engine, http.MethodGet, "/datum/notification/3", bobToken, nil); response.Code != http.StatusOK {
		t.Fatalf("bob public detail = %d body %s", response.Code, response.Body.String())
	}
	if response := datumJSON(t, engine, http.MethodGet, "/datum/notification/1", aliceToken, nil); response.Code != http.StatusOK {
		t.Fatalf("alice own type4 detail = %d body %s", response.Code, response.Body.String())
	}
	if response := datumJSON(t, engine, http.MethodGet, "/datum/notification/2", aliceToken, nil); response.Code != http.StatusNotFound {
		t.Fatalf("alice foreign type4 detail = %d body %s", response.Code, response.Body.String())
	}
	if response := datumJSON(t, engine, http.MethodGet, "/datum/notification/list", "", nil); response.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous notification list = %d", response.Code)
	}
	if response := datumJSON(t, engine, http.MethodGet, "/datum/notification/1", "", nil); response.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous notification detail = %d", response.Code)
	}

	userToken := issueTestAdminToken(t, store, 2)
	if response := datumJSON(t, engine, http.MethodGet, "/datum/notification/list", userToken, nil); response.Code != http.StatusForbidden {
		t.Fatalf("low-privilege admin list = %d body %s", response.Code, response.Body.String())
	}
	if response := datumJSON(t, engine, http.MethodGet, "/datum/notification/1", userToken, nil); response.Code != http.StatusForbidden {
		t.Fatalf("low-privilege admin detail = %d body %s", response.Code, response.Body.String())
	}

	adminToken := issueTestAdminToken(t, store, 1)
	response = datumJSON(t, engine, http.MethodGet, "/datum/notification/list?pageNum=1&pageSize=10", adminToken, nil)
	if response.Code != http.StatusOK {
		t.Fatalf("admin list = %d body %s", response.Code, response.Body.String())
	}
	body = datumBody(t, response)
	if body["total"].(float64) != 3 || len(body["rows"].([]interface{})) != 3 {
		t.Fatalf("admin full list = %s", response.Body.String())
	}
	if response := datumJSON(t, engine, http.MethodGet, "/datum/notification/1", adminToken, nil); response.Code != http.StatusOK {
		t.Fatalf("admin foreign type4 detail = %d body %s", response.Code, response.Body.String())
	}
	response = datumJSON(t, engine, http.MethodGet, "/datum/notification/list?notifyType=4&pageNum=1&pageSize=10", adminToken, nil)
	if body = datumBody(t, response); body["total"].(float64) != 2 {
		t.Fatalf("admin type4 list = %s", response.Body.String())
	}
}

// #7: favorite relations are session-scoped with pagination and matching total.
func TestDatumBookmarkFavoriteRelationsScopedAndPaginated(t *testing.T) {
	_, db, engine, aliceToken := seedActivityFixture(t)
	for _, pair := range [][2]int64{{55, 7}, {56, 7}, {57, 7}, {55, 8}, {60, 8}} {
		db.bookmarkFavs[pair] = true
	}
	response := datumJSON(t, engine, http.MethodGet,
		"/datum/bookmark/favorite/list?pageNum=1&pageSize=2", aliceToken, nil)
	if response.Code != http.StatusOK {
		t.Fatalf("relation list status = %d body %s", response.Code, response.Body.String())
	}
	body := datumBody(t, response)
	if body["total"].(float64) != 3 {
		t.Fatalf("scoped total = %v body %s", body["total"], response.Body.String())
	}
	rows := body["rows"].([]interface{})
	if len(rows) != 2 {
		t.Fatalf("page1 rows = %d body %s", len(rows), response.Body.String())
	}
	for _, row := range rows {
		if toDatumInt64(row.(map[string]interface{})["userId"]) != 7 {
			t.Fatalf("foreign favorite row leaked: %v", row)
		}
	}
	response = datumJSON(t, engine, http.MethodGet,
		"/datum/bookmark/favorite/list?pageNum=2&pageSize=2", aliceToken, nil)
	body = datumBody(t, response)
	rows = body["rows"].([]interface{})
	if body["total"].(float64) != 3 || len(rows) != 1 || toDatumInt64(rows[0].(map[string]interface{})["bookmarkId"]) != 55 {
		t.Fatalf("page2 = %s", response.Body.String())
	}
	if response := datumJSON(t, engine, http.MethodGet, "/datum/bookmark/favorite/list", "", nil); response.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous relation list = %d", response.Code)
	}
}

// #8: hidden/other-user bookmarks cannot be favorited; owners can favorite
// their own reported bookmark.
func TestDatumBookmarkFavoriteAddRespectsVisibility(t *testing.T) {
	store, db, engine, aliceToken := seedActivityFixture(t)
	bobToken := profileLogin(t, store, engine, "bob", "secret5", "cap-bob")
	seedActivityBookmark(t, db, 55)
	db.bookmarks[55]["status"] = int64(3)
	seedActivityBookmark(t, db, 56)
	db.bookmarks[56]["status"] = int64(0)
	seedActivityBookmark(t, db, 57)
	db.bookmarks[58] = map[string]interface{}{
		"id": int64(58), "user_id": int64(8), "url": "https://example.com/b", "title": "Bob own",
		"description": "", "cover_image": "", "subject": "工具", "resource_type": "tool",
		"collection": "", "status": int64(3), "del_flag": int64(0),
	}

	for _, bookmarkID := range []int64{55, 56} {
		response := datumJSON(t, engine, http.MethodPost, "/datum/bookmark/favorite", bobToken,
			map[string]int64{"bookmarkId": bookmarkID, "userId": 8})
		if response.Code != http.StatusNotFound {
			t.Fatalf("hidden bookmark %d add = %d body %s", bookmarkID, response.Code, response.Body.String())
		}
	}
	if response := datumJSON(t, engine, http.MethodPost, "/datum/bookmark/favorite", bobToken,
		map[string]int64{"bookmarkId": 57, "userId": 8}); response.Code != http.StatusOK {
		t.Fatalf("approved bookmark add = %d body %s", response.Code, response.Body.String())
	}
	if response := datumJSON(t, engine, http.MethodPost, "/datum/bookmark/favorite", aliceToken,
		map[string]int64{"bookmarkId": 55, "userId": 7}); response.Code != http.StatusOK {
		t.Fatalf("owner reported bookmark add = %d body %s", response.Code, response.Body.String())
	}
	if response := datumJSON(t, engine, http.MethodPost, "/datum/bookmark/favorite", bobToken,
		map[string]int64{"bookmarkId": 58, "userId": 8}); response.Code != http.StatusOK {
		t.Fatalf("owner own reported bookmark add = %d body %s", response.Code, response.Body.String())
	}
}

func newDirectAuditEngine(store *Store) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.POST("/datum/report/audit/:reportId", store.datumReportAudit)
	engine.POST("/datum/bookmarkReport/audit/:reportId", store.datumBookmarkReportAudit)
	return engine
}

// #20/#23: reports only transition pending -> settled; delete only pending and
// restores file status only when no other pending report remains; closed
// history does not block a fresh pending report.
func TestDatumFileReportStateMachineRegressions(t *testing.T) {
	store, db, engine, bobToken, _, bobID, _ := seedReportFixture(t)
	seedDatumUser(t, db, "charlie", "secret5", "1", false)
	charlieID := db.users["charlie"].UserID
	charlieToken := profileLogin(t, store, engine, "charlie", "secret5", "cap-charlie")
	auditEngine := newDirectAuditEngine(store)

	createReport := func(token string, userID int64) string {
		t.Helper()
		response := datumJSON(t, engine, http.MethodPost, "/datum/report", token, map[string]interface{}{
			"fileId": int64(1001), "userId": userID, "reason": "违规",
		})
		if response.Code != http.StatusOK {
			t.Fatalf("create report = %d body %s", response.Code, response.Body.String())
		}
		return toDatumString(datumBody(t, response)["data"].(map[string]interface{})["reportId"])
	}
	audit := func(reportID, result string) *httptest.ResponseRecorder {
		t.Helper()
		return datumJSON(t, auditEngine, http.MethodPost,
			"/datum/report/audit/"+reportID, "", map[string]string{"result": result})
	}

	bobReportID := createReport(bobToken, bobID)
	if toDatumInt64(db.files[0]["file_status"]) != 3 {
		t.Fatalf("file status after report = %v", db.files[0]["file_status"])
	}
	charlieReportID := createReport(charlieToken, charlieID)

	if response := audit(bobReportID, "2"); response.Code != http.StatusOK {
		t.Fatalf("audit bob = %d body %s", response.Code, response.Body.String())
	}
	if toDatumInt64(db.files[0]["file_status"]) != 3 {
		t.Fatalf("file restored while charlie still pending: %v", db.files[0]["file_status"])
	}
	if response := audit(bobReportID, "1"); response.Code != http.StatusConflict {
		t.Fatalf("re-audit closed report = %d body %s", response.Code, response.Body.String())
	}
	bobReportRow := findFakeReport(t, db, toDatumInt64(bobReportID))
	if toDatumString(bobReportRow["result"]) != "2" {
		t.Fatalf("closed report re-audit overwrote result: %v", bobReportRow)
	}
	if response := datumJSON(t, engine, http.MethodDelete, "/datum/report/"+bobReportID, bobToken, nil); response.Code != http.StatusNotFound {
		t.Fatalf("delete closed report = %d body %s", response.Code, response.Body.String())
	}
	if len(ctxReportsByID(db, toDatumInt64(bobReportID))) != 1 {
		t.Fatal("closed report was deleted")
	}

	if response := audit(charlieReportID, "2"); response.Code != http.StatusOK {
		t.Fatalf("audit charlie = %d body %s", response.Code, response.Body.String())
	}
	if toDatumInt64(db.files[0]["file_status"]) != 1 {
		t.Fatalf("file status after last pending closed = %v", db.files[0]["file_status"])
	}

	// 已结案历史不阻止新 pending，且新 pending 删除后恢复上架。
	freshReportID := createReport(bobToken, bobID)
	if response := datumJSON(t, engine, http.MethodDelete, "/datum/report/"+freshReportID, bobToken, nil); response.Code != http.StatusOK {
		t.Fatalf("delete fresh pending = %d body %s", response.Code, response.Body.String())
	}
	if toDatumInt64(db.files[0]["file_status"]) != 1 {
		t.Fatalf("file status after pending delete = %v", db.files[0]["file_status"])
	}
	if len(ctxReportsByID(db, toDatumInt64(freshReportID))) != 0 {
		t.Fatal("pending report not deleted")
	}

	// 属实审核置 status=3 并生成下架通知；再次审核被拒绝。
	liableReportID := createReport(bobToken, bobID)
	if response := audit(liableReportID, "1"); response.Code != http.StatusOK {
		t.Fatalf("audit liable = %d body %s", response.Code, response.Body.String())
	}
	if toDatumInt64(db.files[0]["file_status"]) != 3 || len(db.notifications) != 1 {
		t.Fatalf("liable audit file=%v notifications=%d", db.files[0]["file_status"], len(db.notifications))
	}
	if response := audit(liableReportID, "2"); response.Code != http.StatusConflict {
		t.Fatalf("re-audit liable = %d body %s", response.Code, response.Body.String())
	}
}

func findFakeReport(t *testing.T, db *fakeDatumDB, reportID int64) map[string]interface{} {
	t.Helper()
	rows := ctxReportsByID(db, reportID)
	if len(rows) != 1 {
		t.Fatalf("report %d rows = %v", reportID, rows)
	}
	return rows[0]
}

func ctxReportsByID(db *fakeDatumDB, reportID int64) []map[string]interface{} {
	rows := []map[string]interface{}{}
	for _, report := range db.reports {
		if toDatumInt64(report["report_id"]) == reportID {
			rows = append(rows, report)
		}
	}
	return rows
}

// #22/#23: bookmark reports share the same pending-only state machine:
// submit sets status=3 (anonymous invisible), audit/delete are pending-only,
// restore only when no other pending report remains, and closed history allows
// a fresh report.
func TestDatumBookmarkReportStateMachineRegressions(t *testing.T) {
	store, db, engine, bobToken, _, bobID, _ := seedReportFixture(t)
	seedDatumUser(t, db, "charlie", "secret5", "1", false)
	charlieID := db.users["charlie"].UserID
	charlieToken := profileLogin(t, store, engine, "charlie", "secret5", "cap-charlie")
	auditEngine := newDirectAuditEngine(store)
	for _, bookmarkID := range []int64{56, 57} {
		seedActivityBookmark(t, db, bookmarkID)
	}
	db.bookmarks[58] = map[string]interface{}{
		"id": int64(58), "user_id": int64(7), "url": "https://example.com/pending", "title": "Pending",
		"description": "", "cover_image": "", "subject": "工具", "resource_type": "tool",
		"collection": "", "status": int64(0), "del_flag": int64(0),
	}

	reportBookmark := func(token string, userID, bookmarkID int64) string {
		t.Helper()
		response := datumJSON(t, engine, http.MethodPost, "/datum/bookmarkReport", token, map[string]interface{}{
			"bookmarkId": bookmarkID, "userId": userID, "reason": "死链",
		})
		if response.Code != http.StatusOK {
			t.Fatalf("report bookmark %d = %d body %s", bookmarkID, response.Code, response.Body.String())
		}
		return toDatumString(datumBody(t, response)["data"].(map[string]interface{})["reportId"])
	}
	audit := func(reportID, result string) *httptest.ResponseRecorder {
		t.Helper()
		return datumJSON(t, auditEngine, http.MethodPost,
			"/datum/bookmarkReport/audit/"+reportID, "", map[string]string{"result": result})
	}

	// 未审核书签不可举报（对普通用户不可见）。
	if response := datumJSON(t, engine, http.MethodPost, "/datum/bookmarkReport", bobToken, map[string]interface{}{
		"bookmarkId": int64(58), "userId": bobID, "reason": "hidden",
	}); response.Code != http.StatusNotFound {
		t.Fatalf("report hidden bookmark = %d body %s", response.Code, response.Body.String())
	}

	bobReportID := reportBookmark(bobToken, bobID, 55)
	if toDatumInt64(db.bookmarks[55]["status"]) != 3 {
		t.Fatalf("bookmark status after submit = %v", db.bookmarks[55]["status"])
	}
	// 匿名列表不再出现被举报待复审的书签。
	anonymousList := datumJSON(t, engine, http.MethodGet, "/datum/bookmark/list?pageNum=1&pageSize=20", "", nil)
	for _, row := range datumBody(t, anonymousList)["rows"].([]interface{}) {
		if toDatumInt64(row.(map[string]interface{})["id"]) == 55 {
			t.Fatal("reported bookmark remained anonymously visible")
		}
	}
	if response := datumJSON(t, engine, http.MethodPost, "/datum/bookmarkReport", bobToken, map[string]interface{}{
		"bookmarkId": int64(55), "userId": bobID, "reason": "duplicate",
	}); response.Code != http.StatusConflict {
		t.Fatalf("duplicate pending bookmark report = %d body %s", response.Code, response.Body.String())
	}

	// 多举报人：先结案一条不恢复，最后一条结案才恢复 status=1。
	charlieReportID := reportBookmark(charlieToken, charlieID, 55)
	if response := audit(bobReportID, "1"); response.Code != http.StatusOK {
		t.Fatalf("audit bookmark report = %d body %s", response.Code, response.Body.String())
	}
	if len(db.notifications) != 0 {
		t.Fatalf("bookmark audit must not create notifications: %v", db.notifications)
	}
	if toDatumInt64(db.bookmarks[55]["status"]) != 3 {
		t.Fatalf("bookmark restored while charlie pending: %v", db.bookmarks[55]["status"])
	}
	if response := audit(bobReportID, "2"); response.Code != http.StatusConflict {
		t.Fatalf("re-audit closed bookmark report = %d body %s", response.Code, response.Body.String())
	}
	if response := audit(charlieReportID, "2"); response.Code != http.StatusOK {
		t.Fatalf("audit charlie bookmark report = %d body %s", response.Code, response.Body.String())
	}
	if toDatumInt64(db.bookmarks[55]["status"]) != 1 {
		t.Fatalf("bookmark restored after last pending = %v", db.bookmarks[55]["status"])
	}
	if response := datumJSON(t, engine, http.MethodDelete, "/datum/bookmarkReport/"+bobReportID, bobToken, nil); response.Code != http.StatusNotFound {
		t.Fatalf("delete closed bookmark report = %d body %s", response.Code, response.Body.String())
	}

	// 删除 pending 恢复上架。
	pendingReportID := reportBookmark(bobToken, bobID, 57)
	if response := datumJSON(t, engine, http.MethodDelete, "/datum/bookmarkReport/"+pendingReportID, bobToken, nil); response.Code != http.StatusOK {
		t.Fatalf("delete pending bookmark report = %d body %s", response.Code, response.Body.String())
	}
	if toDatumInt64(db.bookmarks[57]["status"]) != 1 {
		t.Fatalf("bookmark status after pending delete = %v", db.bookmarks[57]["status"])
	}

	// 已结案历史允许再次举报同一书签。
	freshReportID := reportBookmark(bobToken, bobID, 55)
	if toDatumInt64(db.bookmarks[55]["status"]) != 3 {
		t.Fatalf("fresh bookmark report status = %v", db.bookmarks[55]["status"])
	}
	if response := audit(freshReportID, "2"); response.Code != http.StatusOK {
		t.Fatalf("audit fresh bookmark report = %d body %s", response.Code, response.Body.String())
	}
	if toDatumInt64(db.bookmarks[55]["status"]) != 1 {
		t.Fatalf("bookmark status after fresh result2 = %v", db.bookmarks[55]["status"])
	}
}

// #24/#17: retired POST returns 405; repeated/range streams converge one
// record; list total==rows and removal deletes it; file/ebook stream responses
// carry the hardening headers on 200 and 206.
func TestDatumDownloadDedupeAndStreamHeadersRegressions(t *testing.T) {
	store, db, engine, token := seedActivityFixture(t)
	localRoot := t.TempDir()
	t.Setenv("KADMIN_MINIO_ENABLED", "false")
	t.Setenv("KADMIN_FILE_LOCAL_ROOT", localRoot)
	target := filepath.Join(localRoot, "E2E", "a.pdf")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("%PDF-e2e-range"), 0o644); err != nil {
		t.Fatal(err)
	}
	db.files[0]["file_url"] = "http://127.0.0.1:29000/ptmj/E2E/a.pdf"

	if response := datumJSON(t, engine, http.MethodPost, "/datum/download", token, map[string]interface{}{
		"fileId": 1001, "userId": 7,
	}); response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("retired POST = %d body %s", response.Code, response.Body.String())
	}
	if response := datumJSON(t, engine, http.MethodPost, "/datum/download", "", map[string]interface{}{
		"fileId": 1001, "userId": 7,
	}); response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("anonymous retired POST = %d body %s", response.Code, response.Body.String())
	}
	if len(db.downloads) != 0 {
		t.Fatalf("retired POST wrote records: %v", db.downloads)
	}

	assertHardened := func(recorder *httptest.ResponseRecorder) {
		t.Helper()
		if value := recorder.Header().Get("X-Content-Type-Options"); value != "nosniff" {
			t.Fatalf("X-Content-Type-Options = %q", value)
		}
		if value := recorder.Header().Get("X-Frame-Options"); value != "DENY" {
			t.Fatalf("X-Frame-Options = %q", value)
		}
		if value := recorder.Header().Get("Content-Security-Policy"); !strings.Contains(value, "default-src 'none'") || !strings.Contains(value, "frame-ancestors 'none'") {
			t.Fatalf("Content-Security-Policy = %q", value)
		}
		if value := recorder.Header().Get("Cache-Control"); !strings.Contains(value, "no-store") {
			t.Fatalf("Cache-Control = %q", value)
		}
	}
	response := datumJSON(t, engine, http.MethodGet, "/datum/download/file?fileId=1001", token, nil)
	if response.Code != http.StatusOK || response.Body.String() != "%PDF-e2e-range" {
		t.Fatalf("first stream = %d body %q", response.Code, response.Body.String())
	}
	assertHardened(response)
	if disposition := response.Header().Get("Content-Disposition"); !strings.HasPrefix(disposition, "attachment") {
		t.Fatalf("disposition = %q", disposition)
	}
	if response.Header().Get("ETag") == "" {
		t.Fatal("file download ETag missing")
	}
	response = datumJSONWithHeaders(t, engine, http.MethodGet, "/datum/download/file?fileId=1001", token, nil,
		map[string]string{"Range": "bytes=0-3"})
	if response.Code != http.StatusPartialContent || response.Body.String() != "%PDF" {
		t.Fatalf("range stream = %d body %q", response.Code, response.Body.String())
	}
	assertHardened(response)
	if len(db.downloads) != 1 {
		t.Fatalf("repeated/range stream created duplicate rows: %v", db.downloads)
	}

	// 旧重复数据：列表 total 与 rows 都按文件去重且一致；按文件删除清除全部匹配记录。
	db.nextDownloadID++
	db.downloads = append(db.downloads, map[string]interface{}{
		"download_id": db.nextDownloadID, "file_id": int64(1001), "user_id": int64(7),
		"creat_time": "2026-09-22 10:00:00",
	})
	response = datumJSON(t, engine, http.MethodPost, "/datum/download", token, map[string]interface{}{
		"fileId": 1001, "userId": 7,
	})
	if response.Code != http.StatusMethodNotAllowed || len(db.downloads) != 2 {
		t.Fatalf("POST after stream = %d rows=%d", response.Code, len(db.downloads))
	}
	response = datumJSON(t, engine, http.MethodGet, "/datum/desktop/download/list/7?pageNum=1&pageSize=10", token, nil)
	body := datumBody(t, response)
	rows := body["rows"].([]interface{})
	if body["total"].(float64) != 1 || len(rows) != 1 {
		t.Fatalf("deduped download list = %s", response.Body.String())
	}
	if response := datumJSON(t, engine, http.MethodDelete, "/datum/desktop/download/7/1001", token, nil); response.Code != http.StatusOK {
		t.Fatalf("download remove = %d body %s", response.Code, response.Body.String())
	}
	if len(db.downloads) != 0 {
		t.Fatalf("download removal left rows: %v", db.downloads)
	}

	// ebook stream headers (200 + 206).
	seedEbook(db, 2001, 7, "Go Book", "author", "epub", "test", 1)
	ebookTarget := filepath.Join(localRoot, "books", "go.epub")
	if err := os.MkdirAll(filepath.Dir(ebookTarget), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ebookTarget, []byte("PK-ebook-range"), 0o644); err != nil {
		t.Fatal(err)
	}
	response = datumJSON(t, engine, http.MethodGet, "/datum/download/ebook?ebookId=2001", token, nil)
	if response.Code != http.StatusOK || response.Body.String() != "PK-ebook-range" {
		t.Fatalf("ebook stream = %d body %q", response.Code, response.Body.String())
	}
	assertHardened(response)
	response = datumJSONWithHeaders(t, engine, http.MethodGet, "/datum/download/ebook?ebookId=2001", token, nil,
		map[string]string{"Range": "bytes=0-1"})
	if response.Code != http.StatusPartialContent || response.Body.String() != "PK" {
		t.Fatalf("ebook range stream = %d body %q", response.Code, response.Body.String())
	}
	assertHardened(response)
	_ = store
}
