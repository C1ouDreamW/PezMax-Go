package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	Version              = "0.1.0"
	maxAPIResponseBytes  = 8 << 20
	maxErrorResponseBody = 1 << 20
)

type apiClient struct {
	base  *url.URL
	token string
	http  *http.Client
}

func newHTTPClient() *http.Client {
	return &http.Client{
		// A redirect is not needed by the fixed catalogue API. Refusing it keeps
		// a configured base URL from unexpectedly becoming a redirector that
		// carries the bearer elsewhere.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func newAPIClient(baseURL, token string) (*apiClient, error) {
	base, err := url.Parse(baseURL)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return nil, errf("CONFIG_ERROR", "PezMax 服务地址无效。")
	}
	return &apiClient{base: base, token: token, http: newHTTPClient()}, nil
}

func (c *apiClient) endpoint(path string, query url.Values) string {
	u := *c.base
	u.Path = strings.TrimRight(u.Path, "/") + "/" + strings.TrimLeft(path, "/")
	u.RawPath = ""
	u.RawQuery = query.Encode()
	return u.String()
}

func boundedMessage(raw []byte) string {
	var value struct {
		Message string `json:"message"`
		Msg     string `json:"msg"`
	}
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	message := strings.TrimSpace(value.Message)
	if message == "" {
		message = strings.TrimSpace(value.Msg)
	}
	message = strings.Join(strings.Fields(message), " ")
	if message == "" {
		return ""
	}
	runes := []rune(message)
	if len(runes) > 200 {
		message = string(runes[:200]) + "…"
	}
	return message
}

// request performs a fixed API call. The caller chooses only a fixed path and
// validated query fields; the token, if any, goes in the Authorization header
// and is never included in output or error text.
func (c *apiClient) request(ctx context.Context, method, path string, query url.Values, body any, withAuth bool) ([]byte, int, error) {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, 0, errf("INVALID_ARGUMENT", "无法编码请求内容。")
		}
		reader = bytes.NewReader(encoded)
	}
	target := c.endpoint(path, query)
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return nil, 0, errf("INVALID_ARGUMENT", "无法创建请求。")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "pezmax/"+Version)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if withAuth && c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, 0, errf("NETWORK_ERROR", "请求超时或已取消，请稍后重试。")
		}
		return nil, 0, errf("NETWORK_ERROR", "无法连接 PezMax 服务，请检查服务地址与网络后重试。")
	}
	defer resp.Body.Close()
	limit := int64(maxAPIResponseBytes)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		limit = maxErrorResponseBody
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, resp.StatusCode, errf("NETWORK_ERROR", "读取 PezMax 响应失败，请稍后重试。")
	}
	if int64(len(raw)) > limit {
		return nil, resp.StatusCode, errf("UPSTREAM_INVALID", "PezMax 响应过大，已拒绝读取。")
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		message := boundedMessage(raw)
		if message == "" {
			message = "PeZMax 登录已失效，请重新运行 `pezmax auth login`。"
		}
		return nil, resp.StatusCode, errf("AUTH_EXPIRED", message)
	}
	if resp.StatusCode == http.StatusNotFound {
		message := boundedMessage(raw)
		if message == "" {
			message = "未找到该资源。"
		}
		return nil, resp.StatusCode, errf("NOT_FOUND", message)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		message := boundedMessage(raw)
		if message == "" {
			message = fmt.Sprintf("PeZMax 服务返回了 HTTP %d。", resp.StatusCode)
		}
		return nil, resp.StatusCode, errf("UPSTREAM_ERROR", message)
	}
	var envelope struct {
		Code    *int            `json:"code"`
		Message string          `json:"message"`
		Msg     string          `json:"msg"`
		Data    json.RawMessage `json:"data"`
		Rows    json.RawMessage `json:"rows"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, resp.StatusCode, errf("UPSTREAM_INVALID", "PezMax 返回了无法解析的响应。")
	}
	if envelope.Code == nil {
		return nil, resp.StatusCode, errf("UPSTREAM_INVALID", "PezMax 响应格式不正确。")
	}
	if *envelope.Code != 0 && *envelope.Code != 200 {
		message := boundedMessage(raw)
		if message == "" {
			message = "PezMax 请求未成功，请稍后重试。"
		}
		return nil, resp.StatusCode, errf("UPSTREAM_ERROR", message)
	}
	return raw, resp.StatusCode, nil
}

func marshalData(raw json.RawMessage) (json.RawMessage, error) {
	if len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, errf("UPSTREAM_INVALID", "PeZmax 响应缺少 data 字段。")
	}
	return raw, nil
}

type flexInt64 int64

func (f *flexInt64) UnmarshalJSON(data []byte) error {
	text := strings.TrimSpace(string(data))
	if text == "" || text == "null" {
		*f = 0
		return nil
	}
	if len(text) >= 2 && text[0] == '"' && text[len(text)-1] == '"' {
		text = text[1 : len(text)-1]
	}
	if text == "" {
		*f = 0
		return nil
	}
	value, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return errors.New("invalid integer")
	}
	*f = flexInt64(value)
	return nil
}

func clipRunes(value string, max int) string {
	value = strings.TrimSpace(value)
	if utf8.RuneCountInString(value) <= max {
		return value
	}
	runes := []rune(value)
	return string(runes[:max]) + "…"
}
