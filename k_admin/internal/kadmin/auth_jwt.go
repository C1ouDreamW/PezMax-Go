package kadmin

import (
	"bufio"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	defaultAccessTokenTTL  = 30 * time.Minute
	defaultRefreshTokenTTL = 7 * 24 * time.Hour
)

var (
	errInvalidAccessToken  = errors.New("invalid access token")
	errInvalidRefreshToken = errors.New("invalid refresh token")
	errRedisNil            = errors.New("redis nil")
)

type authService struct {
	accessTTL  time.Duration
	issuer     string
	keyPrefix  string
	redis      redisDoer
	refreshTTL time.Duration
	secret     []byte
}

type authRedisClient struct {
	address  string
	db       int
	password string
	timeout  time.Duration
}

type tokenPair struct {
	AccessExpiresAt  time.Time
	AccessToken      string
	RefreshExpiresAt time.Time
	RefreshToken     string
	SessionID        string
}

type accessTokenClaims struct {
	ExpiresAt int64  `json:"exp"`
	IssuedAt  int64  `json:"iat"`
	Issuer    string `json:"iss,omitempty"`
	JTI       string `json:"jti"`
	SessionID string `json:"sid"`
	Type      string `json:"typ"`
	UserID    int64  `json:"userId"`
}

func newAuthServiceFromEnv() *authService {
	return &authService{
		accessTTL:  authDurationEnv("KADMIN_JWT_ACCESS_TTL", defaultAccessTokenTTL),
		issuer:     authStringEnv("KADMIN_JWT_ISSUER", "kadmin-vbenapi"),
		keyPrefix:  authStringEnv("KADMIN_AUTH_REDIS_PREFIX", "kadmin:vbenapi:auth"),
		redis:      newAuthRedisClientFromEnv(),
		refreshTTL: authDurationEnv("KADMIN_JWT_REFRESH_TTL", defaultRefreshTokenTTL),
		secret: []byte(authStringEnv(
			"KADMIN_JWT_SECRET",
			"",
		)),
	}
}

func newAuthRedisClientFromEnv() *authRedisClient {
	address := strings.TrimSpace(os.Getenv("KADMIN_REDIS_ADDR"))
	if address == "" {
		host := authStringEnv("KADMIN_REDIS_HOST", "127.0.0.1")
		port := authStringEnv("KADMIN_REDIS_PORT", "16379")
		address = fmt.Sprintf("%s:%s", host, port)
	}

	return &authRedisClient{
		address:  address,
		db:       authIntEnv("KADMIN_REDIS_DB", 0),
		password: authStringEnv("KADMIN_REDIS_PASSWORD", ""),
		timeout:  2 * time.Second,
	}
}

func (a *authService) issueTokenPair(userID int64) (tokenPair, error) {
	sessionID, err := randomHex(16)
	if err != nil {
		return tokenPair{}, err
	}
	return a.issueTokenPairForSession(userID, sessionID)
}

// issueTokenPairForSession keeps every access/refresh token minted by a login
// (including rotation successors) bound to one revocable session id.
func (a *authService) issueTokenPairForSession(userID int64, sessionID string) (tokenPair, error) {
	if strings.TrimSpace(sessionID) == "" {
		return tokenPair{}, errInvalidAccessToken
	}
	accessTTL := a.accessTTL
	if accessTTL <= 0 {
		accessTTL = defaultAccessTokenTTL
	}
	refreshTTL := a.refreshTTL
	if refreshTTL <= 0 {
		refreshTTL = defaultRefreshTokenTTL
	}
	now := time.Now()
	jti, err := randomHex(16)
	if err != nil {
		return tokenPair{}, err
	}

	accessExpiresAt := now.Add(accessTTL)
	claims := accessTokenClaims{
		ExpiresAt: accessExpiresAt.Unix(),
		IssuedAt:  now.Unix(),
		Issuer:    a.issuer,
		JTI:       jti,
		SessionID: sessionID,
		Type:      "access",
		UserID:    userID,
	}

	accessToken, err := a.signAccessToken(claims)
	if err != nil {
		return tokenPair{}, err
	}

	refreshToken, err := randomHex(32)
	if err != nil {
		return tokenPair{}, err
	}

	refreshExpiresAt := now.Add(refreshTTL)
	if err := a.storeSessionRefreshToken(refreshToken, userID, sessionID, refreshExpiresAt); err != nil {
		return tokenPair{}, err
	}

	return tokenPair{
		AccessExpiresAt:  accessExpiresAt,
		AccessToken:      accessToken,
		RefreshExpiresAt: refreshExpiresAt,
		RefreshToken:     refreshToken,
		SessionID:        sessionID,
	}, nil
}

func (a *authService) parseAccessToken(token string) (accessTokenClaims, error) {
	return a.parseAccessTokenWithExpiry(token, true)
}

// parseAccessTokenForLogout verifies the same signature/claim invariants but
// tolerates an expired access token so logout can still revoke the session it
// belongs to. It must never be used to authenticate a request.
func (a *authService) parseAccessTokenForLogout(token string) (accessTokenClaims, error) {
	return a.parseAccessTokenWithExpiry(token, false)
}

func (a *authService) parseAccessTokenWithExpiry(token string, checkExpiry bool) (accessTokenClaims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return accessTokenClaims{}, errInvalidAccessToken
	}

	headerJSON, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return accessTokenClaims{}, errInvalidAccessToken
	}

	var header struct {
		Alg string `json:"alg"`
		Typ string `json:"typ"`
	}
	if err := json.Unmarshal(headerJSON, &header); err != nil {
		return accessTokenClaims{}, errInvalidAccessToken
	}
	if header.Alg != "HS256" || !strings.EqualFold(header.Typ, "JWT") {
		return accessTokenClaims{}, errInvalidAccessToken
	}

	signingInput := parts[0] + "." + parts[1]
	expectedSignature := signHS256([]byte(signingInput), a.secret)
	actualSignature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return accessTokenClaims{}, errInvalidAccessToken
	}
	if subtle.ConstantTimeCompare(actualSignature, expectedSignature) != 1 {
		return accessTokenClaims{}, errInvalidAccessToken
	}

	payloadJSON, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return accessTokenClaims{}, errInvalidAccessToken
	}

	var claims accessTokenClaims
	if err := json.Unmarshal(payloadJSON, &claims); err != nil {
		return accessTokenClaims{}, errInvalidAccessToken
	}

	if claims.Type != "access" || claims.UserID <= 0 || claims.JTI == "" || strings.TrimSpace(claims.SessionID) == "" {
		return accessTokenClaims{}, errInvalidAccessToken
	}
	if claims.Issuer != a.issuer {
		return accessTokenClaims{}, errInvalidAccessToken
	}
	if checkExpiry && claims.ExpiresAt <= time.Now().Unix() {
		return accessTokenClaims{}, errInvalidAccessToken
	}

	return claims, nil
}

func (a *authService) signAccessToken(claims accessTokenClaims) (string, error) {
	headerJSON := []byte(`{"alg":"HS256","typ":"JWT"}`)
	payloadJSON, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}

	encodedHeader := base64.RawURLEncoding.EncodeToString(headerJSON)
	encodedPayload := base64.RawURLEncoding.EncodeToString(payloadJSON)
	signingInput := encodedHeader + "." + encodedPayload
	signature := base64.RawURLEncoding.EncodeToString(
		signHS256([]byte(signingInput), a.secret),
	)

	return signingInput + "." + signature, nil
}

func (a *authService) storeRefreshToken(
	refreshToken string,
	userID int64,
	expiresAt time.Time,
) error {
	ttl := int(time.Until(expiresAt).Seconds())
	if ttl <= 0 {
		return errInvalidRefreshToken
	}

	_, err := a.redis.do(
		"SET",
		a.refreshTokenKey(refreshToken),
		strconv.FormatInt(userID, 10),
		"EX",
		strconv.Itoa(ttl),
	)
	return err
}

func (a *authService) storeSessionRefreshToken(
	refreshToken string,
	userID int64,
	sessionID string,
	expiresAt time.Time,
) error {
	ttl := int(time.Until(expiresAt).Seconds())
	if ttl <= 0 {
		return errInvalidRefreshToken
	}

	_, err := a.redis.do(
		"SET",
		a.refreshTokenKey(refreshToken),
		strconv.FormatInt(userID, 10)+":"+sessionID,
		"EX",
		strconv.Itoa(ttl),
	)
	return err
}

// consumeRefreshToken is retained for compatibility; it delegates to the
// session-bound path so legacy sid-less refresh records cannot bypass
// revocation checks.
func (a *authService) consumeRefreshToken(refreshToken string) (int64, error) {
	userID, _, err := a.consumeSessionRefreshToken(refreshToken)
	return userID, err
}

// consumeSessionRefreshToken accepts only session-bound refresh records. Legacy
// records without a session id are rejected because logout could never revoke
// them (and they would bypass the session-wide revocation watermark).
func (a *authService) consumeSessionRefreshToken(refreshToken string) (int64, string, error) {
	reply, err := a.redis.do("GETDEL", a.refreshTokenKey(refreshToken))
	if err == errRedisNil {
		return 0, "", errInvalidRefreshToken
	}
	if err != nil {
		return 0, "", err
	}
	value, ok := reply.(string)
	if !ok {
		return 0, "", errInvalidRefreshToken
	}
	userID, sessionID, err := parseSessionRefreshRecord(value)
	if err != nil {
		return 0, "", err
	}
	revoked, err := a.isSessionRevoked(sessionID)
	if err != nil {
		return 0, "", err
	}
	if revoked {
		return 0, "", errInvalidRefreshToken
	}
	return userID, sessionID, nil
}

func parseSessionRefreshRecord(value string) (int64, string, error) {
	parts := strings.SplitN(value, ":", 2)
	if len(parts) != 2 || strings.TrimSpace(parts[1]) == "" {
		return 0, "", errInvalidRefreshToken
	}
	userID, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || userID <= 0 {
		return 0, "", errInvalidRefreshToken
	}
	return userID, parts[1], nil
}

func (a *authService) refreshTokenSessionID(refreshToken string) (string, error) {
	if strings.TrimSpace(refreshToken) == "" {
		return "", errInvalidRefreshToken
	}
	reply, err := a.redis.do("GET", a.refreshTokenKey(refreshToken))
	if err == errRedisNil {
		return "", errInvalidRefreshToken
	}
	if err != nil {
		return "", err
	}
	value, ok := reply.(string)
	if !ok {
		return "", errInvalidRefreshToken
	}
	_, sessionID, err := parseSessionRefreshRecord(value)
	if err != nil {
		return "", err
	}
	return sessionID, nil
}

func (a *authService) revokeRefreshToken(refreshToken string) error {
	refreshToken = strings.TrimSpace(refreshToken)
	if refreshToken == "" {
		return nil
	}

	_, err := a.redis.do("DEL", a.refreshTokenKey(refreshToken))
	return err
}

func (a *authService) blacklistAccessToken(claims accessTokenClaims) error {
	ttl := int(time.Until(time.Unix(claims.ExpiresAt, 0)).Seconds())
	if claims.JTI == "" || ttl <= 0 {
		return nil
	}

	_, err := a.redis.do(
		"SET",
		a.blacklistKey(claims.JTI),
		"1",
		"EX",
		strconv.Itoa(ttl),
	)
	return err
}

func (a *authService) isAccessTokenBlacklisted(jti string) (bool, error) {
	reply, err := a.redis.do("EXISTS", a.blacklistKey(jti))
	if err != nil {
		return false, err
	}

	exists, ok := reply.(int64)
	if !ok {
		return false, fmt.Errorf("unexpected redis EXISTS reply: %T", reply)
	}
	return exists == 1, nil
}

// revokeSession marks a login session (all access tokens and refresh tokens
// sharing its sid) as revoked until every token that could still be checked
// has expired.
func (a *authService) revokeSession(sessionID string) error {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil
	}
	refreshTTL := a.refreshTTL
	if refreshTTL <= 0 {
		refreshTTL = defaultRefreshTokenTTL
	}
	accessTTL := a.accessTTL
	if accessTTL <= 0 {
		accessTTL = defaultAccessTokenTTL
	}
	ttl := int(refreshTTL.Seconds())
	accessSeconds := int(accessTTL.Seconds())
	if accessSeconds > ttl {
		ttl = accessSeconds
	}
	if ttl <= 0 {
		ttl = int(defaultRefreshTokenTTL.Seconds())
	}
	_, err := a.redis.do(
		"SET",
		a.sessionRevokedKey(sessionID),
		"1",
		"EX",
		strconv.Itoa(ttl),
	)
	return err
}

func (a *authService) isSessionRevoked(sessionID string) (bool, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return true, nil
	}
	reply, err := a.redis.do("EXISTS", a.sessionRevokedKey(sessionID))
	if err != nil {
		return false, err
	}
	exists, ok := reply.(int64)
	if !ok {
		return false, fmt.Errorf("unexpected redis EXISTS reply: %T", reply)
	}
	return exists == 1, nil
}

// validateAccessToken is the single JWT acceptance path. Every caller that
// trusts bearer claims must use it so revoked/legacy tokens cannot bypass
// checks by skipping a particular handler's blacklist lookup.
func (a *authService) validateAccessToken(token string) (accessTokenClaims, error) {
	claims, err := a.parseAccessToken(token)
	if err != nil {
		return accessTokenClaims{}, err
	}
	blacklisted, err := a.isAccessTokenBlacklisted(claims.JTI)
	if err != nil {
		return accessTokenClaims{}, err
	}
	if blacklisted {
		return accessTokenClaims{}, errInvalidAccessToken
	}
	revoked, err := a.isSessionRevoked(claims.SessionID)
	if err != nil {
		return accessTokenClaims{}, err
	}
	if revoked {
		return accessTokenClaims{}, errInvalidAccessToken
	}
	return claims, nil
}

func (a *authService) refreshTokenKey(refreshToken string) string {
	return fmt.Sprintf("%s:refresh:%s", a.keyPrefix, tokenHash(refreshToken))
}

func (a *authService) blacklistKey(jti string) string {
	return fmt.Sprintf("%s:blacklist:%s", a.keyPrefix, jti)
}

func (a *authService) sessionRevokedKey(sessionID string) string {
	return fmt.Sprintf("%s:session-revoked:%s", a.keyPrefix, sessionID)
}

func signHS256(data []byte, secret []byte) []byte {
	mac := hmac.New(sha256.New, secret)
	mac.Write(data)
	return mac.Sum(nil)
}

func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func randomHex(size int) (string, error) {
	raw := make([]byte, size)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func (r *authRedisClient) do(args ...string) (interface{}, error) {
	conn, err := net.DialTimeout("tcp", r.address, r.timeout)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	if err := conn.SetDeadline(time.Now().Add(r.timeout)); err != nil {
		return nil, err
	}

	reader := bufio.NewReader(conn)
	if r.password != "" {
		if _, err := redisCommand(conn, reader, "AUTH", r.password); err != nil {
			return nil, err
		}
	}
	if r.db > 0 {
		if _, err := redisCommand(conn, reader, "SELECT", strconv.Itoa(r.db)); err != nil {
			return nil, err
		}
	}

	reply, err := redisCommand(conn, reader, args...)
	if len(args) == 2 && strings.EqualFold(args[0], "GETDEL") && err != nil &&
		strings.HasPrefix(err.Error(), "redis: ERR unknown command ") {
		// Redis < 6.2 lacks GETDEL. Preserve atomic single-use consumption for
		// captchas and refresh tokens; separate GET/DEL requests would race.
		return redisCommand(conn, reader, "EVAL", redisGetDelScript, "1", args[1])
	}
	return reply, err
}

const redisGetDelScript = `local value = redis.call('GET', KEYS[1])
if value then redis.call('DEL', KEYS[1]) end
return value`

func redisCommand(
	writer io.Writer,
	reader *bufio.Reader,
	args ...string,
) (interface{}, error) {
	if _, err := fmt.Fprintf(writer, "*%d\r\n", len(args)); err != nil {
		return nil, err
	}
	for _, arg := range args {
		if _, err := fmt.Fprintf(writer, "$%d\r\n%s\r\n", len(arg), arg); err != nil {
			return nil, err
		}
	}
	return readRedisReply(reader)
}

func readRedisReply(reader *bufio.Reader) (interface{}, error) {
	prefix, err := reader.ReadByte()
	if err != nil {
		return nil, err
	}

	line, err := reader.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")

	switch prefix {
	case '+':
		return line, nil
	case '-':
		return nil, errors.New("redis: " + line)
	case ':':
		return strconv.ParseInt(line, 10, 64)
	case '$':
		size, err := strconv.Atoi(line)
		if err != nil {
			return nil, err
		}
		if size < 0 {
			return nil, errRedisNil
		}

		data := make([]byte, size+2)
		if _, err := io.ReadFull(reader, data); err != nil {
			return nil, err
		}
		return string(data[:size]), nil
	default:
		return nil, fmt.Errorf("unknown redis reply prefix: %q", prefix)
	}
}

func authStringEnv(key string, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func authIntEnv(key string, fallback int) int {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}

	parsed, err := strconv.Atoi(value)
	if err != nil {
		return fallback
	}
	return parsed
}

func authDurationEnv(key string, fallback time.Duration) time.Duration {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}

	duration, err := time.ParseDuration(value)
	if err == nil && duration > 0 {
		return duration
	}

	minutes, err := strconv.Atoi(value)
	if err == nil && minutes > 0 {
		return time.Duration(minutes) * time.Minute
	}

	return fallback
}
