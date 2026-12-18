package kadmin

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// profileLogin logs the seeded user in and returns the bearer token.
func profileLogin(t *testing.T, store *Store, engine *gin.Engine, username, password, captchaUUID string) string {
	t.Helper()
	seedDatumCaptcha(t, store, captchaUUID)
	recorder := datumJSON(t, engine, http.MethodPost, "/datum/user/login", "", map[string]string{
		"username": username, "password": password, "code": "123456", "uuid": captchaUUID,
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("login status = %d body %s", recorder.Code, recorder.Body.String())
	}
	return datumBody(t, recorder)["data"].(map[string]interface{})["token"].(string)
}

func TestDatumProfileReadAndStats(t *testing.T) {
	store, db := newDatumAuthStore(t, nil)
	seedDatumUser(t, db, "alice", "secret5", "1", false)
	engine := datumEngine(t, store)
	token := profileLogin(t, store, engine, "alice", "secret5", "cap-1")

	recorder := datumJSON(t, engine, http.MethodGet, "/datum/desktop/user/profile", token, nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("profile status = %d body %s", recorder.Code, recorder.Body.String())
	}
	profile := datumBody(t, recorder)["data"].(map[string]interface{})
	if profile["userName"] != "alice" || profile["userId"].(float64) != 7 || profile["count"].(float64) != 3 {
		t.Fatalf("profile = %v", profile)
	}

	recorder = datumJSON(t, engine, http.MethodGet, "/datum/desktop/user/profile/stats", token, nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("stats status = %d body %s", recorder.Code, recorder.Body.String())
	}
	stats := datumBody(t, recorder)["data"].(map[string]interface{})
	// fake 返回固定计数：uploads=user.Count(3)、downloads=5、fileFav=3、bookmarkFav=2
	if stats["uploadCount"].(float64) != 3 || stats["downloadCount"].(float64) != 5 ||
		stats["favoriteCount"].(float64) != 5 || stats["fileFavoriteCount"].(float64) != 3 ||
		stats["bookmarkFavoriteCount"].(float64) != 2 {
		t.Fatalf("stats = %v", stats)
	}

	// 未登录访问 → 401
	if recorder := datumJSON(t, engine, http.MethodGet, "/datum/desktop/user/profile", "", nil); recorder.Code != http.StatusUnauthorized {
		t.Fatalf("no-token status = %d", recorder.Code)
	}
}

func TestDatumUpdateUserNameAndAvatar(t *testing.T) {
	store, db := newDatumAuthStore(t, nil)
	seedDatumUser(t, db, "alice", "secret5", "1", false)
	seedDatumUser(t, db, "bob", "secret5", "1", false)
	engine := datumEngine(t, store)
	token := profileLogin(t, store, engine, "alice", "secret5", "cap-1")

	// 改名成功
	recorder := datumJSON(t, engine, http.MethodPut, "/datum/desktop/user/profile/username", token, map[string]string{"userName": "alice2"})
	if recorder.Code != http.StatusOK {
		t.Fatalf("rename status = %d body %s", recorder.Code, recorder.Body.String())
	}
	if db.users["alice2"] == nil || db.users["alice2"].UserName != "alice2" {
		t.Fatalf("user_name = %q", db.userNameByID(7))
	}

	// 与已有用户重名 → 409
	recorder = datumJSON(t, engine, http.MethodPut, "/datum/desktop/user/profile/username", token, map[string]string{"userName": "bob"})
	if recorder.Code != http.StatusConflict {
		t.Fatalf("duplicate status = %d body %s", recorder.Code, recorder.Body.String())
	}

	// 空名 → 400
	recorder = datumJSON(t, engine, http.MethodPut, "/datum/desktop/user/profile/username", token, map[string]string{"userName": "  "})
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("empty status = %d", recorder.Code)
	}

	// 头像地址更新
	recorder = datumJSON(t, engine, http.MethodPut, "/datum/desktop/user/profile/avatar", token, map[string]string{"avatar": "/avatar/new.png"})
	if recorder.Code != http.StatusOK {
		t.Fatalf("avatar status = %d body %s", recorder.Code, recorder.Body.String())
	}
	if db.findUserByID(7).Avatar != "/avatar/new.png" {
		t.Fatalf("avatar = %q", db.findUserByID(7).Avatar)
	}
}

func TestDatumUpdateUserNameRejectsChineseAndCaseVariantDuplicates(t *testing.T) {
	store, db := newDatumAuthStore(t, nil)
	seedDatumUser(t, db, "alice", "secret5", "1", false)
	seedDatumUser(t, db, "bob", "secret5", "1", false)
	engine := datumEngine(t, store)
	token := profileLogin(t, store, engine, "alice", "secret5", "cap-rename-guard")

	for _, name := range []string{"张三", "alice张"} {
		recorder := datumJSON(t, engine, http.MethodPut, "/datum/desktop/user/profile/username", token, map[string]string{"userName": name})
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("rename to %q status = %d body %s", name, recorder.Code, recorder.Body.String())
		}
		if db.findUserByID(7).UserName != "alice" {
			t.Fatalf("rejected chinese rename changed stored name to %q", db.findUserByID(7).UserName)
		}
	}
	if recorder := datumJSON(t, engine, http.MethodPut, "/datum/desktop/user/profile/username", token, map[string]string{"userName": "BOB"}); recorder.Code != http.StatusConflict {
		t.Fatalf("case-variant duplicate rename status = %d body %s", recorder.Code, recorder.Body.String())
	}
	if db.findUserByID(7).UserName != "alice" {
		t.Fatalf("case-variant clash changed stored name to %q", db.findUserByID(7).UserName)
	}
}

func TestDatumLegacyChineseProfileStaysReadableAndRenamesAreRejected(t *testing.T) {
	store, db := newDatumAuthStore(t, nil)
	seedDatumUser(t, db, "张三", "legacy-pass", "1", true)
	engine := datumEngine(t, store)
	token := profileLogin(t, store, engine, "张三", "legacy-pass", "cap-legacy-profile")

	recorder := datumJSON(t, engine, http.MethodGet, "/datum/desktop/user/profile", token, nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("legacy profile status = %d body %s", recorder.Code, recorder.Body.String())
	}
	if datumBody(t, recorder)["data"].(map[string]interface{})["userName"] != "张三" {
		t.Fatalf("legacy profile = %s", recorder.Body.String())
	}
	recorder = datumJSON(t, engine, http.MethodPut, "/datum/desktop/user/profile/username", token, map[string]string{"userName": "李四"})
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("legacy rename to chinese status = %d body %s", recorder.Code, recorder.Body.String())
	}
	if db.users["张三"] == nil || db.users["张三"].UserName != "张三" {
		t.Fatal("legacy chinese account was renamed or removed")
	}
	recorder = datumJSON(t, engine, http.MethodPut, "/datum/desktop/user/profile/avatar", token, map[string]string{"avatar": "/avatar/legacy.png"})
	if recorder.Code != http.StatusOK {
		t.Fatalf("legacy avatar update status = %d body %s", recorder.Code, recorder.Body.String())
	}
}

func TestDatumProfileSecurityResetRatesAndLocks(t *testing.T) {
	t.Run("account rate limit", func(t *testing.T) {
		store, db := newDatumAuthStore(t, map[string]string{
			"security.reset_password_account_rate_limit": "1",
			"security.reset_password_ip_rate_limit":      "50",
		})
		seedDatumUser(t, db, "alice", "secret5", "1", true)
		engine := datumEngine(t, store)
		token := profileLogin(t, store, engine, "alice", "secret5", "cap-profile-rl-1")
		reset := func(token, newPassword string) *httptest.ResponseRecorder {
			return datumJSON(t, engine, http.MethodPut, "/datum/desktop/user/profile/password/by-security", token, map[string]string{
				"securityAnswerOne": "a1", "securityAnswerTwo": "a2", "securityAnswerThree": "a3",
				"newPassword": newPassword,
			})
		}
		if recorder := reset(token, "new-pass-1"); recorder.Code != http.StatusOK {
			t.Fatalf("first profile reset status = %d body %s", recorder.Code, recorder.Body.String())
		}
		if !verifyDatumSecret(db.users["alice"].Password, "new-pass-1") {
			t.Fatal("first profile reset did not update password")
		}
		newToken := profileLogin(t, store, engine, "alice", "new-pass-1", "cap-profile-rl-2")
		recorder := reset(newToken, "new-pass-2")
		if recorder.Code != http.StatusTooManyRequests {
			t.Fatalf("second profile reset status = %d, want 429 body %s", recorder.Code, recorder.Body.String())
		}
		if recorder.Header().Get("Retry-After") == "" {
			t.Fatal("429 profile reset must carry Retry-After")
		}
		if !verifyDatumSecret(db.users["alice"].Password, "new-pass-1") {
			t.Fatal("rate-limited profile reset changed password")
		}
	})

	t.Run("answer failure lock", func(t *testing.T) {
		store, db := newDatumAuthStore(t, map[string]string{
			"security.security_answer_failure_threshold": "2",
		})
		seedDatumUser(t, db, "alice", "secret5", "1", true)
		engine := datumEngine(t, store)
		token := profileLogin(t, store, engine, "alice", "secret5", "cap-profile-lock")
		attempt := func(answer, newPassword string) *httptest.ResponseRecorder {
			return datumJSON(t, engine, http.MethodPut, "/datum/desktop/user/profile/password/by-security", token, map[string]string{
				"securityAnswerOne": answer, "securityAnswerTwo": "a2", "securityAnswerThree": "a3",
				"newPassword": newPassword,
			})
		}
		if recorder := attempt("wrong", "new-pass-1"); recorder.Code != http.StatusBadRequest {
			t.Fatalf("first wrong profile answer status = %d body %s", recorder.Code, recorder.Body.String())
		}
		recorder := attempt("wrong", "new-pass-2")
		if recorder.Code != http.StatusTooManyRequests {
			t.Fatalf("second wrong profile answer status = %d, want 429 body %s", recorder.Code, recorder.Body.String())
		}
		if recorder.Header().Get("Retry-After") == "" {
			t.Fatal("profile answer lock 429 must carry Retry-After")
		}
		if recorder := attempt("a1", "new-pass-3"); recorder.Code != http.StatusTooManyRequests {
			t.Fatalf("correct profile answer while locked status = %d, want 429 body %s", recorder.Code, recorder.Body.String())
		}
		if !verifyDatumSecret(db.users["alice"].Password, "secret5") {
			t.Fatal("locked profile account password was modified")
		}
	})
}

func TestDatumUploadAvatarStoresLocally(t *testing.T) {
	store, db := newDatumAuthStore(t, nil)
	seedDatumUser(t, db, "alice", "secret5", "1", false)
	engine := datumEngine(t, store)
	token := profileLogin(t, store, engine, "alice", "secret5", "cap-1")
	rankBefore := datumJSON(t, engine, http.MethodGet, "/datum/user/rank", "", nil)
	rankHash := treeHashOf(t, datumBody(t, rankBefore))

	localRoot := t.TempDir()
	t.Setenv("KADMIN_MINIO_ENABLED", "false")
	t.Setenv("KADMIN_DATUM_AVATAR_LOCAL_ROOT", localRoot)

	png := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0, 0, 0, 0}
	var payload bytes.Buffer
	writer := multipart.NewWriter(&payload)
	part, err := writer.CreateFormFile("file", "avatar.png")
	if err != nil {
		t.Fatalf("form file: %v", err)
	}
	if _, err := part.Write(png); err != nil {
		t.Fatalf("write part: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}

	request := httptest.NewRequest(http.MethodPost, "/datum/desktop/user/profile/avatar/upload", bytes.NewReader(payload.Bytes()))
	request.Header.Set("Content-Type", writer.FormDataContentType())
	request.Header.Set("Authorization", "Bearer "+token)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("upload status = %d body %s", recorder.Code, recorder.Body.String())
	}
	data := datumBody(t, recorder)["data"].(map[string]interface{})
	url, _ := data["url"].(string)
	if !strings.HasPrefix(url, "/api/uploads/avatars/datum/") || !strings.HasSuffix(url, ".png") {
		t.Fatalf("url = %q", url)
	}
	if data["storage"] != "local" {
		t.Fatalf("storage = %v", data["storage"])
	}
	// 文件确实落盘
	relative := strings.TrimPrefix(strings.TrimPrefix(url, "/api/uploads/"), "avatars/datum/")
	written, err := os.ReadFile(filepath.Join(localRoot, "avatars", "datum", relative))
	if err != nil || !bytes.Equal(written, png) {
		t.Fatalf("stored file mismatch: %v", err)
	}
	if !strings.HasPrefix(db.users["alice"].Avatar, "/api/uploads/avatars/datum/") {
		t.Fatalf("user avatar = %q", db.users["alice"].Avatar)
	}
	rankAfter := datumJSON(t, engine, http.MethodGet, "/datum/user/rank?hash="+rankHash, "", nil)
	rank := datumBody(t, rankAfter)
	if rank["unchanged"] != false || treeHashOf(t, rank) == rankHash {
		t.Fatalf("avatar upload did not invalidate rank: %s", rankAfter.Body.String())
	}
	if rank["data"].([]interface{})[0].(map[string]interface{})["avatar"] != url {
		t.Fatalf("rank avatar does not match uploaded avatar: %s", rankAfter.Body.String())
	}

	// 非图片 → 400
	var textPayload bytes.Buffer
	textWriter := multipart.NewWriter(&textPayload)
	textPart, _ := textWriter.CreateFormFile("file", "note.txt")
	_, _ = textPart.Write([]byte("plain text"))
	_ = textWriter.Close()
	request = httptest.NewRequest(http.MethodPost, "/datum/desktop/user/profile/avatar/upload", bytes.NewReader(textPayload.Bytes()))
	request.Header.Set("Content-Type", textWriter.FormDataContentType())
	request.Header.Set("Authorization", "Bearer "+token)
	recorder = httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("non-image status = %d", recorder.Code)
	}
}

func TestDatumPasswordVerifyAndUpdate(t *testing.T) {
	store, db := newDatumAuthStore(t, nil)
	seedDatumUser(t, db, "alice", "secret5", "1", false)
	engine := datumEngine(t, store)
	token := profileLogin(t, store, engine, "alice", "secret5", "cap-1")
	otherToken := profileLogin(t, store, engine, "alice", "secret5", "cap-2")

	// 错误密码 → 400
	recorder := datumJSON(t, engine, http.MethodPost, "/datum/desktop/user/profile/password/verify", token, map[string]string{"password": "wrong"})
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("wrong verify status = %d", recorder.Code)
	}
	// 正确密码 → 200
	recorder = datumJSON(t, engine, http.MethodPost, "/datum/desktop/user/profile/password/verify", token, map[string]string{"password": "secret5"})
	if recorder.Code != http.StatusOK {
		t.Fatalf("verify status = %d", recorder.Code)
	}

	// 修改密码：旧密码错误 → 400
	recorder = datumJSON(t, engine, http.MethodPut, "/datum/desktop/user/profile/password", token, map[string]string{"oldPassword": "wrong", "newPassword": "brand-new-1"})
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("wrong old status = %d", recorder.Code)
	}
	// 新密码过短 → 400
	recorder = datumJSON(t, engine, http.MethodPut, "/datum/desktop/user/profile/password", token, map[string]string{"oldPassword": "secret5", "newPassword": "123"})
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("short new status = %d", recorder.Code)
	}
	// 正常修改
	recorder = datumJSON(t, engine, http.MethodPut, "/datum/desktop/user/profile/password", token, map[string]string{"oldPassword": "secret5", "newPassword": "brand-new-1"})
	if recorder.Code != http.StatusOK {
		t.Fatalf("update status = %d body %s", recorder.Code, recorder.Body.String())
	}
	if !verifyDatumSecret(db.users["alice"].Password, "brand-new-1") {
		t.Fatal("password hash not updated")
	}

	// 改密后所有旧会话都必须失效。
	recorder = datumJSON(t, engine, http.MethodPost, "/datum/desktop/user/profile/password/verify", token, map[string]string{"password": "secret5"})
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("stale verify status = %d", recorder.Code)
	}
	if recorder = datumJSON(t, engine, http.MethodGet, "/datum/user/getInfo", otherToken, nil); recorder.Code != http.StatusUnauthorized {
		t.Fatalf("other session after password change = %d", recorder.Code)
	}
	newToken := profileLogin(t, store, engine, "alice", "brand-new-1", "cap-3")
	if recorder = datumJSON(t, engine, http.MethodGet, "/datum/user/getInfo", newToken, nil); recorder.Code != http.StatusOK {
		t.Fatalf("new session after password change = %d", recorder.Code)
	}
}

func TestDatumSecurityReadUpdateAndAnswerVerify(t *testing.T) {
	store, db := newDatumAuthStore(t, nil)
	seedDatumUser(t, db, "alice", "secret5", "1", true)
	engine := datumEngine(t, store)
	token := profileLogin(t, store, engine, "alice", "secret5", "cap-1")

	// 读取密保问题（不返回答案）
	recorder := datumJSON(t, engine, http.MethodGet, "/datum/desktop/user/profile/security", token, nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("security status = %d body %s", recorder.Code, recorder.Body.String())
	}
	questions := datumBody(t, recorder)["data"].(map[string]interface{})["questions"].([]interface{})
	if len(questions) != 3 || questions[0] != "你小学的名字" {
		t.Fatalf("questions = %v", questions)
	}
	if strings.Contains(recorder.Body.String(), "answer") {
		t.Fatal("security read must not leak answers")
	}

	// 单答案校验：a2 命中 / miss 不命中
	recorder = datumJSON(t, engine, http.MethodPost, "/datum/desktop/user/profile/security/answer/verify", token, map[string]string{"answer": "a2"})
	if recorder.Code != http.StatusOK || datumBody(t, recorder)["data"].(map[string]interface{})["verified"] != true {
		t.Fatalf("answer verify = %s", recorder.Body.String())
	}
	recorder = datumJSON(t, engine, http.MethodPost, "/datum/desktop/user/profile/security/answer/verify", token, map[string]string{"answer": "nope"})
	if datumBody(t, recorder)["data"].(map[string]interface{})["verified"] != false {
		t.Fatalf("answer miss = %s", recorder.Body.String())
	}

	// 更新密保
	recorder = datumJSON(t, engine, http.MethodPut, "/datum/desktop/user/profile/security", token, map[string]string{
		"securityQuestionOne": "新问题1", "securityAnswerOne": "n1",
		"securityQuestionTwo": "新问题2", "securityAnswerTwo": "n2",
		"securityQuestionThree": "新问题3", "securityAnswerThree": "n3",
	})
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("security update without password = %d", recorder.Code)
	}
	recorder = datumJSON(t, engine, http.MethodPut, "/datum/desktop/user/profile/security", token, map[string]string{
		"password":            "secret5",
		"securityQuestionOne": "新问题1", "securityAnswerOne": "n1",
		"securityQuestionTwo": "新问题2", "securityAnswerTwo": "n2",
		"securityQuestionThree": "新问题3", "securityAnswerThree": "n3",
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("security update status = %d body %s", recorder.Code, recorder.Body.String())
	}
	row := db.security[7]
	if row[0] != "新问题1|新问题2|新问题3" {
		t.Fatalf("questions row = %q", row[0])
	}
	parts := strings.Split(row[1], "|")
	if !verifyDatumSecret(parts[0], "n1") || !verifyDatumSecret(parts[2], "n3") {
		t.Fatal("answers not re-hashed")
	}

	// 已登录密保重置密码
	recorder = datumJSON(t, engine, http.MethodPut, "/datum/desktop/user/profile/password/by-security", token, map[string]string{
		"securityAnswerOne": "n1", "securityAnswerTwo": "n2", "securityAnswerThree": "n3",
		"newPassword": "reset-by-sec-1",
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("reset status = %d body %s", recorder.Code, recorder.Body.String())
	}
	if !verifyDatumSecret(db.users["alice"].Password, "reset-by-sec-1") {
		t.Fatal("password not reset")
	}
	if recorder = datumJSON(t, engine, http.MethodGet, "/datum/user/getInfo", token, nil); recorder.Code != http.StatusUnauthorized {
		t.Fatalf("session after security reset = %d", recorder.Code)
	}
	newToken := profileLogin(t, store, engine, "alice", "reset-by-sec-1", "cap-2")
	// 错误答案 → 400
	recorder = datumJSON(t, engine, http.MethodPut, "/datum/desktop/user/profile/password/by-security", newToken, map[string]string{
		"securityAnswerOne": "bad", "securityAnswerTwo": "n2", "securityAnswerThree": "n3",
		"newPassword": "another-new-1",
	})
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("bad answers status = %d", recorder.Code)
	}
}
