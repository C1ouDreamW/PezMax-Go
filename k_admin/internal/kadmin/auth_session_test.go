package kadmin

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func newTestAuthService(redis redisDoer) *authService {
	return &authService{
		accessTTL:  defaultAccessTokenTTL,
		issuer:     "test-issuer",
		keyPrefix:  "test:auth",
		redis:      redis,
		refreshTTL: defaultRefreshTokenTTL,
		secret:     []byte("test-secret-for-session-revocation"),
	}
}

func decodeLoginResponse(t *testing.T, recorder *httptest.ResponseRecorder) loginResponse {
	t.Helper()
	var body struct {
		Data loginResponse `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode login response %q: %v", recorder.Body.String(), err)
	}
	return body.Data
}

func postJSONRequest(method, path string, body interface{}) *http.Request {
	var reader *strings.Reader
	if body == nil {
		reader = strings.NewReader("")
	} else {
		encoded, _ := json.Marshal(body)
		reader = strings.NewReader(string(encoded))
	}
	request := httptest.NewRequest(method, path, reader)
	request.Header.Set("Content-Type", "application/json")
	return request
}

func TestLogoutRevokesWholeSessionIncludingUnsubmittedRefreshAndRotatedAccess(t *testing.T) {
	gin.SetMode(gin.TestMode)
	redis := newFakeSecurityRedis()
	auth := newTestAuthService(redis)
	store := &Store{auth: auth, conn: newFakeDatumDB()}
	engine := gin.New()
	engine.POST("/api/auth/logout", store.logout)
	engine.POST("/api/auth/refresh", store.refreshToken)
	engine.GET("/api/auth/protected", store.requireAuth(), func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})

	first, err := auth.issueTokenPair(7)
	if err != nil {
		t.Fatalf("issue first login pair: %v", err)
	}
	if first.SessionID == "" {
		t.Fatal("login token pair did not carry a session id")
	}

	refreshResponse := httptest.NewRecorder()
	engine.ServeHTTP(refreshResponse, postJSONRequest(http.MethodPost, "/api/auth/refresh", map[string]string{
		"refreshToken": first.RefreshToken,
	}))
	if refreshResponse.Code != http.StatusOK {
		t.Fatalf("refresh status = %d body = %s", refreshResponse.Code, refreshResponse.Body.String())
	}
	rotated := decodeLoginResponse(t, refreshResponse)
	if rotated.AccessToken == "" || rotated.RefreshToken == "" {
		t.Fatalf("rotation returned empty tokens: %#v", rotated)
	}
	rotatedClaims, err := auth.parseAccessToken(rotated.AccessToken)
	if err != nil {
		t.Fatalf("parse rotated access token: %v", err)
	}
	if rotatedClaims.SessionID != first.SessionID {
		t.Fatalf("rotated session id = %q, want %q", rotatedClaims.SessionID, first.SessionID)
	}

	// A second access token minted for the same login session (for example a
	// concurrent refresh) must be revoked by the same logout call too.
	sibling, err := auth.issueTokenPairForSession(7, first.SessionID)
	if err != nil {
		t.Fatalf("issue sibling pair: %v", err)
	}

	// Logout submits only the current access token; no refresh token is sent.
	logoutRequest := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	logoutRequest.Header.Set("Authorization", "Bearer "+rotated.AccessToken)
	logoutResponse := httptest.NewRecorder()
	engine.ServeHTTP(logoutResponse, logoutRequest)
	if logoutResponse.Code != http.StatusOK {
		t.Fatalf("logout status = %d body = %s", logoutResponse.Code, logoutResponse.Body.String())
	}

	for name, token := range map[string]string{
		"rotated-old-access": first.AccessToken,
		"current-access":     rotated.AccessToken,
		"sibling-access":     sibling.AccessToken,
	} {
		if _, err := auth.validateAccessToken(token); !errors.Is(err, errInvalidAccessToken) {
			t.Fatalf("%s remained valid after logout: %v", name, err)
		}
	}
	// Use the revoked access token explicitly to exercise the real middleware.
	protectedRequest := httptest.NewRequest(http.MethodGet, "/api/auth/protected", nil)
	protectedRequest.Header.Set("Authorization", "Bearer "+rotated.AccessToken)
	protectedResponse := httptest.NewRecorder()
	engine.ServeHTTP(protectedResponse, protectedRequest)
	if protectedResponse.Code != http.StatusUnauthorized {
		t.Fatalf("protected route status after logout = %d, want 401", protectedResponse.Code)
	}

	for name, refreshToken := range map[string]string{
		"current-refresh": rotated.RefreshToken,
		"sibling-refresh": sibling.RefreshToken,
		"old-rotated-out": first.RefreshToken,
	} {
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, postJSONRequest(http.MethodPost, "/api/auth/refresh", map[string]string{
			"refreshToken": refreshToken,
		}))
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("%s refresh status after logout = %d, want 401; body = %s", name, response.Code, response.Body.String())
		}
	}

	fresh, err := auth.issueTokenPair(7)
	if err != nil {
		t.Fatalf("issue fresh login: %v", err)
	}
	if fresh.SessionID == first.SessionID {
		t.Fatal("fresh login reused a revoked session id")
	}
	if _, err := auth.validateAccessToken(fresh.AccessToken); err != nil {
		t.Fatalf("fresh login access token was not immediately usable: %v", err)
	}
	userID, sessionID, err := auth.consumeSessionRefreshToken(fresh.RefreshToken)
	if err != nil || userID != 7 || sessionID != fresh.SessionID {
		t.Fatalf("fresh login refresh token = (%d, %q, %v), want (7, %q, nil)", userID, sessionID, err, fresh.SessionID)
	}
}

func TestLogoutWithOnlyRefreshTokenRevokesSession(t *testing.T) {
	gin.SetMode(gin.TestMode)
	redis := newFakeSecurityRedis()
	auth := newTestAuthService(redis)
	store := &Store{auth: auth}
	engine := gin.New()
	engine.POST("/api/auth/logout", store.logout)

	pair, err := auth.issueTokenPair(7)
	if err != nil {
		t.Fatalf("issue pair: %v", err)
	}
	request := postJSONRequest(http.MethodPost, "/api/auth/logout", map[string]string{
		"refreshToken": pair.RefreshToken,
	})
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("logout status = %d body = %s", response.Code, response.Body.String())
	}
	if _, err := auth.validateAccessToken(pair.AccessToken); !errors.Is(err, errInvalidAccessToken) {
		t.Fatalf("access token remained valid after refresh-only logout: %v", err)
	}
	if _, _, err := auth.consumeSessionRefreshToken(pair.RefreshToken); !errors.Is(err, errInvalidRefreshToken) {
		t.Fatalf("refresh token remained valid after refresh-only logout: %v", err)
	}
}

func TestLogoutWithExpiredAccessTokenStillRevokesSession(t *testing.T) {
	gin.SetMode(gin.TestMode)
	redis := newFakeSecurityRedis()
	auth := newTestAuthService(redis)
	store := &Store{auth: auth}
	engine := gin.New()
	engine.POST("/api/auth/logout", store.logout)

	pair, err := auth.issueTokenPairForSession(7, "session-with-expired-access")
	if err != nil {
		t.Fatalf("issue session pair: %v", err)
	}
	expired, err := auth.signAccessToken(accessTokenClaims{
		Issuer:    auth.issuer,
		JTI:       "expired-jti",
		SessionID: pair.SessionID,
		Type:      "access",
		UserID:    7,
		IssuedAt:  time.Now().Add(-2 * time.Hour).Unix(),
		ExpiresAt: time.Now().Add(-time.Hour).Unix(),
	})
	if err != nil {
		t.Fatalf("sign expired token: %v", err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	request.Header.Set("Authorization", "Bearer "+expired)
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("logout status = %d body = %s", response.Code, response.Body.String())
	}
	if _, _, err := auth.consumeSessionRefreshToken(pair.RefreshToken); !errors.Is(err, errInvalidRefreshToken) {
		t.Fatalf("unsubmitted refresh survived expired-access logout: %v", err)
	}
}

func TestLegacyRefreshRecordsWithoutSessionIDAreRejected(t *testing.T) {
	redis := newFakeSecurityRedis()
	auth := newTestAuthService(redis)

	redis.values[auth.refreshTokenKey("legacy-session-missing")] = "7"
	if _, _, err := auth.consumeSessionRefreshToken("legacy-session-missing"); !errors.Is(err, errInvalidRefreshToken) {
		t.Fatalf("legacy refresh record was accepted: %v", err)
	}

	redis.values[auth.refreshTokenKey("legacy-compat-path")] = "7"
	if _, err := auth.consumeRefreshToken("legacy-compat-path"); !errors.Is(err, errInvalidRefreshToken) {
		t.Fatalf("legacy compatibility path accepted sid-less refresh record: %v", err)
	}
}
