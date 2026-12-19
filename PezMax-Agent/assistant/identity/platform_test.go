package identity

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant"
)

func testResolver(t *testing.T, baseURL string, mutate func(*PlatformConfig)) *PlatformResolver {
	t.Helper()
	config := PlatformConfig{
		RootURL:           baseURL,
		AllowInsecureHTTP: true,
		Timeout:           2 * time.Second,
	}
	if mutate != nil {
		mutate(&config)
	}
	resolver, err := NewPlatformResolver(config)
	if err != nil {
		t.Fatalf("NewPlatformResolver(%q): %v", baseURL, err)
	}
	return resolver
}

func TestNewPlatformResolverConfigValidation(t *testing.T) {
	validMeta := func(raw string, allowHTTP bool) *PlatformResolver {
		t.Helper()
		resolver, err := NewPlatformResolver(PlatformConfig{RootURL: raw, AllowInsecureHTTP: allowHTTP})
		if err != nil {
			t.Fatalf("NewPlatformResolver(%q, allowHTTP=%v): %v", raw, allowHTTP, err)
		}
		return resolver
	}

	t.Run("https is the default", func(t *testing.T) {
		resolver := validMeta("https://Platform.Example", false)
		if resolver.issuer != "https://platform.example" {
			t.Fatalf("issuer = %q", resolver.issuer)
		}
		if resolver.endpoint != "https://platform.example/datum/user/getInfo" {
			t.Fatalf("endpoint = %q", resolver.endpoint)
		}
	})

	t.Run("http requires explicit opt-in", func(t *testing.T) {
		if _, err := NewPlatformResolver(PlatformConfig{RootURL: "http://127.0.0.1:9033"}); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("http without opt-in error = %v", err)
		}
		resolver := validMeta("http://127.0.0.1:9033", true)
		if resolver.endpoint != "http://127.0.0.1:9033/datum/user/getInfo" {
			t.Fatalf("endpoint = %q", resolver.endpoint)
		}
	})

	t.Run("root path normalization collapses slashes", func(t *testing.T) {
		cases := map[string]struct {
			root     string
			issuer   string
			endpoint string
		}{
			"empty path":        {"https://example.test", "https://example.test", "https://example.test/datum/user/getInfo"},
			"slash root":        {"https://example.test/", "https://example.test", "https://example.test/datum/user/getInfo"},
			"single prefix":     {"https://example.test/api", "https://example.test/api", "https://example.test/api/datum/user/getInfo"},
			"duplicate slashes": {"https://example.test//api//v1/", "https://example.test/api/v1", "https://example.test/api/v1/datum/user/getInfo"},
		}
		for name, test := range cases {
			t.Run(name, func(t *testing.T) {
				resolver := validMeta(test.root, false)
				if resolver.issuer != test.issuer || resolver.endpoint != test.endpoint {
					t.Fatalf("issuer=%q endpoint=%q", resolver.issuer, resolver.endpoint)
				}
				if strings.Contains(resolver.endpoint, "//datum") || strings.Contains(strings.TrimPrefix(resolver.endpoint, "https://"), "//") {
					t.Fatalf("endpoint has duplicate slashes: %q", resolver.endpoint)
				}
			})
		}
	})

	badRoots := []string{
		"",
		"ftp://example.test",
		"https://user:pass@example.test",
		"https://example.test?x=1",
		"https://example.test/#frag",
		"https://example.test/api/../other",
		"https://example.test/api/%2e%2e/other",
		"https:///missing-host",
		"//example.test",
	}
	for _, raw := range badRoots {
		t.Run("reject "+raw, func(t *testing.T) {
			if _, err := NewPlatformResolver(PlatformConfig{RootURL: raw, AllowInsecureHTTP: true}); !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("NewPlatformResolver(%q) error = %v", raw, err)
			}
		})
	}

	if _, err := NewPlatformResolver(PlatformConfig{RootURL: "https://example.test", Timeout: -time.Second}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("negative timeout error = %v", err)
	}
	if _, err := NewPlatformResolver(PlatformConfig{RootURL: "https://example.test", Timeout: maxRequestTimeout + time.Second}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("oversized timeout error = %v", err)
	}
	if _, err := NewPlatformResolver(PlatformConfig{RootURL: "https://example.test", MaxResponseBytes: -1}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("negative body limit error = %v", err)
	}
	if _, err := NewPlatformResolver(PlatformConfig{RootURL: "https://example.test", MaxResponseBytes: maxMaxResponseBytes + 1}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("oversized body limit error = %v", err)
	}
}

func TestResolveUsesFixedGetInfoEndpointAndOriginalBearer(t *testing.T) {
	var gotMethod, gotPath, gotAuth, gotAccept, gotRawQuery string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath, gotAuth, gotAccept, gotRawQuery = r.Method, r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Accept"), r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"code":0,"data":{"user":{"userId":7,"status":"1"}}}`)
	}))
	defer server.Close()

	resolver := testResolver(t, server.URL+"/api/", nil)
	identity, err := resolver.Resolve(context.Background(), "original-session-token")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if gotMethod != http.MethodGet {
		t.Fatalf("method = %q", gotMethod)
	}
	if gotPath != "/api/datum/user/getInfo" {
		t.Fatalf("path = %q", gotPath)
	}
	if gotAuth != "Bearer original-session-token" {
		t.Fatalf("authorization = %q", gotAuth)
	}
	if gotAccept != "application/json" || gotRawQuery != "" {
		t.Fatalf("accept=%q query=%q", gotAccept, gotRawQuery)
	}
	if identity.Issuer != server.URL+"/api" || identity.Subject != "7" {
		t.Fatalf("identity = %+v", identity)
	}
	if strings.Contains(identity.Issuer, "original-session-token") || strings.Contains(identity.Subject, "original-session-token") {
		t.Fatalf("identity retained token: %+v", identity)
	}
}

func TestResolveAcceptsCodesAndBigUserIDsWithoutFloatLoss(t *testing.T) {
	const (
		overFloatSafe = "9007199254740993"
		maxInt64      = "9223372036854775807"
	)
	cases := []struct {
		name     string
		body     string
		expected string
	}{
		{"code zero numeric id", `{"code":0,"data":{"user":{"userId":7,"status":"1"}}}`, "7"},
		{"code 200 numeric id", `{"code":200,"data":{"user":{"userId":8,"status":"1"}}}`, "8"},
		{"code string", `{"code":"0","data":{"user":{"userId":9,"status":"1"}}}`, "9"},
		{"string user id", `{"code":0,"data":{"user":{"userId":"9007199254740993","status":"1"}}}`, overFloatSafe},
		{"number user id beyond float53", `{"code":0,"data":{"user":{"userId":9007199254740993,"status":"1"}}}`, overFloatSafe},
		{"max int64 numeric", `{"code":0,"data":{"user":{"userId":9223372036854775807,"status":"1"}}}`, maxInt64},
		{"max int64 string", `{"code":0,"data":{"user":{"userId":"9223372036854775807","status":"1"}}}`, maxInt64},
		{"numeric enabled status", `{"code":0,"data":{"user":{"userId":10,"status":1}}}`, "10"},
		{"decimal enabled status form", `{"code":0,"data":{"user":{"userId":11,"status":"1.0"}}}`, "11"},
		{"leading zero string", `{"code":0,"data":{"user":{"userId":"00012","status":"1"}}}`, "12"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, test.body)
			}))
			defer server.Close()
			identity, err := testResolver(t, server.URL, nil).Resolve(context.Background(), "token")
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			if identity.Subject != test.expected {
				t.Fatalf("subject = %q, want %q", identity.Subject, test.expected)
			}
		})
	}
}

func TestResolveRejectsInvalidUserAndStatus(t *testing.T) {
	cases := []struct {
		name   string
		body   string
		target error
	}{
		{"missing code", `{"data":{"user":{"userId":7,"status":"1"}}}`, ErrInvalidIdentity},
		{"wrong code", `{"code":3,"data":{"user":{"userId":7,"status":"1"}}}`, ErrInvalidIdentity},
		{"code 401 in body", `{"code":401,"data":{"user":{"userId":7,"status":"1"}}}`, ErrUnauthenticated},
		{"missing data", `{"code":0}`, ErrInvalidIdentity},
		{"null data", `{"code":0,"data":null}`, ErrInvalidIdentity},
		{"missing user", `{"code":0,"data":{"roles":[]}}`, ErrInvalidIdentity},
		{"null user", `{"code":0,"data":{"user":null}}`, ErrInvalidIdentity},
		{"zero userId", `{"code":0,"data":{"user":{"userId":0,"status":"1"}}}`, ErrInvalidIdentity},
		{"zero string userId", `{"code":0,"data":{"user":{"userId":"0","status":"1"}}}`, ErrInvalidIdentity},
		{"negative userId", `{"code":0,"data":{"user":{"userId":-7,"status":"1"}}}`, ErrInvalidIdentity},
		{"negative string userId", `{"code":0,"data":{"user":{"userId":"-7","status":"1"}}}`, ErrInvalidIdentity},
		{"float userId", `{"code":0,"data":{"user":{"userId":7.0,"status":"1"}}}`, ErrInvalidIdentity},
		{"float string userId", `{"code":0,"data":{"user":{"userId":"7.0","status":"1"}}}`, ErrInvalidIdentity},
		{"exponent userId", `{"code":0,"data":{"user":{"userId":7e0,"status":"1"}}}`, ErrInvalidIdentity},
		{"overflow userId number", `{"code":0,"data":{"user":{"userId":9223372036854775808,"status":"1"}}}`, ErrInvalidIdentity},
		{"overflow userId string", `{"code":0,"data":{"user":{"userId":"9223372036854775808","status":"1"}}}`, ErrInvalidIdentity},
		{"null userId", `{"code":0,"data":{"user":{"userId":null,"status":"1"}}}`, ErrInvalidIdentity},
		{"bool userId", `{"code":0,"data":{"user":{"userId":true,"status":"1"}}}`, ErrInvalidIdentity},
		{"missing userId", `{"code":0,"data":{"user":{"status":"1"}}}`, ErrInvalidIdentity},
		{"disabled string status", `{"code":0,"data":{"user":{"userId":7,"status":"0"}}}`, ErrUnauthenticated},
		{"disabled numeric status", `{"code":0,"data":{"user":{"userId":7,"status":0}}}`, ErrUnauthenticated},
		{"disabled decimal status", `{"code":0,"data":{"user":{"userId":7,"status":"0.0"}}}`, ErrUnauthenticated},
		{"missing status", `{"code":0,"data":{"user":{"userId":7}}}`, ErrInvalidIdentity},
		{"unknown status", `{"code":0,"data":{"user":{"userId":7,"status":"2"}}}`, ErrInvalidIdentity},
		{"null status", `{"code":0,"data":{"user":{"userId":7,"status":null}}}`, ErrInvalidIdentity},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, test.body)
			}))
			defer server.Close()
			_, err := testResolver(t, server.URL, nil).Resolve(context.Background(), "token")
			if !errors.Is(err, test.target) {
				t.Fatalf("error = %v, want %v", err, test.target)
			}
		})
	}
}

func TestResolveErrorClassesAndNoSecretLeak(t *testing.T) {
	const (
		token      = "fixture-secret-token"
		bodySecret = "UPSTREAM_SECRET_BODY"
	)
	cases := []struct {
		name     string
		handler  http.HandlerFunc
		expected error
	}{
		{
			"unauthorized",
			func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusUnauthorized)
				fmt.Fprint(w, bodySecret)
			},
			ErrUnauthenticated,
		},
		{
			"forbidden",
			func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprint(w, bodySecret)
			},
			ErrUnauthenticated,
		},
		{
			"server error",
			func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				fmt.Fprint(w, bodySecret)
			},
			ErrUnavailable,
		},
		{
			"not found",
			func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, bodySecret)
			},
			ErrUnavailable,
		},
		{
			"rate limited",
			func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusTooManyRequests)
			},
			ErrUnavailable,
		},
		{
			"malformed json",
			func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `{"code":0,"data":{%s}`, bodySecret)
			},
			ErrInvalidIdentity,
		},
		{
			"trailing data",
			func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `{"code":0,"data":{"user":{"userId":7,"status":"1"}}} %s`, bodySecret)
			},
			ErrInvalidIdentity,
		},
		{
			"redirect not followed",
			func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", "http://127.0.0.1:1/other")
				w.WriteHeader(http.StatusFound)
			},
			ErrUnavailable,
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(test.handler)
			defer server.Close()
			_, err := testResolver(t, server.URL, nil).Resolve(context.Background(), token)
			if !errors.Is(err, test.expected) {
				t.Fatalf("error = %v, want %v", err, test.expected)
			}
			if strings.Contains(err.Error(), token) {
				t.Fatalf("error leaked token: %v", err)
			}
			if strings.Contains(err.Error(), bodySecret) {
				t.Fatalf("error leaked response body: %v", err)
			}
		})
	}
}

func TestResolveRejectsTokenBeforeRequest(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		fmt.Fprint(w, `{"code":0,"data":{"user":{"userId":7,"status":"1"}}}`)
	}))
	defer server.Close()
	resolver := testResolver(t, server.URL, nil)

	badTokens := []string{"", "with space", "line\r\nbreak", "tab\tchar", strings.Repeat("a", maxBearerTokenBytes+1)}
	for _, token := range badTokens {
		_, err := resolver.Resolve(context.Background(), token)
		if !errors.Is(err, ErrUnauthenticated) {
			t.Fatalf("token %q error = %v", token, err)
		}
		if token != "" && strings.Contains(err.Error(), token) {
			t.Fatalf("error leaked token %q: %v", token, err)
		}
	}
	if requests != 0 {
		t.Fatalf("platform received %d requests for invalid tokens", requests)
	}
}

func TestResolveDoesNotFollowRedirectOrUseProxy(t *testing.T) {
	redirected := 0
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirected++
		fmt.Fprint(w, `{"code":0,"data":{"user":{"userId":7,"status":"1"}}}`)
	}))
	defer second.Close()

	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, second.URL+"/datum/user/getInfo", http.StatusFound)
	}))
	defer first.Close()

	_, err := testResolver(t, first.URL, nil).Resolve(context.Background(), "token")
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("redirect error = %v", err)
	}
	if redirected != 0 {
		t.Fatalf("redirect target received %d requests", redirected)
	}

	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"code":0,"data":{"user":{"userId":7,"status":"1"}}}`)
	}))
	defer direct.Close()
	identity, err := testResolver(t, direct.URL, nil).Resolve(context.Background(), "token")
	if err != nil || identity.Subject != "7" {
		t.Fatalf("proxy environment affected request: identity=%+v err=%v", identity, err)
	}
}

func TestResolveBoundsTimeoutAndResponseBody(t *testing.T) {
	t.Run("timeout", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-time.After(500 * time.Millisecond):
				fmt.Fprint(w, `{"code":0,"data":{"user":{"userId":7,"status":"1"}}}`)
			case <-r.Context().Done():
			}
		}))
		defer server.Close()
		resolver := testResolver(t, server.URL, func(config *PlatformConfig) {
			config.Timeout = 30 * time.Millisecond
		})
		start := time.Now()
		_, err := resolver.Resolve(context.Background(), "token")
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("timeout error = %v", err)
		}
		if elapsed := time.Since(start); elapsed > 400*time.Millisecond {
			t.Fatalf("Resolve exceeded bounded timeout: %s", elapsed)
		}
	})

	t.Run("response body limit", func(t *testing.T) {
		secret := strings.Repeat("BODY_SECRET", 100)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `{"code":0,"data":{"user":{"userId":7,"status":"1"}},"extra":"`+secret+`"}`)
		}))
		defer server.Close()
		resolver := testResolver(t, server.URL, func(config *PlatformConfig) {
			config.MaxResponseBytes = 128
		})
		_, err := resolver.Resolve(context.Background(), "token")
		if !errors.Is(err, ErrInvalidIdentity) {
			t.Fatalf("oversized body error = %v", err)
		}
		if strings.Contains(err.Error(), "BODY_SECRET") {
			t.Fatalf("error leaked oversized body: %v", err)
		}
	})

	t.Run("caller context cancellation", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-time.After(500 * time.Millisecond):
			case <-r.Context().Done():
			}
		}))
		defer server.Close()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := testResolver(t, server.URL, nil).Resolve(ctx, "token")
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("canceled context error = %v", err)
		}
	})
}

func TestResolveNullAndNonObjectScalarsRejected(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `null`)
	}))
	defer server.Close()
	_, err := testResolver(t, server.URL, nil).Resolve(context.Background(), "token")
	if !errors.Is(err, ErrInvalidIdentity) {
		t.Fatalf("null response error = %v", err)
	}
}

// Keep the compile-time contract assertion visible in tests as well.
var _ assistant.IdentityResolver = (*PlatformResolver)(nil)
