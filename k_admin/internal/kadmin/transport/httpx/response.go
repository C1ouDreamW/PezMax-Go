package httpx

import (
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/gin-gonic/gin"
)

func Success(c *gin.Context, data interface{}) {
	c.JSON(http.StatusOK, gin.H{
		"code":    0,
		"message": "ok",
		"msg":     "ok",
		"data":    data,
	})
}

func Fail(c *gin.Context, status int, message string) {
	c.JSON(status, gin.H{
		"code":    status,
		"message": message,
		"msg":     message,
		"data":    nil,
	})
}

const (
	corsAllowedOriginsEnv = "KADMIN_CORS_ALLOWED_ORIGINS"
	securityCSP            = "default-src 'none'; frame-ancestors 'none'; base-uri 'none'"
)

// defaultCORSAllowedOrigins keeps local development (admin-web dev server,
// compose admin-web and edge ports) working without reflecting arbitrary
// origins. Production deployments extend the list explicitly through env.
var defaultCORSAllowedOrigins = []string{
	"http://localhost:18088",
	"http://127.0.0.1:18088",
	"http://localhost:8080",
	"http://127.0.0.1:8080",
	"http://localhost:5173",
	"http://127.0.0.1:5173",
	"http://localhost:9033",
	"http://127.0.0.1:9033",
}

// SecurityHeaders adds baseline hardening headers to every response. The CSP
// only permits none for resources, which keeps JSON API responses untouched.
func SecurityHeaders() gin.HandlerFunc {
	return func(c *gin.Context) {
		header := c.Writer.Header()
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("X-Frame-Options", "DENY")
		header.Set("Referrer-Policy", "no-referrer")
		header.Set("Content-Security-Policy", securityCSP)
		c.Next()
	}
}

func CORS() gin.HandlerFunc {
	return CORSWithOrigins(corsAllowedOriginsFromEnv())
}

func corsAllowedOriginsFromEnv() []string {
	raw := strings.TrimSpace(os.Getenv(corsAllowedOriginsEnv))
	if raw == "" {
		return defaultCORSAllowedOrigins
	}
	values := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == '\r' || r == ' ' || r == '\t'
	})
	if len(values) == 0 {
		return defaultCORSAllowedOrigins
	}
	return values
}

func CORSWithOrigins(allowed []string) gin.HandlerFunc {
	allowlist := make(map[string]struct{}, len(allowed))
	for _, origin := range allowed {
		normalized, ok := normalizeCORSOrigin(origin)
		if !ok {
			continue
		}
		allowlist[normalized] = struct{}{}
	}
	return func(c *gin.Context) {
		addVaryOrigin(c.Writer.Header())
		origin := strings.TrimSpace(c.GetHeader("Origin"))
		if origin != "" {
			normalized, ok := normalizeCORSOrigin(origin)
			if ok {
				if _, allowed := allowlist[normalized]; allowed {
					c.Header("Access-Control-Allow-Origin", normalized)
					c.Header("Access-Control-Allow-Credentials", "true")
					c.Header("Access-Control-Allow-Headers", "Authorization, Access-Token, X-Access-Token, Content-Type, Idempotency-Key, X-Requested-With")
					c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
				}
			}
		}
		c.Next()
	}
}

func normalizeCORSOrigin(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if value == "" || value == "*" || strings.EqualFold(value, "null") {
		return "", false
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || parsed.User != nil {
		return "", false
	}
	if parsed.Path != "" {
		return "", false
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", false
	}
	return strings.ToLower(parsed.Scheme + "://" + parsed.Host), true
}

func addVaryOrigin(header http.Header) {
	for _, value := range header.Values("Vary") {
		for _, field := range strings.Split(value, ",") {
			if strings.EqualFold(strings.TrimSpace(field), "Origin") {
				return
			}
		}
	}
	header.Add("Vary", "Origin")
}
