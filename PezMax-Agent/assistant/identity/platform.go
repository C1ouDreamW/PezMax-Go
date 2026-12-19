package identity

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant"
)

const (
	userInfoPath = "/datum/user/getInfo"

	defaultRequestTimeout   = 10 * time.Second
	maxRequestTimeout       = 60 * time.Second
	defaultMaxResponseBytes = 1 << 20
	maxMaxResponseBytes     = 8 << 20
	maxBearerTokenBytes     = 8192
	maxResponseHeaderBytes  = 64 << 10
)

// PlatformConfig is the fixed, deployment-controlled configuration for the
// production platform identity resolver. It never comes from model output,
// request bodies, or client-supplied headers.
type PlatformConfig struct {
	// RootURL is the exact platform root, optionally with a path prefix such as
	// https://platform.example/api. HTTPS is required unless AllowInsecureHTTP
	// is explicitly enabled for a test or internal deployment.
	RootURL string
	// AllowInsecureHTTP opts in to plain HTTP. It is intended only for
	// loopback/intranet tests and fixtures; production leaves it false.
	AllowInsecureHTTP bool
	// Timeout bounds the complete request including reading the response body.
	// Zero uses the 10s default; values above 60s are rejected.
	Timeout time.Duration
	// MaxResponseBytes bounds the response body. Zero uses 1 MiB; values above
	// 8 MiB are rejected.
	MaxResponseBytes int64
}

// PlatformResolver implements assistant.IdentityResolver by asking the fixed
// platform user-info endpoint for the account behind the caller's original
// bearer token. It never forwards the bearer anywhere else and never follows
// redirects or environment proxies.
type PlatformResolver struct {
	client           *http.Client
	endpoint         string
	issuer           string
	timeout          time.Duration
	maxResponseBytes int64
}

var _ assistant.IdentityResolver = (*PlatformResolver)(nil)

// NewPlatformResolver validates the fixed platform root and constructs a
// resolver whose HTTP client has redirects disabled, proxy inheritance
// disabled, compression disabled, bounded headers, and a bounded body reader.
func NewPlatformResolver(config PlatformConfig) (*PlatformResolver, error) {
	root := strings.TrimSpace(config.RootURL)
	if root == "" {
		return nil, fmt.Errorf("%w: platform root url is required", ErrInvalidConfig)
	}
	issuer, err := canonicalRootURL(root, config.AllowInsecureHTTP)
	if err != nil {
		return nil, err
	}
	timeout := config.Timeout
	if timeout == 0 {
		timeout = defaultRequestTimeout
	}
	if timeout < 0 || timeout > maxRequestTimeout {
		return nil, fmt.Errorf("%w: request timeout must be positive and at most %s", ErrInvalidConfig, maxRequestTimeout)
	}
	limit := config.MaxResponseBytes
	if limit == 0 {
		limit = defaultMaxResponseBytes
	}
	if limit < 0 || limit > maxMaxResponseBytes {
		return nil, fmt.Errorf("%w: response body limit must be positive and at most %d bytes", ErrInvalidConfig, maxMaxResponseBytes)
	}

	dialer := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
	// A fresh transport (not http.DefaultTransport) with Proxy nil prevents
	// HTTP_PROXY/HTTPS_PROXY from redirecting the bearer to another host.
	transport := &http.Transport{
		Proxy:                  nil,
		DialContext:            dialer.DialContext,
		DisableCompression:     true,
		MaxResponseHeaderBytes: maxResponseHeaderBytes,
		TLSHandshakeTimeout:    timeout,
		ResponseHeaderTimeout:  timeout,
		ExpectContinueTimeout:  time.Second,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   timeout,
		// Returning ErrUseLastResponse exposes a 3xx response as-is so it is
		// classified as an error; the client never sends the bearer to Location.
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	return &PlatformResolver{
		client:           client,
		endpoint:         issuer + userInfoPath,
		issuer:           issuer,
		timeout:          timeout,
		maxResponseBytes: limit,
	}, nil
}

// canonicalRootURL enforces the fixed scheme/host/path and returns the stable
// issuer string. Path prefixes are collapsed to a single-slash canonical form
// so https://host/api//v1/ becomes https://host/api/v1 and the endpoint never
// contains a duplicate slash.
func canonicalRootURL(raw string, allowInsecureHTTP bool) (string, error) {
	if strings.ContainsAny(raw, "\r\n\t") {
		return "", fmt.Errorf("%w: platform root url contains forbidden whitespace", ErrInvalidConfig)
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("%w: platform root url is not valid", ErrInvalidConfig)
	}
	if parsed.Opaque != "" {
		return "", fmt.Errorf("%w: opaque platform root url is not allowed", ErrInvalidConfig)
	}
	scheme := strings.ToLower(parsed.Scheme)
	switch scheme {
	case "https":
	case "http":
		if !allowInsecureHTTP {
			return "", fmt.Errorf("%w: platform root url must use https unless insecure http is explicitly allowed", ErrInvalidConfig)
		}
	default:
		return "", fmt.Errorf("%w: platform root url must use http or https", ErrInvalidConfig)
	}
	if parsed.Host == "" || parsed.Hostname() == "" {
		return "", fmt.Errorf("%w: platform root url must include a host", ErrInvalidConfig)
	}
	if parsed.User != nil {
		return "", fmt.Errorf("%w: platform root url must not include credentials", ErrInvalidConfig)
	}
	if parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || parsed.RawFragment != "" {
		return "", fmt.Errorf("%w: platform root url must not include a query or fragment", ErrInvalidConfig)
	}
	if strings.Contains(parsed.Path, "\\") || strings.ContainsRune(parsed.Path, '\x00') {
		return "", fmt.Errorf("%w: platform root path contains forbidden characters", ErrInvalidConfig)
	}
	// Escaped or opaque path tricks make the fixed endpoint ambiguous; reject
	// them instead of attempting to decode an attacker-selected route.
	if parsed.RawPath != "" || strings.Contains(parsed.EscapedPath(), "%") {
		return "", fmt.Errorf("%w: platform root path must not contain escaped segments", ErrInvalidConfig)
	}
	basePath, err := normalizeBasePath(parsed.Path)
	if err != nil {
		return "", err
	}
	host := strings.ToLower(parsed.Host)
	if host == "" || strings.ContainsAny(host, " \t\r\n/?#@") {
		return "", fmt.Errorf("%w: platform root host is invalid", ErrInvalidConfig)
	}
	return scheme + "://" + host + basePath, nil
}

func normalizeBasePath(raw string) (string, error) {
	if raw == "" || raw == "/" {
		return "", nil
	}
	if !strings.HasPrefix(raw, "/") {
		return "", fmt.Errorf("%w: platform root path must start with a slash", ErrInvalidConfig)
	}
	segments := make([]string, 0, 4)
	// Empty segments are collapsed: duplicate slashes and a trailing slash
	// must not turn /api/ + /datum/... into /api//datum/....
	for _, segment := range strings.Split(raw, "/") {
		if segment == "" {
			continue
		}
		if segment == "." || segment == ".." {
			return "", fmt.Errorf("%w: platform root path must not contain dot segments", ErrInvalidConfig)
		}
		segments = append(segments, segment)
	}
	if len(segments) == 0 {
		return "", nil
	}
	return "/" + strings.Join(segments, "/"), nil
}

// Resolve sends the caller's original bearer token only to the fixed platform
// /datum/user/getInfo endpoint. It never logs or echoes the token or the raw
// response body, and it does not retain the token in the returned Identity.
func (r *PlatformResolver) Resolve(ctx context.Context, token string) (assistant.Identity, error) {
	if r == nil || r.client == nil || r.endpoint == "" {
		return assistant.Identity{}, fmt.Errorf("%w: platform identity resolver is not initialized", ErrUnavailable)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := validateBearerToken(token); err != nil {
		return assistant.Identity{}, err
	}

	requestCtx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, r.endpoint, nil)
	if err != nil {
		return assistant.Identity{}, fmt.Errorf("%w: platform request could not be constructed", ErrUnavailable)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")

	resp, err := r.client.Do(req)
	if err != nil {
		// The underlying *url.Error names only the fixed configured endpoint,
		// never the Authorization header; the body is not read here.
		return assistant.Identity{}, fmt.Errorf("%w: platform request failed: %w", ErrUnavailable, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		// Do not read or include the platform error body; it may carry details
		// or secrets unrelated to identity resolution.
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			return assistant.Identity{}, fmt.Errorf("%w: platform rejected bearer", ErrUnauthenticated)
		default:
			return assistant.Identity{}, fmt.Errorf("%w: platform returned http status %d", ErrUnavailable, resp.StatusCode)
		}
	}

	body, err := readLimitedBody(resp.Body, r.maxResponseBytes)
	if err != nil {
		if errors.Is(err, errResponseTooLarge) {
			return assistant.Identity{}, fmt.Errorf("%w: platform response exceeded body limit", ErrInvalidIdentity)
		}
		return assistant.Identity{}, fmt.Errorf("%w: platform response could not be read", ErrUnavailable)
	}
	return r.parseIdentity(body)
}

var errResponseTooLarge = errors.New("response body too large")

func readLimitedBody(reader io.Reader, limit int64) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, errResponseTooLarge
	}
	return body, nil
}

func validateBearerToken(token string) error {
	if token == "" {
		return fmt.Errorf("%w: bearer token is required", ErrUnauthenticated)
	}
	if len(token) > maxBearerTokenBytes {
		return fmt.Errorf("%w: bearer token is invalid", ErrUnauthenticated)
	}
	for _, char := range token {
		// Opaque session tokens are visible ASCII without whitespace/control
		// characters; rejecting the rest prevents header injection and
		// accidental cross-value encoding.
		if char < 0x21 || char > 0x7e {
			return fmt.Errorf("%w: bearer token is invalid", ErrUnauthenticated)
		}
	}
	return nil
}

func (r *PlatformResolver) parseIdentity(body []byte) (assistant.Identity, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var envelope map[string]json.RawMessage
	if err := decoder.Decode(&envelope); err != nil || envelope == nil {
		return assistant.Identity{}, fmt.Errorf("%w: platform response is not a json object", ErrInvalidIdentity)
	}
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); err != io.EOF {
		return assistant.Identity{}, fmt.Errorf("%w: platform response has trailing data", ErrInvalidIdentity)
	}

	codeRaw, ok := envelope["code"]
	if !ok {
		return assistant.Identity{}, fmt.Errorf("%w: platform response code is missing", ErrInvalidIdentity)
	}
	codeText, ok := decodeScalarText(codeRaw)
	if !ok {
		return assistant.Identity{}, fmt.Errorf("%w: platform response code is invalid", ErrInvalidIdentity)
	}
	switch codeText {
	case "0", "200":
	case "401", "403":
		return assistant.Identity{}, fmt.Errorf("%w: platform rejected bearer", ErrUnauthenticated)
	default:
		return assistant.Identity{}, fmt.Errorf("%w: platform response code was not accepted", ErrInvalidIdentity)
	}

	dataRaw, ok := envelope["data"]
	if !ok || isJSONNull(dataRaw) {
		return assistant.Identity{}, fmt.Errorf("%w: platform response has no user data", ErrInvalidIdentity)
	}
	var data map[string]json.RawMessage
	if err := json.Unmarshal(dataRaw, &data); err != nil || data == nil {
		return assistant.Identity{}, fmt.Errorf("%w: platform response data is not an object", ErrInvalidIdentity)
	}
	userRaw, ok := data["user"]
	if !ok || isJSONNull(userRaw) {
		return assistant.Identity{}, fmt.Errorf("%w: platform response has no user", ErrInvalidIdentity)
	}
	var user map[string]json.RawMessage
	if err := json.Unmarshal(userRaw, &user); err != nil || user == nil {
		return assistant.Identity{}, fmt.Errorf("%w: platform response user is not an object", ErrInvalidIdentity)
	}

	userIDRaw, ok := user["userId"]
	if !ok {
		return assistant.Identity{}, fmt.Errorf("%w: platform user id is missing", ErrInvalidIdentity)
	}
	userID, err := parsePositiveInt64JSON(userIDRaw)
	if err != nil {
		return assistant.Identity{}, err
	}

	statusRaw, ok := user["status"]
	if !ok {
		return assistant.Identity{}, fmt.Errorf("%w: platform user status is missing", ErrInvalidIdentity)
	}
	statusText, ok := decodeScalarText(statusRaw)
	if !ok {
		return assistant.Identity{}, fmt.Errorf("%w: platform user status is invalid", ErrInvalidIdentity)
	}
	switch strings.TrimSpace(statusText) {
	case "1", "1.0":
	case "0", "0.0":
		return assistant.Identity{}, fmt.Errorf("%w: platform account is disabled", ErrUnauthenticated)
	default:
		return assistant.Identity{}, fmt.Errorf("%w: platform user status is not enabled", ErrInvalidIdentity)
	}

	return assistant.Identity{
		Issuer:  r.issuer,
		Subject: strconv.FormatInt(userID, 10),
	}, nil
}

// decodeScalarText accepts only JSON strings and JSON numbers, preserving an
// exact number literal through json.Number instead of converting via float64.
func decodeScalarText(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", false
	}
	if trimmed[0] == '"' {
		var text string
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return "", false
		}
		return text, true
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.UseNumber()
	var number json.Number
	if err := decoder.Decode(&number); err != nil {
		return "", false
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		return "", false
	}
	return string(number), true
}

func parsePositiveInt64JSON(raw json.RawMessage) (int64, error) {
	text, ok := decodeScalarText(raw)
	if !ok || text == "" {
		return 0, fmt.Errorf("%w: platform user id is invalid", ErrInvalidIdentity)
	}
	for _, char := range text {
		if char < '0' || char > '9' {
			// Rejects negatives, decimals/scientific floats, and other signs.
			return 0, fmt.Errorf("%w: platform user id must be a positive integer", ErrInvalidIdentity)
		}
	}
	userID, err := strconv.ParseInt(text, 10, 64)
	if err != nil || userID <= 0 {
		return 0, fmt.Errorf("%w: platform user id must be a positive int64", ErrInvalidIdentity)
	}
	return userID, nil
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}
