package kadmin

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func resolveClientIPForTest(resolver *clientIPResolver, remoteAddr string, headers map[string]string) string {
	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.RemoteAddr = remoteAddr
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	context.Request = request
	return resolveClientIP(context, resolver)
}

func TestClientIPResolutionHonorsTrustedProxyBoundary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, test := range []struct {
		name    string
		trusted string
		remote  string
		headers map[string]string
		want    string
	}{
		{
			name:    "untrusted peer ignores forwarded headers",
			trusted: "",
			remote:  "198.51.100.10:4567",
			headers: map[string]string{"X-Forwarded-For": "203.0.113.9", "X-Real-IP": "192.0.2.5"},
			want:    "198.51.100.10",
		},
		{
			name:    "untrusted peer ignores spoofed chain",
			trusted: "10.0.0.0/8",
			remote:  "198.51.100.10:4567",
			headers: map[string]string{"X-Forwarded-For": "1.1.1.1, 203.0.113.9", "X-Real-IP": "203.0.113.9"},
			want:    "198.51.100.10",
		},
		{
			name:    "trusted proxy uses injected xff",
			trusted: "10.0.0.0/8",
			remote:  "10.0.0.5:4567",
			headers: map[string]string{"X-Forwarded-For": "203.0.113.9"},
			want:    "203.0.113.9",
		},
		{
			name:    "trusted proxy skips trusted hops from right",
			trusted: "10.0.0.0/8",
			remote:  "10.0.0.5:4567",
			headers: map[string]string{"X-Forwarded-For": "203.0.113.9, 10.0.0.8"},
			want:    "203.0.113.9",
		},
		{
			name:    "trusted proxy never trusts spoofed leftmost value",
			trusted: "10.1.0.0/16",
			remote:  "10.1.0.5:4567",
			headers: map[string]string{"X-Forwarded-For": "1.2.3.4, 203.0.113.9"},
			want:    "203.0.113.9",
		},
		{
			name:    "trusted proxy falls back to x-real-ip",
			trusted: "10.0.0.0/8",
			remote:  "10.0.0.5:4567",
			headers: map[string]string{"X-Real-IP": "198.51.100.77"},
			want:    "198.51.100.77",
		},
		{
			name:    "trusted proxy without forwarded headers uses peer",
			trusted: "10.0.0.0/8",
			remote:  "10.0.0.5:4567",
			headers: nil,
			want:    "10.0.0.5",
		},
		{
			name:    "trusted plain ip config",
			trusted: "127.0.0.1",
			remote:  "127.0.0.1:9999",
			headers: map[string]string{"X-Forwarded-For": "203.0.113.4"},
			want:    "203.0.113.4",
		},
		{
			name:    "trusted ipv6 cidr config",
			trusted: "2001:db8::/32",
			remote:  "[2001:db8::1]:443",
			headers: map[string]string{"X-Forwarded-For": "203.0.113.6"},
			want:    "203.0.113.6",
		},
		{
			name:    "malformed xff fails closed to peer",
			trusted: "10.0.0.0/8",
			remote:  "10.0.0.5:4567",
			headers: map[string]string{"X-Forwarded-For": "not-an-ip, 203.0.113.9"},
			want:    "10.0.0.5",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			resolver := newClientIPResolver(test.trusted)
			if got := resolveClientIPForTest(resolver, test.remote, test.headers); got != test.want {
				t.Fatalf("resolved client IP = %q, want %q", got, test.want)
			}
		})
	}
}

func TestClientIPResolverDefaultsToNoTrustedProxies(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv(trustedProxiesEnv, "")
	resolver := newClientIPResolverFromEnv()
	headers := map[string]string{"X-Forwarded-For": "203.0.113.9", "X-Real-IP": "203.0.113.10"}
	if got := resolveClientIPForTest(resolver, "198.51.100.10:4567", headers); got != "198.51.100.10" {
		t.Fatalf("default resolver trusted forwarded headers: got %q", got)
	}

	t.Setenv(trustedProxiesEnv, "10.0.0.0/8, 127.0.0.1, not-a-cidr")
	resolver = newClientIPResolverFromEnv()
	if got := resolveClientIPForTest(resolver, "10.2.3.4:4567", headers); got != "203.0.113.9" {
		t.Fatalf("configured trusted proxy did not expose injected IP: got %q", got)
	}
	if got := resolveClientIPForTest(resolver, "198.51.100.10:4567", headers); got != "198.51.100.10" {
		t.Fatalf("unconfigured peer trusted forwarded headers: got %q", got)
	}
}

func TestResolveClientIPWithNilResolverIsFailClosed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	got := resolveClientIPForTest(nil, "198.51.100.10:4567", map[string]string{"X-Forwarded-For": "203.0.113.9"})
	if got != "198.51.100.10" {
		t.Fatalf("nil resolver trusted xff: got %q", got)
	}
}

func TestLoginLockUsesTrustedClientIPBoundary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, test := range []struct {
		name     string
		trusted  string
		remote   string
		xff      string
		lockedIP string
	}{
		{
			name:     "forged xff cannot evade real peer ip lock",
			trusted:  "",
			remote:   "198.51.100.10:4567",
			xff:      "203.0.113.9",
			lockedIP: "198.51.100.10",
		},
		{
			name:     "trusted proxy locks injected client ip",
			trusted:  "10.0.0.0/8",
			remote:   "10.0.0.5:4567",
			xff:      "203.0.113.9",
			lockedIP: "203.0.113.9",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, _ := newDatumTestStore(t, nil)
			store.clientIP = newClientIPResolver(test.trusted)
			store.conn = newFakeDatumDB()
			redis := store.security.redis.(*fakeSecurityRedis)
			redis.values[store.security.loginLockKey("ip", test.lockedIP)] = "1"

			engine := gin.New()
			engine.POST("/api/auth/login", store.login)
			request := postJSONRequest(http.MethodPost, "/api/auth/login", map[string]string{
				"username": "alice",
				"password": "wrong",
			})
			request.RemoteAddr = test.remote
			request.Header.Set("X-Forwarded-For", test.xff)
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, request)
			if response.Code != http.StatusTooManyRequests {
				t.Fatalf("login status = %d, want 429 when %s is locked; body = %s", response.Code, test.lockedIP, response.Body.String())
			}
		})
	}
}

func TestRequestLogIPUsesSafeClientIPResolver(t *testing.T) {
	gin.SetMode(gin.TestMode)
	listener := &RequestLogListener{clientIP: newClientIPResolver("10.0.0.0/8")}

	trusted := httptest.NewRecorder()
	trustedContext, _ := gin.CreateTestContext(trusted)
	trustedRequest := httptest.NewRequest(http.MethodPost, "/api/users/9", nil)
	trustedRequest.RemoteAddr = "10.0.0.5:4567"
	trustedRequest.Header.Set("X-Forwarded-For", "203.0.113.9")
	trustedContext.Request = trustedRequest
	trustedContext.Writer.WriteHeader(http.StatusOK)
	event := listener.requestEvent(trustedContext, time.Now(), "request-1", "trace-1", "")
	if event.Ip != "203.0.113.9" {
		t.Fatalf("trusted-proxy request log IP = %q, want 203.0.113.9", event.Ip)
	}

	untrusted := httptest.NewRecorder()
	untrustedContext, _ := gin.CreateTestContext(untrusted)
	untrustedRequest := httptest.NewRequest(http.MethodPost, "/api/users/9", nil)
	untrustedRequest.RemoteAddr = "198.51.100.10:4567"
	untrustedRequest.Header.Set("X-Forwarded-For", "203.0.113.9")
	untrustedContext.Request = untrustedRequest
	untrustedContext.Writer.WriteHeader(http.StatusOK)
	event = listener.requestEvent(untrustedContext, time.Now(), "request-2", "trace-2", "")
	if event.Ip != "198.51.100.10" {
		t.Fatalf("untrusted request log IP = %q, want 198.51.100.10", event.Ip)
	}
}
