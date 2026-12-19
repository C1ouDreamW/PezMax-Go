package kadmin

import (
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/GoAdminGroup/go-admin/internal/kadmin/platform/avatar"
	"github.com/GoAdminGroup/go-admin/internal/kadmin/platform/secrets"
	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
)

// Datum (PezMax desktop client) identity: an intentionally simple, self
// contained session scheme. It deliberately does NOT share the admin JWT
// machinery — the desktop gets an opaque bearer token backed by Redis with a
// five-day TTL, enough for basic constraints (captcha, login throttling,
// banned-status checks) against the existing ptmj_user table.

const (
	datumSessionTTLDefault = 120 * time.Hour // 5 days per the migration spec
	datumResetTicketTTL    = 10 * time.Minute
	datumSessionTTLKey     = "KADMIN_DATUM_SESSION_TTL"
	datumRole              = "ptmj_user"
)

var (
	errDatumSessionInvalid = errors.New("datum session invalid")
	errDatumUserDisabled   = errors.New("datum user disabled")
	errDatumUserNotFound   = errors.New("datum user not found")
)

type datumIdentity struct {
	keyPrefix  string
	redis      redisDoer
	sessionTTL time.Duration
}

func newDatumIdentity(keyPrefix string, redis redisDoer, sessionTTL time.Duration) *datumIdentity {
	if sessionTTL <= 0 {
		sessionTTL = datumSessionTTLDefault
	}
	return &datumIdentity{keyPrefix: keyPrefix, redis: redis, sessionTTL: sessionTTL}
}

func datumSessionTTL() time.Duration {
	if parsed, err := time.ParseDuration(strings.TrimSpace(os.Getenv(datumSessionTTLKey))); err == nil && parsed > time.Minute {
		return parsed
	}
	return datumSessionTTLDefault
}

func (d *datumIdentity) sessionKey(token string) string {
	return d.keyPrefix + ":datum:session:" + tokenHash(token)
}

// IssueSession mints an opaque bearer token bound to a ptmj_user id.
func (d *datumIdentity) IssueSession(userID int64, passwordHash string) (string, time.Time, error) {
	if userID <= 0 || passwordHash == "" {
		return "", time.Time{}, errDatumSessionInvalid
	}
	token, err := randomHex(32)
	if err != nil {
		return "", time.Time{}, err
	}
	expiresAt := time.Now().Add(d.sessionTTL)
	result, err := d.redis.do("SET", d.sessionKey(token), strconv.FormatInt(userID, 10)+":"+tokenHash(passwordHash), "EX", durationSeconds(d.sessionTTL))
	if err != nil {
		return "", time.Time{}, err
	}
	if result != "OK" {
		return "", time.Time{}, errors.New("datum session was not stored")
	}
	return token, expiresAt, nil
}

// ResolveSession maps a bearer token back to its ptmj_user id.
func (d *datumIdentity) ResolveSession(token string) (int64, error) {
	userID, _, err := d.resolveSessionRecord(token)
	return userID, err
}

func (d *datumIdentity) resolveSessionRecord(token string) (int64, string, error) {
	result, err := d.redis.do("GET", d.sessionKey(token))
	if errors.Is(err, errRedisNil) {
		return 0, "", errDatumSessionInvalid
	}
	if err != nil {
		return 0, "", err
	}
	value, ok := result.(string)
	if !ok {
		return 0, "", errDatumSessionInvalid
	}
	parts := strings.SplitN(value, ":", 2)
	if len(parts) != 2 || len(parts[1]) != 64 {
		return 0, "", errDatumSessionInvalid
	}
	userID, parseErr := strconv.ParseInt(parts[0], 10, 64)
	if parseErr != nil || userID <= 0 {
		return 0, "", errDatumSessionInvalid
	}
	return userID, parts[1], nil
}

func (d *datumIdentity) RevokeSession(token string) error {
	_, err := d.redis.do("DEL", d.sessionKey(token))
	return err
}

// Password recovery is a two-step flow sharing one single-use captcha: the
// first step (securityQuestions) consumes the captcha and mints a short-lived
// ticket bound to uuid + numeric user_id; the second step
// (resetPasswordBySecurity) consumes the ticket instead of the captcha. Keying
// and value both use user_id so a ticket issued for one account cannot be
// replayed against a case-variant (or any other) account.
func (d *datumIdentity) resetTicketKey(uuid string, userID int64) string {
	return d.keyPrefix + ":datum:reset:" + tokenHash(uuid+":"+strconv.FormatInt(userID, 10))
}

func (d *datumIdentity) IssueResetTicket(uuid string, userID int64) error {
	if userID <= 0 {
		return errDatumUserNotFound
	}
	result, err := d.redis.do("SET", d.resetTicketKey(uuid, userID), strconv.FormatInt(userID, 10), "EX", durationSeconds(datumResetTicketTTL))
	if err != nil {
		return err
	}
	if result != "OK" {
		return errors.New("datum reset ticket was not stored")
	}
	return nil
}

func (d *datumIdentity) ConsumeResetTicket(uuid string, userID int64) (bool, error) {
	if userID <= 0 {
		return false, nil
	}
	result, err := d.redis.do("GETDEL", d.resetTicketKey(uuid, userID))
	if errors.Is(err, errRedisNil) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	value, ok := result.(string)
	return ok && value == strconv.FormatInt(userID, 10), nil
}

// ---------------------------------------------------------------------------
// ptmj_user / ptmj_security access (small dedicated queries; the generated
// CRUD module has no username lookup or password updates)
// ---------------------------------------------------------------------------

type datumDB interface {
	Query(query string, args ...interface{}) ([]map[string]interface{}, error)
	Exec(query string, args ...interface{}) (sql.Result, error)
}

type datumUser struct {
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

type datumUserRepo struct {
	conn datumDB
}

const datumUserColumns = "user_id, user_name, password, avatar, count, status, creat_by, create_time, update_by, update_time, remark"

func (r *datumUserRepo) scanUser(row map[string]interface{}) *datumUser {
	return &datumUser{
		UserID:     toDatumInt64(row["user_id"]),
		UserName:   toDatumString(row["user_name"]),
		Password:   toDatumString(row["password"]),
		Avatar:     toDatumString(row["avatar"]),
		Count:      toDatumInt64(row["count"]),
		Status:     toDatumString(row["status"]),
		CreatBy:    toDatumString(row["creat_by"]),
		CreateTime: datumTimeString(row["create_time"]),
		UpdateBy:   toDatumString(row["update_by"]),
		UpdateTime: datumTimeString(row["update_time"]),
		Remark:     toDatumString(row["remark"]),
	}
}

// datumTimeString renders timestamp columns (time.Time from PG, preformatted
// strings from tests) in the RuoYi-facing "yyyy-MM-dd HH:mm:ss" shape.
func datumTimeString(value interface{}) string {
	if parsed, ok := value.(time.Time); ok {
		return parsed.Format("2006-01-02 15:04:05")
	}
	return toDatumString(value)
}

func (r *datumUserRepo) findByUserName(userName string) (*datumUser, error) {
	rows, err := r.conn.Query(`SELECT `+datumUserColumns+` FROM ptmj_user WHERE user_name = ?`, strings.TrimSpace(userName))
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, errDatumUserNotFound
	}
	return r.scanUser(rows[0]), nil
}

// findByUserNameFold is used only for creation/rename uniqueness checks. Login
// and recovery keep the exact lookup above so historical case-variant accounts
// remain addressable by their exact stored spelling. excludeUserID skips the
// account being renamed so self-updates do not collide with themselves.
func (r *datumUserRepo) findByUserNameFold(userName string, excludeUserID int64) (*datumUser, error) {
	rows, err := r.conn.Query(`SELECT `+datumUserColumns+` FROM ptmj_user WHERE LOWER(user_name) = LOWER(?) AND user_id <> ? LIMIT 1`, strings.TrimSpace(userName), excludeUserID)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, errDatumUserNotFound
	}
	return r.scanUser(rows[0]), nil
}

func (r *datumUserRepo) findByUserID(userID int64) (*datumUser, error) {
	rows, err := r.conn.Query(`SELECT `+datumUserColumns+` FROM ptmj_user WHERE user_id = ?`, userID)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, errDatumUserNotFound
	}
	return r.scanUser(rows[0]), nil
}

var errDatumQuestionTooLong = errors.New("密保问题过长，请精简后重试")

// encryptDatumSecurityQuestion 统一校验三组密保问题明文字符数与加密后落库长度，
// 确保超出 ptmj_security.question varchar(2048) 上限时返回 400 校验错误而非数据库 500。
func encryptDatumSecurityQuestion(question string) (string, error) {
	if len([]rune(question)) > secrets.MaxPlainQuestionRunes {
		return "", errDatumQuestionTooLong
	}
	stored, err := secrets.EncryptFromEnv(question)
	if err != nil {
		return "", err
	}
	if len(stored) > secrets.MaxEncryptedQuestionLen {
		return "", errDatumQuestionTooLong
	}
	return stored, nil
}

func (r *datumUserRepo) createWithSecurity(userName, passwordHash, avatar, question, answer string) (int64, error) {
	storedQuestion, err := encryptDatumSecurityQuestion(question)
	if err != nil {
		return 0, err
	}
	rows, err := r.conn.Query(`WITH created_user AS (
		INSERT INTO ptmj_user (user_name, password, avatar, status, count, create_time, update_time)
		VALUES (?, ?, ?, '1', 0, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP) RETURNING user_id
	), created_security AS (
		INSERT INTO ptmj_security (user_id, question, answer, create_time, update_time)
		SELECT user_id, ?, ?, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP FROM created_user RETURNING user_id
	)
	SELECT user_id FROM created_security`,
		strings.TrimSpace(userName), passwordHash, avatar, storedQuestion, answer)
	if err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, errors.New("registration insert returned no id")
	}
	return toDatumInt64(rows[0]["user_id"]), nil
}

func (r *datumUserRepo) updatePassword(userID int64, passwordHash string) error {
	_, err := r.conn.Exec(`UPDATE ptmj_user SET password = ?, update_time = CURRENT_TIMESTAMP WHERE user_id = ?`, passwordHash, userID)
	return err
}

func (r *datumUserRepo) updateUserName(userID int64, userName string) error {
	result, err := r.conn.Exec(`UPDATE ptmj_user SET user_name = ?, update_time = CURRENT_TIMESTAMP WHERE user_id = ?`, userName, userID)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return errDatumUserNotFound
	}
	return nil
}

func (r *datumUserRepo) updateAvatar(userID int64, avatar string) error {
	result, err := r.conn.Exec(`UPDATE ptmj_user SET avatar = ?, update_time = CURRENT_TIMESTAMP WHERE user_id = ?`, avatar, userID)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return errDatumUserNotFound
	}
	return nil
}

// updateSecurity upserts the pipe-separated Q/A row (answers arrive
// pre-hashed; questions are validated and encrypted via encryptDatumSecurityQuestion).
func (r *datumUserRepo) updateSecurity(userID int64, question, answer string) error {
	storedQuestion, err := encryptDatumSecurityQuestion(question)
	if err != nil {
		return err
	}
	_, err = r.conn.Exec(`INSERT INTO ptmj_security (user_id, question, answer, create_time, update_time)
		VALUES (?, ?, ?, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)
		ON CONFLICT (user_id) DO UPDATE SET question = EXCLUDED.question, answer = EXCLUDED.answer, update_time = CURRENT_TIMESTAMP`,
		userID, storedQuestion, answer)
	return err
}

// securityRow reads the pipe-separated Q/A row, transparently decrypting
// AES-GCM question ciphertexts while remaining compatible with legacy plaintext rows.
func (r *datumUserRepo) securityRow(userID int64) (question, answer string, found bool, err error) {
	rows, err := r.conn.Query(`SELECT question, answer FROM ptmj_security WHERE user_id = ?`, userID)
	if err != nil {
		return "", "", false, err
	}
	if len(rows) == 0 {
		return "", "", false, nil
	}
	rawQuestion := toDatumString(rows[0]["question"])
	plainQuestion, decErr := secrets.DecryptFromEnv(rawQuestion)
	if decErr != nil {
		return "", "", false, decErr
	}
	return plainQuestion, toDatumString(rows[0]["answer"]), true, nil
}

func toDatumInt64(value interface{}) int64 {
	switch typed := value.(type) {
	case int64:
		return typed
	case int:
		return int64(typed)
	case float64:
		return int64(typed)
	case []byte:
		parsed, _ := strconv.ParseInt(strings.TrimSpace(string(typed)), 10, 64)
		return parsed
	case string:
		parsed, _ := strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
		return parsed
	default:
		return 0
	}
}

func toDatumString(value interface{}) string {
	switch typed := value.(type) {
	case string:
		return typed
	case []byte:
		return string(typed)
	default:
		if value == nil {
			return ""
		}
		return fmt.Sprintf("%v", value)
	}
}

// ---------------------------------------------------------------------------
// password / answer verification (BCrypt with legacy plaintext fallback per
// the migration spec)
// ---------------------------------------------------------------------------

func verifyDatumSecret(stored, candidate string) bool {
	if stored == "" || candidate == "" {
		return false
	}
	if strings.HasPrefix(stored, "$2a$") || strings.HasPrefix(stored, "$2b$") || strings.HasPrefix(stored, "$2y$") {
		if bcrypt.CompareHashAndPassword([]byte(stored), []byte(candidate)) == nil {
			return true
		}
		return false
	}
	// Legacy rows migrated as plaintext: constant-time compare.
	return subtle.ConstantTimeCompare([]byte(stored), []byte(candidate)) == 1
}

func hashDatumSecret(plain string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(plain), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

// ---------------------------------------------------------------------------
// routes & handlers
// ---------------------------------------------------------------------------

func (s *Store) registerDatumUserRoutes(user *gin.RouterGroup) {
	// 与 datum/file、datum/bookmark 相同的 gin(v1.3) 限制：GET/DELETE 树不允许
	// 静态子节点与 :param 并存。认证端点（captchaImage/securityQuestions/getInfo）、
	// 管理读接口（list/:userId，datum_user_admin.go）与排行榜（rank，datum_file.go）
	// 统一走通配分发；POST/PUT 树无冲突，保持直接注册。
	user.GET("/*rest", s.datumUserGet)
	// 平台用户管理写接口：管理端 JWT + datum 用户管理权限（原为 datum 会话，见 datum_user_admin.go）
	user.POST("", s.requireAuth(), s.requirePermission(datumUserManagePermission), s.datumUserCreate)
	user.PUT("", s.requireAuth(), s.requirePermission(datumUserManagePermission), s.datumUserUpdate)
	user.DELETE("/*rest", s.datumUserDeleteDispatch)
	user.POST("/resetSecurityAnswers", s.requireAuth(), s.requirePermission(datumUserManagePermission), s.datumAdminResetSecurityAnswers)
	user.POST("/resetPasswordBySecurity", s.datumResetPassword)
	user.POST("/login", s.datumLogin)
	user.POST("/register", s.datumRegister)
	user.POST("/logout", s.requireDatumAuth(), s.datumLogout)
}

// datumUserGet dispatches the read-only /datum/user routes:
// /captchaImage /list /securityQuestions /getInfo /rank /{userId}
func (s *Store) datumUserGet(c *gin.Context) {
	rest := strings.Trim(c.Param("rest"), "/")
	switch {
	case rest == "captchaImage":
		s.datumCaptchaImage(c)
	case rest == "list":
		s.datumUserList(c)
	case rest == "securityQuestions":
		s.datumSecurityQuestions(c)
	case rest == "getInfo":
		s.requireDatumAuth()(c)
		if c.IsAborted() {
			return
		}
		s.datumGetInfo(c)
	case rest == "rank":
		s.datumUserRank(c)
	default:
		if userID, err := strconv.ParseInt(rest, 10, 64); err == nil && userID > 0 {
			c.Params = append(c.Params, gin.Param{Key: "userId", Value: rest})
			s.datumUserDetail(c)
			return
		}
		fail(c, http.StatusNotFound, "接口不存在")
	}
}

// datumUserDeleteDispatch splits DELETE /datum/user between the rank-cache
// purge (datum_file.go) and the management delete /{userId}. Both branches are
// management operations gated by the kadmin JWT + datum:user:manage permission.
func (s *Store) datumUserDeleteDispatch(c *gin.Context) {
	rest := strings.Trim(c.Param("rest"), "/")
	switch {
	case rest == "rank/cache":
		s.requireAuth()(c)
		if c.IsAborted() {
			return
		}
		s.requirePermission(datumUserManagePermission)(c)
		if c.IsAborted() {
			return
		}
		s.datumRankCachePurge(c)
	default:
		if userID, err := strconv.ParseInt(rest, 10, 64); err == nil && userID > 0 {
			c.Params = append(c.Params, gin.Param{Key: "userId", Value: rest})
			s.requireAuth()(c)
			if c.IsAborted() {
				return
			}
			s.requirePermission(datumUserManagePermission)(c)
			if c.IsAborted() {
				return
			}
			s.datumUserDelete(c)
			return
		}
		fail(c, http.StatusNotFound, "接口不存在")
	}
}

// resolveDatumSession checks the current account state on every request, so
// disabling or deleting a user also invalidates sessions issued before the change.
func (s *Store) resolveDatumSession(token string) (int64, error) {
	userID, credential, err := s.datum.resolveSessionRecord(token)
	if err != nil {
		return 0, err
	}
	user, err := (&datumUserRepo{conn: s.conn}).findByUserID(userID)
	if errors.Is(err, errDatumUserNotFound) {
		_ = s.datum.RevokeSession(token)
		return 0, errDatumSessionInvalid
	}
	if err != nil {
		return 0, err
	}
	if strings.TrimSpace(user.Status) == "0" {
		_ = s.datum.RevokeSession(token)
		return 0, errDatumUserDisabled
	}
	if subtle.ConstantTimeCompare([]byte(credential), []byte(tokenHash(user.Password))) != 1 {
		_ = s.datum.RevokeSession(token)
		return 0, errDatumSessionInvalid
	}
	return userID, nil
}

func (s *Store) requireDatumAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		token := tokenFromRequest(c)
		if token == "" || s.datum == nil {
			fail(c, http.StatusUnauthorized, "会话已过期，请重新登录")
			c.Abort()
			return
		}
		userID, err := s.resolveDatumSession(token)
		if err != nil {
			if errors.Is(err, errDatumUserDisabled) {
				fail(c, http.StatusUnauthorized, "账号已被停用，请重新登录")
				c.Abort()
				return
			}
			if !errors.Is(err, errDatumSessionInvalid) {
				fail(c, http.StatusServiceUnavailable, "身份存储不可用")
				c.Abort()
				return
			}
			fail(c, http.StatusUnauthorized, "会话已过期，请重新登录")
			c.Abort()
			return
		}
		c.Set("datum_user_id", userID)
		c.Next()
	}
}

func datumUserIDFrom(c *gin.Context) (int64, bool) {
	if value, ok := c.Get("datum_user_id"); ok {
		if userID, ok := value.(int64); ok && userID > 0 {
			return userID, true
		}
	}
	return 0, false
}

type datumLoginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Code     string `json:"code"`
	UUID     string `json:"uuid"`
}

func (s *Store) datumLogin(c *gin.Context) {
	var req datumLoginRequest
	_ = c.ShouldBind(&req)
	req.Username = strings.TrimSpace(req.Username)
	if req.Username == "" || req.Password == "" {
		fail(c, http.StatusBadRequest, "用户名或密码错误")
		return
	}
	policy := s.loadSecurityPolicy()
	if !s.verifyDatumCaptcha(c, req.UUID, req.Code) {
		return
	}
	locked, err := s.security.loginLocked(req.Username, resolveClientIP(c, s.clientIP), policy)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "登录安全存储不可用")
		return
	}
	if locked {
		fail(c, http.StatusTooManyRequests, "登录失败次数过多，账号已锁定，请稍后再试")
		return
	}

	repo := &datumUserRepo{conn: s.conn}
	user, err := repo.findByUserName(req.Username)
	if err != nil {
		if !errors.Is(err, errDatumUserNotFound) {
			fail(c, http.StatusInternalServerError, "账号查询失败")
			return
		}
		_, _ = s.security.recordLoginFailure(req.Username, resolveClientIP(c, s.clientIP), policy)
		fail(c, http.StatusBadRequest, "用户名或密码错误")
		return
	}
	if strings.TrimSpace(user.Status) == "0" {
		fail(c, http.StatusForbidden, "账号已被停用")
		return
	}
	if !verifyDatumSecret(user.Password, req.Password) {
		lockedNow, lockErr := s.security.recordLoginFailure(req.Username, resolveClientIP(c, s.clientIP), policy)
		if lockErr != nil {
			fail(c, http.StatusServiceUnavailable, "登录安全存储不可用")
			return
		}
		if lockedNow {
			fail(c, http.StatusTooManyRequests, "登录失败次数过多，账号已锁定，请稍后再试")
			return
		}
		fail(c, http.StatusBadRequest, "用户名或密码错误")
		return
	}
	if err := s.security.clearLoginFailures(req.Username, resolveClientIP(c, s.clientIP)); err != nil {
		fail(c, http.StatusServiceUnavailable, "登录安全存储不可用")
		return
	}

	token, expiresAt, err := s.datum.IssueSession(user.UserID, user.Password)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "会话创建失败，请稍后重试")
		return
	}
	success(c, gin.H{
		"token":     token,
		"expiresAt": expiresAt.UnixMilli(),
	})
}

type datumRegisterRequest struct {
	Username              string `json:"username"`
	Password              string `json:"password"`
	ConfirmPassword       string `json:"confirmPassword"`
	SecurityQuestionOne   string `json:"securityQuestionOne"`
	SecurityAnswerOne     string `json:"securityAnswerOne"`
	SecurityQuestionTwo   string `json:"securityQuestionTwo"`
	SecurityAnswerTwo     string `json:"securityAnswerTwo"`
	SecurityQuestionThree string `json:"securityQuestionThree"`
	SecurityAnswerThree   string `json:"securityAnswerThree"`
	Code                  string `json:"code"`
	UUID                  string `json:"uuid"`
	Avatar                string `json:"avatar"`
	AutoLogin             bool   `json:"autoLogin"`
}

func (s *Store) datumRegister(c *gin.Context) {
	var req datumRegisterRequest
	_ = c.ShouldBind(&req)
	req.Username = strings.TrimSpace(req.Username)
	normalizedAvatar := ""
	if !avatar.IsBlank(req.Avatar) {
		normalizedAvatar = avatar.NormalizeForWrite(req.Avatar)
	}
	switch {
	case req.Username == "":
		fail(c, http.StatusBadRequest, "用户名不能为空")
		return
	case usernameContainsChinese(req.Username):
		fail(c, http.StatusBadRequest, "用户名不能包含中文字符")
		return
	case len([]rune(req.Username)) > 64:
		fail(c, http.StatusBadRequest, "用户名格式错误")
		return
	case len(req.Password) < 5 || len(req.Password) > 64:
		fail(c, http.StatusBadRequest, "密码格式错误：长度需在 5 到 64 位之间")
		return
	case req.Password != req.ConfirmPassword:
		fail(c, http.StatusBadRequest, "两次输入的密码不一致")
		return
	case strings.TrimSpace(req.SecurityQuestionOne) == "" || strings.TrimSpace(req.SecurityQuestionTwo) == "" || strings.TrimSpace(req.SecurityQuestionThree) == "":
		fail(c, http.StatusBadRequest, "密保问题不能为空")
		return
	case len([]rune(strings.Join([]string{
		strings.TrimSpace(req.SecurityQuestionOne),
		strings.TrimSpace(req.SecurityQuestionTwo),
		strings.TrimSpace(req.SecurityQuestionThree),
	}, "|"))) > secrets.MaxPlainQuestionRunes:
		fail(c, http.StatusBadRequest, errDatumQuestionTooLong.Error())
		return
	case strings.TrimSpace(req.SecurityAnswerOne) == "" || strings.TrimSpace(req.SecurityAnswerTwo) == "" || strings.TrimSpace(req.SecurityAnswerThree) == "":
		fail(c, http.StatusBadRequest, "密保答案不能为空")
		return
	case len(normalizedAvatar) > 255:
		fail(c, http.StatusBadRequest, "头像地址格式错误")
		return
	}
	if !s.verifyDatumCaptcha(c, req.UUID, req.Code) {
		return
	}

	repo := &datumUserRepo{conn: s.conn}
	if existing, err := repo.findByUserNameFold(req.Username, 0); err == nil && existing != nil {
		fail(c, http.StatusConflict, "用户名已存在，请更换后重试")
		return
	} else if err != nil && !errors.Is(err, errDatumUserNotFound) {
		fail(c, http.StatusInternalServerError, "账号查询失败")
		return
	}

	passwordHash, err := hashDatumSecret(req.Password)
	if err != nil {
		fail(c, http.StatusInternalServerError, "注册失败")
		return
	}
	answerHashes := make([]string, 0, 3)
	for _, answer := range []string{req.SecurityAnswerOne, req.SecurityAnswerTwo, req.SecurityAnswerThree} {
		hash, hashErr := hashDatumSecret(strings.TrimSpace(answer))
		if hashErr != nil {
			fail(c, http.StatusInternalServerError, "注册失败")
			return
		}
		answerHashes = append(answerHashes, hash)
	}

	question := strings.Join([]string{
		strings.TrimSpace(req.SecurityQuestionOne),
		strings.TrimSpace(req.SecurityQuestionTwo),
		strings.TrimSpace(req.SecurityQuestionThree),
	}, "|")
	answer := strings.Join(answerHashes, "|")
	avatarURL := normalizedAvatar
	avatarWarning := ""
	cleanupAvatar := func() {}
	if avatarURL == "" {
		avatarURL, avatarWarning, cleanupAvatar = avatar.ProvisionDefaultWithCleanup(c.Request.Context(), req.Username)
	}
	userID, err := repo.createWithSecurity(req.Username, passwordHash, avatarURL, question, answer)
	if err != nil {
		cleanupAvatar()
		if errors.Is(err, errDatumQuestionTooLong) {
			fail(c, http.StatusBadRequest, errDatumQuestionTooLong.Error())
			return
		}
		if strings.Contains(err.Error(), "duplicate key") {
			fail(c, http.StatusConflict, "用户名已存在，请更换后重试")
			return
		}
		fail(c, http.StatusInternalServerError, "注册失败")
		return
	}
	result := gin.H{"userId": userID}
	if avatarURL != "" {
		result["avatar"] = avatarURL
	}
	if avatarWarning != "" {
		result["avatarWarning"] = avatarWarning
	}
	if req.AutoLogin {
		// The account is already committed; a session storage failure does
		// not turn registration into a failure or invite a duplicate retry.
		if token, expiresAt, err := s.datum.IssueSession(userID, passwordHash); err == nil {
			c.Header("Cache-Control", "no-store")
			result["token"] = token
			result["expiresAt"] = expiresAt.UnixMilli()
		}
	}
	success(c, result)
}

func (s *Store) datumSecurityQuestions(c *gin.Context) {
	userName := strings.TrimSpace(c.Query("userName"))
	if userName == "" {
		fail(c, http.StatusBadRequest, "用户名不能为空")
		return
	}
	policy := s.loadSecurityPolicy()
	clientIP := strings.TrimSpace(resolveClientIP(c, s.clientIP))
	if !s.allowDatumRateLimit(c, "security-questions-ip", "ip:"+clientIP, policy.SecurityQuestionIPRateLimit, policy.SensitiveRateWindow) {
		return
	}
	if !s.allowDatumRateLimit(c, "security-questions-account", "account:"+normalizeAccount(userName), policy.SecurityQuestionAccountRateLimit, policy.SensitiveRateWindow) {
		return
	}
	if !s.verifyDatumCaptcha(c, c.Query("uuid"), c.Query("code")) {
		return
	}
	repo := &datumUserRepo{conn: s.conn}
	user, err := repo.findByUserName(userName)
	if err != nil {
		if errors.Is(err, errDatumUserNotFound) {
			fail(c, http.StatusBadRequest, "用户不存在")
			return
		}
		fail(c, http.StatusInternalServerError, "账号查询失败")
		return
	}
	question, _, found, err := repo.securityRow(user.UserID)
	if err != nil {
		fail(c, http.StatusInternalServerError, "密保查询失败")
		return
	}
	questions := []gin.H{}
	if found {
		for _, item := range strings.Split(question, "|") {
			if trimmed := strings.TrimSpace(item); trimmed != "" {
				questions = append(questions, gin.H{"question": trimmed})
			}
		}
	}
	// Captcha was consumed here; mint the short-lived ticket that authorizes
	// the second step (resetPasswordBySecurity). Bind it to the numeric user_id
	// resolved by the exact lookup so historical case-variant accounts cannot
	// share each other's recovery tickets.
	if err := s.datum.IssueResetTicket(c.Query("uuid"), user.UserID); err != nil {
		fail(c, http.StatusServiceUnavailable, "身份存储不可用")
		return
	}
	success(c, questions)
}

type datumResetPasswordRequest struct {
	Username            string `json:"username"`
	Code                string `json:"code"`
	UUID                string `json:"uuid"`
	SecurityAnswerOne   string `json:"securityAnswerOne"`
	SecurityAnswerTwo   string `json:"securityAnswerTwo"`
	SecurityAnswerThree string `json:"securityAnswerThree"`
	NewPassword         string `json:"newPassword"`
	ConfirmPassword     string `json:"confirmPassword"`
}

func (s *Store) datumResetPassword(c *gin.Context) {
	var req datumResetPasswordRequest
	_ = c.ShouldBind(&req)
	req.Username = strings.TrimSpace(req.Username)
	switch {
	case req.Username == "" || req.UUID == "" || req.Code == "":
		fail(c, http.StatusBadRequest, "验证码错误或已过期")
		return
	case strings.TrimSpace(req.SecurityAnswerOne) == "" || strings.TrimSpace(req.SecurityAnswerTwo) == "" || strings.TrimSpace(req.SecurityAnswerThree) == "":
		fail(c, http.StatusBadRequest, "密保答案不能为空")
		return
	case len(req.NewPassword) < 5 || len(req.NewPassword) > 64:
		fail(c, http.StatusBadRequest, "密码格式错误：长度需在 5 到 64 位之间")
		return
	case req.NewPassword != req.ConfirmPassword:
		fail(c, http.StatusBadRequest, "两次输入的密码不一致")
		return
	}
	policy := s.loadSecurityPolicy()
	clientIP := strings.TrimSpace(resolveClientIP(c, s.clientIP))
	if !s.allowDatumRateLimit(c, "reset-password-ip", "ip:"+clientIP, policy.ResetPasswordIPRateLimit, policy.SensitiveRateWindow) {
		return
	}
	if !s.allowDatumRateLimit(c, "reset-password-account", "account:"+normalizeAccount(req.Username), policy.ResetPasswordAccountRateLimit, policy.SensitiveRateWindow) {
		return
	}
	if s.rejectDatumSecurityAnswerLock(c, req.Username, clientIP, policy) {
		return
	}

	repo := &datumUserRepo{conn: s.conn}
	// Resolve the target by exact stored spelling first; the ticket is consumed
	// under that user's numeric id, so a ticket minted for another account (for
	// example a historical case-variant row) never matches this target.
	user, err := repo.findByUserName(req.Username)
	if err != nil {
		if errors.Is(err, errDatumUserNotFound) {
			fail(c, http.StatusBadRequest, "用户不存在")
			return
		}
		fail(c, http.StatusInternalServerError, "账号查询失败")
		return
	}
	// The captcha itself was consumed by step one; the ticket proves this
	// browser passed the captcha for this exact account within the last few
	// minutes.
	matched, err := s.datum.ConsumeResetTicket(req.UUID, user.UserID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "身份存储不可用")
		return
	}
	if !matched {
		fail(c, http.StatusBadRequest, "验证码错误或已过期")
		return
	}
	storedQuestion, storedAnswer, found, err := repo.securityRow(user.UserID)
	if err != nil {
		fail(c, http.StatusInternalServerError, "密保查询失败")
		return
	}
	answers := []string{
		strings.TrimSpace(req.SecurityAnswerOne),
		strings.TrimSpace(req.SecurityAnswerTwo),
		strings.TrimSpace(req.SecurityAnswerThree),
	}
	storedAnswers := strings.Split(storedAnswer, "|")
	if !found || len(storedAnswers) < len(answers) {
		if s.recordDatumSecurityAnswerFailure(c, user.UserName, clientIP, policy) {
			return
		}
		fail(c, http.StatusBadRequest, "密保答案不正确")
		return
	}
	for index, answer := range answers {
		if !verifyDatumSecret(storedAnswers[index], answer) {
			if s.recordDatumSecurityAnswerFailure(c, user.UserName, clientIP, policy) {
				return
			}
			fail(c, http.StatusBadRequest, "密保答案不正确")
			return
		}
	}
	if err := s.security.clearSecurityAnswerFailures(user.UserName, clientIP); err != nil {
		fail(c, http.StatusServiceUnavailable, "安全服务暂不可用，请稍后重试")
		return
	}
	passwordHash, err := hashDatumSecret(req.NewPassword)
	if err != nil {
		fail(c, http.StatusInternalServerError, "密码重置失败")
		return
	}
	if err := repo.updatePassword(user.UserID, passwordHash); err != nil {
		fail(c, http.StatusInternalServerError, "密码重置失败")
		return
	}
	_ = storedQuestion
	success(c, true)
}

func (s *Store) datumGetInfo(c *gin.Context) {
	userID, ok := datumUserIDFrom(c)
	if !ok {
		fail(c, http.StatusUnauthorized, "会话已过期，请重新登录")
		return
	}
	repo := &datumUserRepo{conn: s.conn}
	user, err := repo.findByUserID(userID)
	if err != nil {
		if errors.Is(err, errDatumUserNotFound) {
			fail(c, http.StatusForbidden, "账号不存在")
			return
		}
		fail(c, http.StatusInternalServerError, "账号查询失败")
		return
	}
	success(c, gin.H{
		"user": gin.H{
			"userId":   user.UserID,
			"userName": user.UserName,
			"nickName": user.UserName,
			"avatar":   avatar.ResolveForRead(user.Avatar),
			"count":    user.Count,
			"status":   user.Status,
		},
		"roles":       []string{datumRole},
		"permissions": []string{},
	})
}

func (s *Store) datumLogout(c *gin.Context) {
	if token := tokenFromRequest(c); token != "" && s.datum != nil {
		if err := s.datum.RevokeSession(token); err != nil {
			fail(c, http.StatusServiceUnavailable, "身份存储不可用")
			return
		}
	}
	success(c, true)
}
