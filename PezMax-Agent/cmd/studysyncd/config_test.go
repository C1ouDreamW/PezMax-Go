package main

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func lookupFrom(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestConfigDisabledByDefault(t *testing.T) {
	cfg, err := LoadConfig(lookupFrom(map[string]string{}))
	if err != nil {
		t.Fatalf("LoadConfig default: %v", err)
	}
	if cfg.Enabled || cfg.ListenAddr != defaultListenAddr {
		t.Fatalf("default config unexpected: %+v", cfg)
	}
	// Only exact "true" enables the service.
	for _, value := range []string{"", "false", "TRUE", "1", "yes"} {
		cfg, err := LoadConfig(lookupFrom(map[string]string{
			enabledEnv: value,
			dataDirEnv: `relative\should-ignore`,
		}))
		if err != nil || cfg.Enabled {
			t.Fatalf("enabled=%q result cfg=%+v err=%v", value, cfg, err)
		}
	}
}

func TestConfigEnabledRequiresAbsoluteDataAndValidPlatform(t *testing.T) {
	absDir := t.TempDir()
	valid := map[string]string{
		enabledEnv:     "true",
		dataDirEnv:     absDir,
		platformURLEnv: "https://platform.example/api",
	}
	cfg, err := LoadConfig(lookupFrom(valid))
	if err != nil {
		t.Fatalf("valid config: %v", err)
	}
	if !cfg.Enabled || cfg.ListenAddr != defaultListenAddr || cfg.DataDir != filepath.Clean(absDir) ||
		cfg.PlatformRoot != "https://platform.example/api" || cfg.PlatformAllowInsecure {
		t.Fatalf("valid config unexpected: %+v", cfg)
	}

	// Plain HTTP is rejected unless explicitly allowed.
	httpCfg := map[string]string{
		enabledEnv:     "true",
		dataDirEnv:     absDir,
		platformURLEnv: "http://127.0.0.1:9000",
	}
	if _, err := LoadConfig(lookupFrom(httpCfg)); !errors.Is(err, ErrConfigInvalid) {
		t.Fatalf("plain http without opt-in err=%v", err)
	}
	httpCfg[allowInsecureEnv] = "true"
	cfg, err = LoadConfig(lookupFrom(httpCfg))
	if err != nil || !cfg.PlatformAllowInsecure {
		t.Fatalf("http opt-in cfg=%+v err=%v", cfg, err)
	}

	// Missing/relative/placeholder data dir, missing/invalid platform, and bad listen.
	invalidCases := []struct {
		name   string
		values map[string]string
		secret string
	}{
		{"missing data dir", map[string]string{enabledEnv: "true", platformURLEnv: "https://platform.example"}, ""},
		{"relative data dir", map[string]string{enabledEnv: "true", dataDirEnv: "relative-data", platformURLEnv: "https://platform.example"}, "relative-data"},
		{"placeholder data dir", map[string]string{enabledEnv: "true", dataDirEnv: "/tmp/<placeholder>", platformURLEnv: "https://platform.example"}, "placeholder"},
		{"missing platform", map[string]string{enabledEnv: "true", dataDirEnv: absDir}, ""},
		{"placeholder platform", map[string]string{enabledEnv: "true", dataDirEnv: absDir, platformURLEnv: "https://<placeholder>"}, "placeholder"},
		{"platform with credentials", map[string]string{enabledEnv: "true", dataDirEnv: absDir, platformURLEnv: "https://user:secret@platform.example"}, "secret"},
		{"platform with query", map[string]string{enabledEnv: "true", dataDirEnv: absDir, platformURLEnv: "https://platform.example?token=sec"}, "token=sec"},
		{"platform unsupported scheme", map[string]string{enabledEnv: "true", dataDirEnv: absDir, platformURLEnv: "ftp://platform.example"}, "ftp://"},
		{"listen no port", map[string]string{listenAddrEnv: "127.0.0.1"}, ""},
		{"listen port zero", map[string]string{listenAddrEnv: "127.0.0.1:0"}, ""},
		{"listen port high", map[string]string{listenAddrEnv: "127.0.0.1:70000"}, ""},
		{"listen junk", map[string]string{listenAddrEnv: "bad addr"}, ""},
		{"listen newline", map[string]string{listenAddrEnv: "127.0.0.1:9045\nbad"}, ""},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadConfig(lookupFrom(tc.values))
			if !errors.Is(err, ErrConfigInvalid) {
				t.Fatalf("err=%v want ErrConfigInvalid", err)
			}
			if tc.secret != "" && strings.Contains(err.Error(), tc.secret) {
				t.Fatalf("config error echoed secret/value: %v", err)
			}
			if strings.Contains(err.Error(), absDir) {
				t.Fatalf("config error echoed data dir path: %v", err)
			}
		})
	}

	// Explicit listen addr is accepted.
	valid[listenAddrEnv] = "127.0.0.1:19045"
	cfg, err = LoadConfig(lookupFrom(valid))
	if err != nil || cfg.ListenAddr != "127.0.0.1:19045" {
		t.Fatalf("explicit listen addr cfg=%+v err=%v", cfg, err)
	}
}
