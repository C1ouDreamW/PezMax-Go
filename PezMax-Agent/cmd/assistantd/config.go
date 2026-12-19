package main

import (
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant"
	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant/identity"
	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant/transport"
	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistantdsh"
)

const (
	defaultListenAddr = "0.0.0.0:9034"
	aliasMasterKeyEnv = "ASSISTANT_MODEL_MASTER_KEY"
	allowLoopbackEnv  = "ASSISTANT_ALLOW_LOOPBACK"
	allowInsecureEnv  = "ASSISTANT_ALLOW_INSECURE_HTTP"
	dshVersionEnv     = "ASSISTANT_DSH_VERSION"
)

var ErrConfigInvalid = errors.New("assistantd configuration is invalid")

// Config is deployment-owned. Secrets are intentionally not retained in a
// printable form by main; only transport.PostgresConfig needs the DB password
// when opening the private connection, and master key material stays in the
// process environment consumed by assistant/model_crypto.go.
type Config struct {
	Enabled                   bool
	ListenAddr                string
	PlatformRoot              string
	PlatformAllowInsecureHTTP bool
	DB                        transport.PostgresConfig
	DSHHome                   string
	BundleDir                 string
	DSHPackage                string
	NodePath                  string
	DSHVersion                string
}

// LoadConfig reads ASSISTANT_* environment variables through an injectable
// lookup. Only the exact lower-case value "true" enables the service; when OFF
// it skips every secret, database, platform and runtime-path requirement so no
// DB/worker/model resources are opened by default.
func LoadConfig(lookup func(string) string) (Config, error) {
	if lookup == nil {
		lookup = os.Getenv
	}
	listenAddr, err := validateListenAddr(lookup("ASSISTANT_LISTEN_ADDR"))
	if err != nil {
		return Config{}, err
	}
	if lookup("ASSISTANT_ENABLED") != "true" {
		return Config{Enabled: false, ListenAddr: listenAddr}, nil
	}

	platformRoot, allowInsecure, err := loadPlatformConfig(lookup)
	if err != nil {
		return Config{}, err
	}
	dbConfig, err := loadDBConfig(lookup)
	if err != nil {
		return Config{}, err
	}
	if _, _, err := resolveMasterKeyBridge(lookup); err != nil {
		return Config{}, err
	}
	home, err := requiredPrivatePath(lookup, "ASSISTANT_DSH_HOME")
	if err != nil {
		return Config{}, err
	}
	if isUserDshProfilePath(home) {
		return Config{}, fmt.Errorf("%w: ASSISTANT_DSH_HOME must not point at an existing user DSH profile", ErrConfigInvalid)
	}
	bundleDir, err := requiredPrivatePath(lookup, "ASSISTANT_BUNDLE_DIR")
	if err != nil {
		return Config{}, err
	}
	dshPackage, err := requiredPrivatePath(lookup, "ASSISTANT_DSH_PACKAGE")
	if err != nil {
		return Config{}, err
	}
	nodePath, err := requiredPrivatePath(lookup, "ASSISTANT_NODE_BIN")
	if err != nil {
		return Config{}, err
	}
	version := strings.TrimSpace(lookup(dshVersionEnv))
	if version == "" {
		version = assistantdsh.PinnedDSHVersion
	}
	if version != assistantdsh.PinnedDSHVersion {
		return Config{}, fmt.Errorf("%w: ASSISTANT_DSH_VERSION must equal the pinned DSH version", ErrConfigInvalid)
	}
	return Config{
		Enabled: true, ListenAddr: listenAddr, PlatformRoot: platformRoot,
		PlatformAllowInsecureHTTP: allowInsecure, DB: dbConfig,
		DSHHome: home, BundleDir: bundleDir, DSHPackage: dshPackage,
		NodePath: nodePath, DSHVersion: version,
	}, nil
}

func loadPlatformConfig(lookup func(string) string) (string, bool, error) {
	raw := strings.TrimSpace(lookup("ASSISTANT_PLATFORM_BASE_URL"))
	if raw == "" || isPlaceholder(raw) || strings.ContainsAny(raw, "<>\x00\r\n") {
		return "", false, fmt.Errorf("%w: ASSISTANT_PLATFORM_BASE_URL is required", ErrConfigInvalid)
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || parsed.User != nil ||
		parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", false, fmt.Errorf("%w: ASSISTANT_PLATFORM_BASE_URL is invalid", ErrConfigInvalid)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "https" && scheme != "http" {
		return "", false, fmt.Errorf("%w: ASSISTANT_PLATFORM_BASE_URL scheme is not supported", ErrConfigInvalid)
	}
	allowLoopback := lookup(allowLoopbackEnv) == "true"
	allowInsecureOptIn := lookup(allowInsecureEnv) == "true"
	allowInsecure := allowInsecureOptIn
	if scheme == "http" && !allowInsecureOptIn {
		// HTTP is accepted only for an explicit loopback opt-in or an explicit
		// internal/experimental opt-in. Plain HTTP to arbitrary hosts fails.
		if !allowLoopback || !isLoopbackHost(parsed.Hostname()) {
			return "", false, fmt.Errorf("%w: plain HTTP platform URL requires explicit opt-in", ErrConfigInvalid)
		}
		allowInsecure = true
	}
	if _, err := identity.NewPlatformResolver(identity.PlatformConfig{
		RootURL: raw, AllowInsecureHTTP: allowInsecure,
	}); err != nil {
		return "", false, fmt.Errorf("%w: ASSISTANT_PLATFORM_BASE_URL is invalid", ErrConfigInvalid)
	}
	canonical := canonicalPlatformRoot(parsed)
	if canonical == "" {
		return "", false, fmt.Errorf("%w: ASSISTANT_PLATFORM_BASE_URL is invalid", ErrConfigInvalid)
	}
	return canonical, allowInsecure, nil
}

func canonicalPlatformRoot(parsed *url.URL) string {
	scheme := strings.ToLower(parsed.Scheme)
	host := strings.ToLower(parsed.Host)
	if scheme == "" || host == "" {
		return ""
	}
	segments := make([]string, 0, 4)
	for _, segment := range strings.Split(parsed.Path, "/") {
		if segment != "" {
			segments = append(segments, segment)
		}
	}
	path := ""
	if len(segments) > 0 {
		path = "/" + strings.Join(segments, "/")
	}
	return scheme + "://" + host + path
}

func isLoopbackHost(host string) bool {
	normalized := strings.ToLower(strings.TrimSuffix(host, "."))
	if normalized == "localhost" || strings.HasSuffix(normalized, ".localhost") {
		return true
	}
	ip := net.ParseIP(normalized)
	return ip != nil && ip.IsLoopback()
}

func loadDBConfig(lookup func(string) string) (transport.PostgresConfig, error) {
	host := strings.TrimSpace(lookup("ASSISTANT_DB_HOST"))
	port := strings.TrimSpace(lookup("ASSISTANT_DB_PORT"))
	name := strings.TrimSpace(lookup("ASSISTANT_DB_NAME"))
	user := strings.TrimSpace(lookup("ASSISTANT_DB_USER"))
	passwordRaw := lookup("ASSISTANT_DB_PASSWORD")
	sslmode := strings.ToLower(strings.TrimSpace(lookup("ASSISTANT_DB_SSLMODE")))
	if sslmode == "" {
		sslmode = "disable"
	}
	for field, value := range map[string]string{
		"ASSISTANT_DB_HOST": host, "ASSISTANT_DB_PORT": port,
		"ASSISTANT_DB_NAME": name, "ASSISTANT_DB_USER": user,
	} {
		if value == "" || isPlaceholder(value) || strings.ContainsAny(value, "\x00\r\n") || len(value) > 255 {
			return transport.PostgresConfig{}, fmt.Errorf("%w: %s is required or invalid", ErrConfigInvalid, field)
		}
	}
	portNumber, err := strconv.Atoi(port)
	if err != nil || portNumber < 1 || portNumber > 65535 {
		return transport.PostgresConfig{}, fmt.Errorf("%w: ASSISTANT_DB_PORT is invalid", ErrConfigInvalid)
	}
	password := strings.TrimSpace(passwordRaw)
	if password == "" || isPlaceholder(password) || strings.ContainsAny(password, "\x00\r\n") {
		return transport.PostgresConfig{}, fmt.Errorf("%w: ASSISTANT_DB_PASSWORD is required", ErrConfigInvalid)
	}
	switch sslmode {
	case "disable", "allow", "prefer", "require", "verify-ca", "verify-full":
	default:
		return transport.PostgresConfig{}, fmt.Errorf("%w: ASSISTANT_DB_SSLMODE is not supported", ErrConfigInvalid)
	}
	return transport.PostgresConfig{
		Host: host, Port: port, Name: name, User: user, Password: password, SSLMode: sslmode,
	}, nil
}

func validateListenAddr(raw string) (string, error) {
	addr := strings.TrimSpace(raw)
	if addr == "" {
		addr = defaultListenAddr
	}
	if strings.ContainsAny(addr, "\x00\r\n") {
		return "", fmt.Errorf("%w: ASSISTANT_LISTEN_ADDR is invalid", ErrConfigInvalid)
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("%w: ASSISTANT_LISTEN_ADDR is invalid", ErrConfigInvalid)
	}
	number, err := strconv.Atoi(port)
	if err != nil || number < 1 || number > 65535 {
		return "", fmt.Errorf("%w: ASSISTANT_LISTEN_ADDR port is invalid", ErrConfigInvalid)
	}
	return addr, nil
}

func requiredPrivatePath(lookup func(string) string, envName string) (string, error) {
	value := strings.TrimSpace(lookup(envName))
	if value == "" || isPlaceholder(value) || strings.ContainsAny(value, "\x00\r\n") {
		return "", fmt.Errorf("%w: %s is required", ErrConfigInvalid, envName)
	}
	if !filepath.IsAbs(value) {
		return "", fmt.Errorf("%w: %s must be an absolute path", ErrConfigInvalid, envName)
	}
	return filepath.Clean(value), nil
}

func isUserDshProfilePath(path string) bool {
	path = filepath.Clean(path)
	if strings.EqualFold(filepath.Base(path), ".dsh") || strings.EqualFold(filepath.Base(path), "auth.json") {
		return true
	}
	userHome, err := os.UserHomeDir()
	if err != nil || userHome == "" {
		return false
	}
	userDsh := strings.ToLower(filepath.Clean(filepath.Join(userHome, ".dsh")))
	candidate := strings.ToLower(path)
	return candidate == userDsh || strings.HasPrefix(candidate, userDsh+string(os.PathSeparator))
}

// resolveMasterKeyBridge reconciles the deployment alias
// ASSISTANT_MODEL_MASTER_KEY with model_crypto.go's canonical/legacy root env.
// Existing root values are respected; alias-only deployments return inject=true
// so the caller can copy the value into canonical only. Conflicts fail closed
// and errors never include either value.
func resolveMasterKeyBridge(lookup func(string) string) (string, bool, error) {
	if lookup == nil {
		lookup = os.Getenv
	}
	canonical := strings.TrimSpace(lookup(assistant.MasterKeyEnv))
	legacy := strings.TrimSpace(lookup(assistant.LegacyMasterKeyEnv))
	alias := strings.TrimSpace(lookup(aliasMasterKeyEnv))
	if canonical != "" && legacy != "" && canonical != legacy {
		return "", false, fmt.Errorf("%w: conflicting canonical and legacy master key environment variables", ErrConfigInvalid)
	}
	root := canonical
	if root == "" {
		root = legacy
	}
	if root != "" {
		if alias != "" && alias != root {
			return "", false, fmt.Errorf("%w: ASSISTANT_MODEL_MASTER_KEY conflicts with existing master key environment", ErrConfigInvalid)
		}
		if err := validateMasterKeyValue(root); err != nil {
			return "", false, err
		}
		return root, false, nil
	}
	if alias == "" {
		return "", false, fmt.Errorf("%w: model master key is not configured", ErrConfigInvalid)
	}
	if err := validateMasterKeyValue(alias); err != nil {
		return "", false, err
	}
	return alias, true, nil
}

func validateMasterKeyValue(value string) error {
	if isPlaceholder(value) || len(value) != assistant.MasterKeyHexLength {
		return fmt.Errorf("%w: model master key must be 64 hexadecimal characters", ErrConfigInvalid)
	}
	decoded, err := hex.DecodeString(value)
	if err != nil || len(decoded) != 32 {
		return fmt.Errorf("%w: model master key must be 64 hexadecimal characters", ErrConfigInvalid)
	}
	return nil
}

// applyMasterKeyBridge copies an alias-only deployment key into the canonical
// env name consumed by model_crypto.go. It never writes the legacy name, never
// overwrites root values, and never logs or returns key material.
func applyMasterKeyBridge(lookup func(string) string, setenv func(string, string) error) error {
	value, inject, err := resolveMasterKeyBridge(lookup)
	if err != nil {
		return err
	}
	if !inject {
		return nil
	}
	if setenv == nil {
		return fmt.Errorf("%w: cannot set model master key environment", ErrConfigInvalid)
	}
	if err := setenv(assistant.MasterKeyEnv, value); err != nil {
		return fmt.Errorf("%w: cannot set model master key environment", ErrConfigInvalid)
	}
	return nil
}

func isPlaceholder(value string) bool {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return true
	}
	if strings.HasPrefix(trimmed, "<") && strings.HasSuffix(trimmed, ">") {
		return true
	}
	lower := strings.ToLower(trimmed)
	for _, marker := range []string{"placeholder", "change-me", "changeme", "replace-me", "never-commit"} {
		if strings.HasPrefix(lower, marker) {
			return true
		}
	}
	return false
}
