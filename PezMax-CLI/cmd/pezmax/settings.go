package main

import (
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const (
	envBaseURL = "PEZMAX_BASE_URL"
	envToken   = "PEZMAX_TOKEN"
	envConfig  = "PEZMAX_CONFIG"
)

// fileConfig is the tiny on-disk CLI state. It intentionally contains only the
// PezMax origin and the opaque login session; model/provider credentials never
// belong here.
type fileConfig struct {
	BaseURL   string `json:"baseUrl,omitempty"`
	Token     string `json:"token,omitempty"`
	ExpiresAt int64  `json:"expiresAt,omitempty"` // Unix milliseconds, 0 when unknown.
}

type settings struct {
	BaseURL string
	Token   string
	// TokenSource is "env", "config", or "". It is only used for auth messages.
	TokenSource string
	ConfigPath  string
	File        fileConfig
}

type globalOptions struct {
	baseURL string
	config  string
}

func defaultConfigPath() (string, error) {
	if value := strings.TrimSpace(os.Getenv(envConfig)); value != "" {
		return filepath.Abs(value)
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", errf("CONFIG_ERROR", "无法确定本机配置目录；请设置 PEZMAX_CONFIG 后重试。")
	}
	return filepath.Join(dir, "pezmax", "config.json"), nil
}

func resolveConfigPath(g globalOptions) (string, error) {
	if strings.TrimSpace(g.config) != "" {
		return filepath.Abs(g.config)
	}
	return defaultConfigPath()
}

func readFileConfig(path string) (fileConfig, error) {
	var cfg fileConfig
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, errf("CONFIG_ERROR", "无法读取 PezMax 登录配置。")
	}
	if len(data) > 64*1024 {
		return cfg, errf("CONFIG_ERROR", "PezMax 登录配置过大，已拒绝读取。")
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, errf("CONFIG_ERROR", "PezMax 登录配置格式无效，请重新登录。")
	}
	return cfg, nil
}

// normalizeBaseURL accepts only an http(s) origin (with an optional path
// prefix), never credentials, a query, or a fragment. The API paths are fixed
// by the CLI, so an arbitrary URL can never become a fetch primitive.
func normalizeBaseURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errf("CONFIG_ERROR", "尚未配置 PezMax 服务地址。请运行 `pezmax auth login --base-url <地址>`，或设置 PEZMAX_BASE_URL。")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", errf("CONFIG_ERROR", "PezMax 服务地址不是有效的 URL。")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errf("CONFIG_ERROR", "PezMax 服务地址必须使用 http 或 https。")
	}
	if u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errf("CONFIG_ERROR", "PezMax 服务地址只能包含协议、主机和可选路径，不能带账号、查询串或片段。")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u.String(), nil
}

func loadSettings(g globalOptions) (settings, error) {
	path, err := resolveConfigPath(g)
	if err != nil {
		return settings{}, err
	}
	cfg, err := readFileConfig(path)
	if err != nil {
		return settings{}, err
	}
	s := settings{ConfigPath: path, File: cfg}
	base := ""
	if value := strings.TrimSpace(g.baseURL); value != "" {
		base = value
	} else if value := strings.TrimSpace(os.Getenv(envBaseURL)); value != "" {
		base = value
	} else {
		base = cfg.BaseURL
	}
	if strings.TrimSpace(base) != "" {
		normalized, err := normalizeBaseURL(base)
		if err != nil {
			return settings{}, err
		}
		s.BaseURL = normalized
	}
	if token := strings.TrimSpace(os.Getenv(envToken)); token != "" {
		s.Token = token
		s.TokenSource = "env"
	} else if strings.TrimSpace(cfg.Token) != "" {
		s.Token = strings.TrimSpace(cfg.Token)
		s.TokenSource = "config"
	}
	return s, nil
}

func saveFileConfig(path string, cfg fileConfig) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return errf("CONFIG_ERROR", "无法创建 PezMax 配置目录。")
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return errf("CONFIG_ERROR", "无法编码 PezMax 登录配置。")
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.tmp")
	if err != nil {
		return errf("CONFIG_ERROR", "无法写入 PezMax 登录配置。")
	}
	name := tmp.Name()
	defer os.Remove(name)
	_ = tmp.Chmod(0o600)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return errf("CONFIG_ERROR", "无法写入 PezMax 登录配置。")
	}
	if err := tmp.Close(); err != nil {
		return errf("CONFIG_ERROR", "无法写入 PezMax 登录配置。")
	}
	if err := os.Rename(name, path); err != nil {
		return errf("CONFIG_ERROR", "无法保存 PezMax 登录配置。")
	}
	_ = os.Chmod(path, 0o600)
	return nil
}
