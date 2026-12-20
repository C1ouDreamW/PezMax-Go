package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/term"
)

type captchaPayload struct {
	CaptchaEnabled bool   `json:"captchaEnabled"`
	UUID           string `json:"uuid"`
	Img            string `json:"img"`
}

type loginPayload struct {
	Token     string `json:"token"`
	ExpiresAt int64  `json:"expiresAt"`
}

type userInfo struct {
	UserID   flexInt64 `json:"userId"`
	UserName string    `json:"userName"`
}

func (c *apiClient) fetchCaptcha(ctx context.Context) (captchaPayload, error) {
	raw, _, err := c.request(ctx, "GET", "datum/user/captchaImage", nil, nil, false)
	if err != nil {
		return captchaPayload{}, err
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(raw, &envelope) != nil {
		return captchaPayload{}, errf("UPSTREAM_INVALID", "PeZmax 验证码响应格式不正确。")
	}
	data, err := marshalData(envelope.Data)
	if err != nil {
		return captchaPayload{}, err
	}
	var payload captchaPayload
	if json.Unmarshal(data, &payload) != nil {
		return captchaPayload{}, errf("UPSTREAM_INVALID", "PeZmax 验证码字段格式不正确。")
	}
	return payload, nil
}

func (c *apiClient) login(ctx context.Context, username, password, code, uuid string) (loginPayload, error) {
	raw, _, err := c.request(ctx, "POST", "datum/user/login", nil, map[string]string{
		"username": username,
		"password": password,
		"code":     code,
		"uuid":     uuid,
	}, false)
	if err != nil {
		return loginPayload{}, err
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(raw, &envelope) != nil {
		return loginPayload{}, errf("UPSTREAM_INVALID", "PeZmax 登录响应格式不正确。")
	}
	data, err := marshalData(envelope.Data)
	if err != nil {
		return loginPayload{}, err
	}
	var payload loginPayload
	if json.Unmarshal(data, &payload) != nil || strings.TrimSpace(payload.Token) == "" {
		return loginPayload{}, errf("UPSTREAM_INVALID", "PeZmax 登录响应缺少会话令牌。")
	}
	return payload, nil
}

func (c *apiClient) getInfo(ctx context.Context) (userInfo, error) {
	raw, _, err := c.request(ctx, "GET", "datum/user/getInfo", nil, nil, true)
	if err != nil {
		return userInfo{}, err
	}
	var envelope struct {
		Data struct {
			User userInfo `json:"user"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope.Data.User.UserID <= 0 || strings.TrimSpace(envelope.Data.User.UserName) == "" {
		return userInfo{}, errf("UPSTREAM_INVALID", "PeZmax 用户信息响应格式不正确。")
	}
	return envelope.Data.User, nil
}

func promptLine(reader *bufio.Reader, w io.Writer, prompt string) (string, error) {
	fmt.Fprint(w, prompt)
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", errf("IO_ERROR", "无法读取终端输入。")
	}
	return strings.TrimSpace(strings.TrimRight(line, "\r\n")), nil
}

func promptSecret(stdin io.Reader, reader *bufio.Reader, w io.Writer, prompt string) (string, error) {
	if file, ok := stdin.(*os.File); ok && term.IsTerminal(int(file.Fd())) {
		fmt.Fprint(w, prompt)
		value, err := term.ReadPassword(int(file.Fd()))
		fmt.Fprintln(w)
		if err != nil {
			return "", errf("IO_ERROR", "无法读取终端输入。")
		}
		return string(value), nil
	}
	return promptLine(reader, w, prompt+"（输入将可见）: ")
}

func saveCaptchaImage(img string) (string, error) {
	img = strings.TrimSpace(img)
	if comma := strings.Index(img, ","); strings.HasPrefix(img, "data:") && comma > 0 {
		img = img[comma+1:]
	}
	data, err := base64.StdEncoding.DecodeString(img)
	if err != nil || len(data) == 0 {
		return "", errf("UPSTREAM_INVALID", "PeZmax 验证码图片无法解析。")
	}
	if len(data) > 4<<20 {
		return "", errf("UPSTREAM_INVALID", "PeZmax 验证码图片过大。")
	}
	file, err := os.CreateTemp("", "pezmax-captcha-*.jpg")
	if err != nil {
		return "", errf("IO_ERROR", "无法保存验证码图片。")
	}
	name := file.Name()
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		_ = os.Remove(name)
		return "", errf("IO_ERROR", "无法保存验证码图片。")
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		_ = os.Remove(name)
		return "", errf("IO_ERROR", "无法保存验证码图片。")
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(name)
		return "", errf("IO_ERROR", "无法保存验证码图片。")
	}
	return name, nil
}

type authStatusResult struct {
	OK            bool      `json:"ok"`
	Authenticated bool      `json:"authenticated"`
	BaseURL       string    `json:"baseUrl,omitempty"`
	Reason        string    `json:"reason,omitempty"`
	User          *userInfo `json:"user,omitempty"`
	ExpiresAt     int64     `json:"expiresAt,omitempty"`
	TokenSource   string    `json:"tokenSource,omitempty"`
	ConfigPath    string    `json:"configPath,omitempty"`
}

func (a *cliRunner) cmdAuth(g globalOptions, args []string) error {
	if len(args) == 0 {
		return errf("INVALID_ARGUMENT", "用法: pezmax auth <login|status|logout> [选项]")
	}
	switch args[0] {
	case "login":
		return a.cmdAuthLogin(g, args[1:])
	case "status":
		return a.cmdAuthStatus(g, args[1:])
	case "logout":
		return a.cmdAuthLogout(g, args[1:])
	case "--help", "help":
		fmt.Fprintln(a.stdout, "用法: pezmax auth <login|status|logout> [选项]")
		return nil
	default:
		return errf("INVALID_ARGUMENT", "用法: pezmax auth <login|status|logout> [选项]")
	}
}

func (a *cliRunner) cmdAuthLogin(g globalOptions, args []string) error {
	fs := flag.NewFlagSet("auth login", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	addCommonFlags(fs, &g)
	usernameFlag := fs.String("username", "", "平台用户名（省略则交互输入）")
	if err := parseInterspersed(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(a.stdout, "用法: pezmax auth login [--base-url URL] [--username NAME]")
			return nil
		}
		return usageError(err)
	}
	if fs.NArg() != 0 {
		return errf("INVALID_ARGUMENT", "用法: pezmax auth login [--base-url URL] [--username NAME]")
	}
	s, err := loadSettings(g)
	if err != nil {
		return err
	}
	if s.BaseURL == "" {
		return errf("CONFIG_ERROR", "首次登录需要提供服务地址，例如 `pezmax auth login --base-url https://your-pezmax.example`。")
	}
	client, err := newAPIClient(s.BaseURL, "")
	if err != nil {
		return err
	}
	reader := bufio.NewReader(a.stdin)
	capCtx, capCancel := commandContext(25 * time.Second)
	captcha, err := client.fetchCaptcha(capCtx)
	capCancel()
	if err != nil {
		return err
	}
	tempPath := ""
	if captcha.CaptchaEnabled {
		tempPath, err = saveCaptchaImage(captcha.Img)
		if err != nil {
			return err
		}
		defer os.Remove(tempPath)
		fmt.Fprintf(a.stderr, "验证码图片已保存到：%s\n请打开图片查看验证码，然后回到此终端继续。\n", tempPath)
	}
	username := strings.TrimSpace(*usernameFlag)
	if username == "" {
		username, err = promptLine(reader, a.stderr, "PeZMax 用户名: ")
		if err != nil {
			return err
		}
	}
	if username == "" {
		return errf("INVALID_ARGUMENT", "用户名不能为空。")
	}
	password, err := promptSecret(a.stdin, reader, a.stderr, "PeZMax 密码: ")
	if err != nil {
		return err
	}
	if password == "" {
		return errf("INVALID_ARGUMENT", "密码不能为空。")
	}
	code := ""
	if captcha.CaptchaEnabled {
		code, err = promptLine(reader, a.stderr, "验证码: ")
		if err != nil {
			return err
		}
		if code == "" {
			return errf("INVALID_ARGUMENT", "验证码不能为空。")
		}
	}
	loginCtx, loginCancel := commandContext(25 * time.Second)
	payload, err := client.login(loginCtx, username, password, code, captcha.UUID)
	loginCancel()
	if err != nil {
		return err
	}
	path, err := resolveConfigPath(g)
	if err != nil {
		return err
	}
	cfg := fileConfig{BaseURL: s.BaseURL, Token: payload.Token, ExpiresAt: payload.ExpiresAt}
	if err := saveFileConfig(path, cfg); err != nil {
		return err
	}
	return writeJSON(a.stdout, struct {
		OK         bool   `json:"ok"`
		LoggedIn   bool   `json:"loggedIn"`
		BaseURL    string `json:"baseUrl"`
		Username   string `json:"username"`
		ExpiresAt  int64  `json:"expiresAt,omitempty"`
		ConfigPath string `json:"configPath"`
	}{OK: true, LoggedIn: true, BaseURL: s.BaseURL, Username: username, ExpiresAt: payload.ExpiresAt, ConfigPath: path})
}

func (a *cliRunner) cmdAuthStatus(g globalOptions, args []string) error {
	fs := flag.NewFlagSet("auth status", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	addCommonFlags(fs, &g)
	if err := parseInterspersed(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(a.stdout, "用法: pezmax auth status")
			return nil
		}
		return usageError(err)
	}
	if fs.NArg() != 0 {
		return errf("INVALID_ARGUMENT", "用法: pezmax auth status")
	}
	s, err := loadSettings(g)
	if err != nil {
		return err
	}
	result := authStatusResult{OK: true, Authenticated: false, BaseURL: s.BaseURL, TokenSource: s.TokenSource, ConfigPath: s.ConfigPath}
	if s.TokenSource == "config" {
		result.ExpiresAt = s.File.ExpiresAt
	}
	if s.BaseURL == "" || s.Token == "" {
		result.Reason = "NOT_LOGGED_IN"
		return writeJSON(a.stdout, result)
	}
	client, err := newAPIClient(s.BaseURL, s.Token)
	if err != nil {
		return err
	}
	ctx, cancel := commandContext(20 * time.Second)
	defer cancel()
	user, err := client.getInfo(ctx)
	if err != nil {
		var cliErr *cliError
		if errors.As(err, &cliErr) && cliErr.Code == "AUTH_EXPIRED" {
			result.Reason = "AUTH_EXPIRED"
			return writeJSON(a.stdout, result)
		}
		return err
	}
	result.Authenticated = true
	result.User = &user
	return writeJSON(a.stdout, result)
}

func (a *cliRunner) cmdAuthLogout(g globalOptions, args []string) error {
	fs := flag.NewFlagSet("auth logout", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	addCommonFlags(fs, &g)
	if err := parseInterspersed(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(a.stdout, "用法: pezmax auth logout")
			return nil
		}
		return usageError(err)
	}
	if fs.NArg() != 0 {
		return errf("INVALID_ARGUMENT", "用法: pezmax auth logout")
	}
	s, err := loadSettings(g)
	if err != nil {
		return err
	}
	if s.BaseURL != "" && s.Token != "" {
		client, clientErr := newAPIClient(s.BaseURL, s.Token)
		if clientErr == nil {
			ctx, cancel := commandContext(15 * time.Second)
			_, _, _ = client.request(ctx, "POST", "datum/user/logout", nil, nil, true)
			cancel()
		}
	}
	path, err := resolveConfigPath(g)
	if err != nil {
		return err
	}
	cfg, err := readFileConfig(path)
	if err != nil {
		return err
	}
	hadConfigToken := cfg.Token != ""
	cfg.Token = ""
	cfg.ExpiresAt = 0
	if err := saveFileConfig(path, cfg); err != nil {
		return err
	}
	return writeJSON(a.stdout, struct {
		OK                 bool   `json:"ok"`
		LoggedOut          bool   `json:"loggedOut"`
		ClearedConfigToken bool   `json:"clearedConfigToken"`
		EnvTokenStillSet   bool   `json:"envTokenStillSet"`
		ConfigPath         string `json:"configPath"`
	}{OK: true, LoggedOut: true, ClearedConfigToken: hadConfigToken, EnvTokenStillSet: strings.TrimSpace(os.Getenv(envToken)) != "", ConfigPath: path})
}
