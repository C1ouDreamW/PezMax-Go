//go:build integration

// Package integration 跑真实 PostgreSQL/Redis 上的端到端链路。
//
// 运行方式（CI 或本地脚本会设置这些变量）：
//
//	PEZMAX_IT_BASE_URL=http://127.0.0.1:9033 \
//	PEZMAX_IT_USER=admin PEZMAX_IT_PASS=admin \
//	go test -tags=integration ./internal/integration/... -count=1 -v
package integration

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

type envelope struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func TestLoginThenFileTree(t *testing.T) {
	base := requireEnv(t, "PEZMAX_IT_BASE_URL")
	user := envOr("PEZMAX_IT_USER", "admin")
	pass := envOr("PEZMAX_IT_PASS", "admin")

	token := login(t, base, user, pass)
	if token == "" {
		t.Fatal("login returned an empty token")
	}

	body := request(t, http.MethodGet, base+"/datum/file/tree", "", token)
	var resp envelope
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode tree: %v; body=%s", err, truncate(body))
	}
	if resp.Code != 0 {
		t.Fatalf("tree code=%d message=%q body=%s", resp.Code, resp.Message, truncate(body))
	}
	if len(resp.Data) == 0 || string(resp.Data) == "null" {
		t.Fatalf("tree data is empty; body=%s", truncate(body))
	}

	var tree []any
	if err := json.Unmarshal(resp.Data, &tree); err != nil {
		t.Fatalf("tree data is not an array: %v; data=%s", err, truncate(resp.Data))
	}
	t.Logf("login ok, tree nodes=%d", len(tree))
}

func login(t *testing.T, base, user, pass string) string {
	t.Helper()
	payload, _ := json.Marshal(map[string]string{"username": user, "password": pass})
	body := request(t, http.MethodPost, base+"/api/auth/login", string(payload), "")
	var resp envelope
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode login: %v; body=%s", err, truncate(body))
	}
	if resp.Code != 0 {
		t.Fatalf("login code=%d message=%q body=%s", resp.Code, resp.Message, truncate(body))
	}
	var data struct {
		AccessToken string `json:"accessToken"`
		Token       string `json:"token"`
	}
	if err := json.Unmarshal(resp.Data, &data); err != nil {
		t.Fatalf("decode login data: %v; data=%s", err, truncate(resp.Data))
	}
	if data.AccessToken != "" {
		return data.AccessToken
	}
	return data.Token
}

func request(t *testing.T, method, url, body, token string) []byte {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = bytes.NewBufferString(body)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s %s: %v", method, url, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		t.Fatalf("%s %s: status=%d body=%s", method, url, resp.StatusCode, truncate(raw))
	}
	return raw
}

func requireEnv(t *testing.T, key string) string {
	t.Helper()
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		t.Fatalf("%s is required; run scripts/it.sh or the CI integration job", key)
	}
	return strings.TrimRight(value, "/")
}

func envOr(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func truncate(raw []byte) string {
	const limit = 512
	if len(raw) <= limit {
		return string(raw)
	}
	return fmt.Sprintf("%s...(%d bytes)", raw[:limit], len(raw))
}
