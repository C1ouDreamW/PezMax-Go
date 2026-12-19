package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant/identity"
)

const (
	defaultListenAddr = "127.0.0.1:9045"
	enabledEnv        = "STUDY_SYNC_ENABLED"
	listenAddrEnv     = "STUDY_SYNC_LISTEN_ADDR"
	dataDirEnv        = "STUDY_SYNC_DATA_DIR"
	dlcDirEnv         = "STUDY_SYNC_DLC_DIR"
	platformURLEnv    = "STUDY_SYNC_PLATFORM_URL"
	allowInsecureEnv  = "STUDY_SYNC_ALLOW_INSECURE_HTTP"
)

var ErrConfigInvalid = errors.New("studysyncd configuration is invalid")

type Config struct {
	Enabled               bool
	ListenAddr            string
	DataDir               string
	DLCDir                string
	PlatformRoot          string
	PlatformAllowInsecure bool
}

// LoadConfig reads only STUDY_SYNC_* deployment variables. Disabled is the
// default and skips platform/data requirements so no storage or upstream is
// touched unless explicitly enabled.
func LoadConfig(lookup func(string) string) (Config, error) {
	if lookup == nil {
		lookup = os.Getenv
	}
	listenAddr, err := validateListenAddr(lookup(listenAddrEnv))
	if err != nil {
		return Config{}, err
	}
	dlcDir, err := validateDLCDir(lookup(dlcDirEnv))
	if err != nil {
		return Config{}, err
	}
	if lookup(enabledEnv) != "true" {
		return Config{Enabled: false, ListenAddr: listenAddr, DLCDir: dlcDir}, nil
	}
	dataDirRaw := strings.TrimSpace(lookup(dataDirEnv))
	if dataDirRaw == "" || isPlaceholder(dataDirRaw) || strings.ContainsAny(dataDirRaw, "\x00\r\n") {
		return Config{}, fmt.Errorf("%w: %s is required", ErrConfigInvalid, dataDirEnv)
	}
	if !filepath.IsAbs(dataDirRaw) {
		return Config{}, fmt.Errorf("%w: %s must be an absolute path", ErrConfigInvalid, dataDirEnv)
	}
	platformRaw := strings.TrimSpace(lookup(platformURLEnv))
	if platformRaw == "" || isPlaceholder(platformRaw) || strings.ContainsAny(platformRaw, "<>\x00\r\n") {
		return Config{}, fmt.Errorf("%w: %s is required", ErrConfigInvalid, platformURLEnv)
	}
	allowInsecure := lookup(allowInsecureEnv) == "true"
	if _, err := identity.NewPlatformResolver(identity.PlatformConfig{
		RootURL: platformRaw, AllowInsecureHTTP: allowInsecure,
	}); err != nil {
		// Never echo the configured URL or resolver diagnostics; the fixed
		// env name is enough for operators.
		return Config{}, fmt.Errorf("%w: %s is invalid", ErrConfigInvalid, platformURLEnv)
	}
	return Config{
		Enabled:               true,
		ListenAddr:            listenAddr,
		DataDir:               filepath.Clean(dataDirRaw),
		DLCDir:                dlcDir,
		PlatformRoot:          platformRaw,
		PlatformAllowInsecure: allowInsecure,
	}, nil
}

func validateDLCDir(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if !utf8.ValidString(raw) || isPlaceholder(raw) || strings.ContainsAny(raw, "<>") || !filepath.IsAbs(raw) {
		return "", fmt.Errorf("%w: %s is invalid", ErrConfigInvalid, dlcDirEnv)
	}
	for _, r := range raw {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", fmt.Errorf("%w: %s is invalid", ErrConfigInvalid, dlcDirEnv)
		}
	}
	return filepath.Clean(raw), nil
}

func validateListenAddr(raw string) (string, error) {
	addr := strings.TrimSpace(raw)
	if addr == "" {
		addr = defaultListenAddr
	}
	if strings.ContainsAny(addr, "\x00\r\n \t") {
		return "", fmt.Errorf("%w: %s is invalid", ErrConfigInvalid, listenAddrEnv)
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("%w: %s is invalid", ErrConfigInvalid, listenAddrEnv)
	}
	number, err := strconv.Atoi(port)
	if err != nil || number < 1 || number > 65535 {
		return "", fmt.Errorf("%w: %s port is invalid", ErrConfigInvalid, listenAddrEnv)
	}
	return addr, nil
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
