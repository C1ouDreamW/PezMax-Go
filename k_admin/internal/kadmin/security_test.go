package kadmin

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"time"
)

type fakeSecurityRedis struct {
	mu       sync.Mutex
	values   map[string]string
	counters map[string]int
	ttls     map[string]int
}

func newFakeSecurityRedis() *fakeSecurityRedis {
	return &fakeSecurityRedis{values: make(map[string]string), counters: make(map[string]int), ttls: make(map[string]int)}
}

func (f *fakeSecurityRedis) do(args ...string) (interface{}, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(args) == 0 {
		return nil, errors.New("missing command")
	}
	switch args[0] {
	case "SET":
		if len(args) >= 5 && args[3] == "NX" {
			if _, exists := f.values[args[1]]; exists {
				return nil, errRedisNil
			}
		}
		f.values[args[1]] = args[2]
		ttl := 0
		for index := 3; index+1 < len(args); index++ {
			if strings.EqualFold(args[index], "EX") {
				if parsed, err := strconv.Atoi(args[index+1]); err == nil {
					ttl = parsed
				}
			}
		}
		if ttl > 0 {
			f.ttls[args[1]] = ttl
		} else {
			delete(f.ttls, args[1])
		}
		return "OK", nil
	case "GET":
		value, exists := f.values[args[1]]
		if !exists {
			return nil, errRedisNil
		}
		return value, nil
	case "GETDEL":
		value, exists := f.values[args[1]]
		if !exists {
			return nil, errRedisNil
		}
		delete(f.values, args[1])
		delete(f.ttls, args[1])
		return value, nil
	case "EXISTS":
		_, exists := f.values[args[1]]
		if exists {
			return int64(1), nil
		}
		return int64(0), nil
	case "TTL":
		_, hasValue := f.values[args[1]]
		_, hasCounter := f.counters[args[1]]
		if !hasValue && !hasCounter {
			return int64(-2), nil
		}
		if ttl, ok := f.ttls[args[1]]; ok {
			return int64(ttl), nil
		}
		return int64(-1), nil
	case "DEL":
		var deleted int64
		for _, key := range args[1:] {
			if _, exists := f.values[key]; exists {
				delete(f.values, key)
				deleted++
			}
			delete(f.counters, key)
			delete(f.ttls, key)
		}
		return deleted, nil
	case "EVAL":
		return f.eval(args)
	default:
		return nil, errors.New("unsupported fake redis command: " + args[0])
	}
}

func (f *fakeSecurityRedis) eval(args []string) (interface{}, error) {
	if strings.Contains(args[1], "rate-limit") {
		key := args[3]
		window, _ := strconv.Atoi(args[4])
		f.counters[key]++
		if f.counters[key] == 1 && window > 0 {
			f.ttls[key] = window
		}
		return int64(f.counters[key]), nil
	}
	if strings.Contains(args[1], "INCR") {
		failureKey, lockKey := args[3], args[4]
		window, _ := strconv.Atoi(args[5])
		threshold, _ := strconv.Atoi(args[6])
		lockDuration, _ := strconv.Atoi(args[7])
		f.counters[failureKey]++
		if f.counters[failureKey] == 1 && window > 0 {
			f.ttls[failureKey] = window
		}
		if f.counters[failureKey] >= threshold {
			f.values[lockKey] = "1"
			if lockDuration > 0 {
				f.ttls[lockKey] = lockDuration
			}
			delete(f.counters, failureKey)
			delete(f.ttls, failureKey)
			return int64(1), nil
		}
		return int64(0), nil
	}
	key, expected := args[3], args[4]
	if f.values[key] != expected {
		return int64(0), nil
	}
	if strings.Contains(args[1], "EXPIRE") {
		return int64(1), nil
	}
	if len(args) >= 7 {
		f.values[key] = args[5]
	} else {
		delete(f.values, key)
	}
	return int64(1), nil
}

func fakeSecurityService() (*securityService, *fakeSecurityRedis) {
	redis := newFakeSecurityRedis()
	return &securityService{keyPrefix: "test:security", redis: redis, secret: []byte("test-secret")}, redis
}

func TestCaptchaIsRasterizedSingleUseAndRejectsWrongAnswer(t *testing.T) {
	service, redis := fakeSecurityService()
	challenge, err := service.issueCaptcha(time.Minute)
	if err != nil {
		t.Fatalf("issue captcha: %v", err)
	}
	if challenge.ID == "" || challenge.ExpiresIn != 60 || !strings.HasPrefix(challenge.Image, "data:image/png;base64,") {
		t.Fatalf("unexpected challenge: %#v", challenge)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(challenge.Image, "data:image/png;base64,"))
	if err != nil {
		t.Fatalf("decode captcha image: %v", err)
	}
	image, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode captcha PNG: %v", err)
	}
	if bounds := image.Bounds(); bounds.Dx() != 190 || bounds.Dy() != 56 {
		t.Fatalf("captcha image bounds = %v", bounds)
	}
	if stored := redis.values[service.captchaKey(challenge.ID)]; stored == "" {
		t.Fatal("captcha digest was not stored")
	}

	const id = "known-captcha"
	const answer = "012345"
	if err := service.storeCaptcha(id, answer, time.Minute); err != nil {
		t.Fatalf("store known captcha: %v", err)
	}
	if err := service.verifyCaptcha(id, answer); err != nil {
		t.Fatalf("verify captcha: %v", err)
	}
	if !errors.Is(service.verifyCaptcha(id, answer), errCaptchaInvalid) {
		t.Fatal("captcha replay should be rejected")
	}

	const secondID = "wrong-captcha"
	if err := service.storeCaptcha(secondID, answer, time.Minute); err != nil {
		t.Fatalf("store second captcha: %v", err)
	}
	if !errors.Is(service.verifyCaptcha(secondID, "999999"), errCaptchaInvalid) {
		t.Fatal("wrong captcha answer should be rejected")
	}
	if !errors.Is(service.verifyCaptcha(secondID, answer), errCaptchaInvalid) {
		t.Fatal("wrong answer must consume the challenge")
	}
}

func TestCaptchaRendererNoLongerDecodableFromFixedTemplate(t *testing.T) {
	const iterations = 32
	bboxes := map[[4]int]struct{}{}
	minXs := map[int]struct{}{}
	widths := map[int]struct{}{}
	heights := map[int]struct{}{}
	for range iterations {
		canvas, err := renderCaptcha("H")
		if err != nil {
			t.Fatalf("render captcha: %v", err)
		}
		minX, minY, maxX, maxY := 1000, 1000, -1, -1
		for y := 0; y < canvas.Bounds().Dy(); y++ {
			for x := 0; x < canvas.Bounds().Dx(); x++ {
				r, g, b, _ := canvas.At(x, y).RGBA()
				if int(r>>8)+int(g>>8)+int(b>>8) < 260 {
					if x < minX {
						minX = x
					}
					if x > maxX {
						maxX = x
					}
					if y < minY {
						minY = y
					}
					if y > maxY {
						maxY = y
					}
				}
			}
		}
		if maxX < 0 {
			t.Fatal("rendered captcha has no foreground glyph pixels")
		}
		bboxes[[4]int{minX, minY, maxX, maxY}] = struct{}{}
		minXs[minX] = struct{}{}
		widths[maxX-minX+1] = struct{}{}
		heights[maxY-minY+1] = struct{}{}
	}
	if len(minXs) < 3 || len(widths) < 3 || len(heights) < 3 {
		t.Fatalf("glyph placement/scale stayed deterministic: minX=%d widths=%d heights=%d", len(minXs), len(widths), len(heights))
	}
	if len(bboxes) < 10 {
		t.Fatalf("only %d distinct glyph boxes across %d renders; fixed template risk", len(bboxes), iterations)
	}
	first, err := renderCaptcha("ABCDEF")
	if err != nil {
		t.Fatalf("render first multi-char captcha: %v", err)
	}
	second, err := renderCaptcha("ABCDEF")
	if err != nil {
		t.Fatalf("render second multi-char captcha: %v", err)
	}
	if bytes.Equal(first.Pix, second.Pix) {
		t.Fatal("two renders of the same answer produced identical pixels")
	}
}

func TestRandomCaptchaCodeUsesBroadenedGlyphAlphabet(t *testing.T) {
	seen := map[rune]bool{}
	for range 64 {
		code, err := randomCaptchaCode(6)
		if err != nil {
			t.Fatalf("generate captcha code: %v", err)
		}
		runes := []rune(code)
		if len(runes) != 6 {
			t.Fatalf("code rune length = %d, want 6", len(runes))
		}
		for _, r := range runes {
			if _, ok := captchaGlyphs[r]; !ok {
				t.Fatalf("generated code contains unsupported glyph %q", r)
			}
			seen[r] = true
		}
	}
	if len(seen) < 8 {
		t.Fatalf("captcha alphabet produced only %d distinct characters", len(seen))
	}
}

func TestRateLimitCountsWithTTLAndRejectsOverLimit(t *testing.T) {
	service, redis := fakeSecurityService()
	for attempt := 1; attempt <= 2; attempt++ {
		allowed, retryAfter, err := service.allowRateLimit("captcha", "test-subject", 2, time.Minute)
		if err != nil || !allowed || retryAfter != 0 {
			t.Fatalf("attempt %d: allowed=%v retry=%v err=%v", attempt, allowed, retryAfter, err)
		}
	}
	allowed, retryAfter, err := service.allowRateLimit("captcha", "test-subject", 2, time.Minute)
	if err != nil || allowed || retryAfter <= 0 {
		t.Fatalf("over-limit: allowed=%v retry=%v err=%v", allowed, retryAfter, err)
	}
	key := service.rateLimitKey("captcha", "test-subject")
	ttl, err := redis.do("TTL", key)
	if err != nil {
		t.Fatalf("read rate-limit TTL: %v", err)
	}
	if parsed, ok := ttl.(int64); !ok || parsed <= 0 {
		t.Fatalf("rate-limit key TTL = %v, want positive", ttl)
	}
}

func TestSecurityAnswerFailuresLockAccountAndIPWithTTL(t *testing.T) {
	service, redis := fakeSecurityService()
	policy := securityPolicy{
		SecurityAnswerFailureThreshold: 2,
		SecurityAnswerFailureWindow:    time.Minute,
		SecurityAnswerLockDuration:     5 * time.Minute,
		LoginIPWhitelist:               []string{"127.0.0.1"},
	}
	if locked, err := service.recordSecurityAnswerFailure("Alice", "127.0.0.1", policy); err != nil || locked {
		t.Fatalf("first failure: locked=%v err=%v", locked, err)
	}
	if locked, err := service.recordSecurityAnswerFailure("alice", "127.0.0.1", policy); err != nil || !locked {
		t.Fatalf("second normalized failure: locked=%v err=%v", locked, err)
	}
	if locked, err := service.securityAnswerLocked("ALICE", "203.0.113.9", policy); err != nil || !locked {
		t.Fatalf("account lock lookup: locked=%v err=%v", locked, err)
	}
	lockKey := service.securityAnswerLockKey("account", normalizeAccount("alice"))
	ttl, err := redis.do("TTL", lockKey)
	if err != nil {
		t.Fatalf("read security answer lock TTL: %v", err)
	}
	if value, ok := ttl.(int64); !ok || value <= 0 || value > 300 {
		t.Fatalf("security answer lock TTL = %v, want (0, 300]", ttl)
	}

	ipService, ipRedis := fakeSecurityService()
	ipPolicy := policy
	ipPolicy.LoginIPWhitelist = nil
	if locked, err := ipService.recordSecurityAnswerFailure("bob", "203.0.113.9", ipPolicy); err != nil || locked {
		t.Fatalf("bob first failure: locked=%v err=%v", locked, err)
	}
	if locked, err := ipService.recordSecurityAnswerFailure("carol", "203.0.113.9", ipPolicy); err != nil || !locked {
		t.Fatalf("carol first failure should lock shared IP: locked=%v err=%v", locked, err)
	}
	if locked, err := ipService.securityAnswerLocked("dave", "203.0.113.9", ipPolicy); err != nil || !locked {
		t.Fatalf("IP lock lookup: locked=%v err=%v", locked, err)
	}
	ipLockKey := ipService.securityAnswerLockKey("ip", "203.0.113.9")
	ipTTL, err := ipRedis.do("TTL", ipLockKey)
	if err != nil {
		t.Fatalf("read IP lock TTL: %v", err)
	}
	if value, ok := ipTTL.(int64); !ok || value <= 0 {
		t.Fatalf("IP lock TTL = %v, want positive", ipTTL)
	}
}

func TestLoginFailureLocksAndUnlocksAccount(t *testing.T) {
	service, _ := fakeSecurityService()
	policy := securityPolicy{
		LoginLockEnabled:        true,
		LoginFailureThreshold:   3,
		LoginIPFailureThreshold: 20,
		LoginFailureWindow:      time.Minute,
		LoginLockDuration:       time.Minute,
		LoginIPWhitelist:        []string{"127.0.0.1"},
	}
	for attempt := 1; attempt <= 2; attempt++ {
		locked, err := service.recordLoginFailure("Admin", "127.0.0.1", policy)
		if err != nil || locked {
			t.Fatalf("attempt %d: locked=%v err=%v", attempt, locked, err)
		}
	}
	locked, err := service.recordLoginFailure("admin", "127.0.0.1", policy)
	if err != nil || !locked {
		t.Fatalf("threshold attempt: locked=%v err=%v", locked, err)
	}
	locked, err = service.loginLocked("ADMIN", "127.0.0.1", policy)
	if err != nil || !locked {
		t.Fatalf("stored lock: locked=%v err=%v", locked, err)
	}
	if err := service.unlockLogin("admin", ""); err != nil {
		t.Fatalf("unlock login: %v", err)
	}
	locked, err = service.loginLocked("admin", "127.0.0.1", policy)
	if err != nil || locked {
		t.Fatalf("after unlock: locked=%v err=%v", locked, err)
	}
}

func TestIdempotencyMiddlewareAuthenticatesBeforeRequiringKey(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := &Store{auth: &authService{secret: []byte("test-secret")}}
	engine := gin.New()
	engine.Use(store.idempotencyMiddleware())
	engine.POST("/api/users", func(c *gin.Context) { c.Status(http.StatusNoContent) })

	request := httptest.NewRequest(http.MethodPost, "/api/users", strings.NewReader(`{}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)

	if response.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated protected mutation status = %d, want 401; body=%s", response.Code, response.Body.String())
	}
}

func TestIdempotencyCompletesReplaysAndRejectsChangedRequest(t *testing.T) {
	service, _ := fakeSecurityService()
	first, err := service.beginIdempotency("user:7", "request-123", "digest-a", time.Minute)
	if err != nil || first.reservation == nil {
		t.Fatalf("reserve request: %#v err=%v", first, err)
	}
	if _, err := service.beginIdempotency("user:7", "request-123", "digest-a", time.Minute); !errors.Is(err, errIdempotencyRunning) {
		t.Fatalf("concurrent duplicate error = %v", err)
	}
	if err := service.completeIdempotency(*first.reservation, 200, "application/json", []byte(`{"code":0}`), time.Minute); err != nil {
		t.Fatalf("complete request: %v", err)
	}
	replay, err := service.beginIdempotency("user:7", "request-123", "digest-a", time.Minute)
	if err != nil || replay.replay == nil || replay.replay.Status != 200 {
		t.Fatalf("replay request: %#v err=%v", replay, err)
	}
	if _, err := service.beginIdempotency("user:7", "request-123", "digest-b", time.Minute); !errors.Is(err, errIdempotencyConflict) {
		t.Fatalf("changed request error = %v", err)
	}
	encoded, _ := json.Marshal(replay.replay)
	if strings.Contains(string(encoded), "digest-b") {
		t.Fatal("stored response was unexpectedly replaced")
	}
}

func TestIdempotencyReservationCanBeRenewedByOwnerOnly(t *testing.T) {
	service, _ := fakeSecurityService()
	result, err := service.beginIdempotency("user:7", "request-renew", "digest", time.Minute)
	if err != nil || result.reservation == nil {
		t.Fatalf("reserve request: %#v err=%v", result, err)
	}
	if err := service.renewIdempotency(*result.reservation, time.Minute); err != nil {
		t.Fatalf("renew reservation: %v", err)
	}
	other := *result.reservation
	other.processing = `{"owner":"other"}`
	if err := service.renewIdempotency(other, time.Minute); err == nil {
		t.Fatal("a different owner must not renew the reservation")
	}
}

func TestBusinessAuditDescriptorsCoverCriticalMutations(t *testing.T) {
	tests := []struct {
		method, path, resource, action, id string
	}{
		{"POST", "/api/users", "user", "create", "new"},
		{"PUT", "/api/users/3/password", "user", "password", "3"},
		{"PUT", "/api/rbac/roles/4/menus", "role", "assign-menus", "4"},
		{"PUT", "/api/admin-menus", "menu", "reorder", "all"},
		{"DELETE", "/api/files/9", "file", "delete", "9"},
		{"POST", "/api/jobs/8/run", "job", "run", "8"},
	}
	for _, tt := range tests {
		descriptor, ok := describeBusinessMutation(tt.method, tt.path)
		if !ok || descriptor.Resource != tt.resource || descriptor.Action != tt.action || descriptor.ResourceID != tt.id {
			t.Fatalf("%s %s descriptor = %#v, ok=%v", tt.method, tt.path, descriptor, ok)
		}
	}
	if _, ok := describeBusinessMutation("GET", "/api/users"); ok {
		t.Fatal("read request must not create business audit event")
	}
}

func TestAuditSanitizerRedactsConfigSecretsAndImportContent(t *testing.T) {
	value := map[string]interface{}{
		"items": []interface{}{
			map[string]interface{}{"key": "auth.default_password", "value": "real-password"},
		},
		"content": "sensitive import payload",
	}
	encoded, _ := json.Marshal(sanitizeJSONValue(value, 0))
	text := string(encoded)
	if strings.Contains(text, "real-password") || strings.Contains(text, "sensitive import payload") {
		t.Fatalf("sensitive audit payload leaked: %s", text)
	}
}
