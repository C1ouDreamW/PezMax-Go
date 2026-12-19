package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant"
	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistantdsh"
)

func validEnabledEnv(t *testing.T) map[string]string {
	t.Helper()
	root := t.TempDir()
	return map[string]string{
		"ASSISTANT_ENABLED":           "true",
		"ASSISTANT_LISTEN_ADDR":       "0.0.0.0:9034",
		"ASSISTANT_PLATFORM_BASE_URL": "https://platform.example.test/api/",
		"ASSISTANT_DB_HOST":           "assistant-db.example.test",
		"ASSISTANT_DB_PORT":           "5432",
		"ASSISTANT_DB_NAME":           "assistantd",
		"ASSISTANT_DB_USER":           "assistantd",
		"ASSISTANT_DB_PASSWORD":       "fixture-db-password-not-real",
		"ASSISTANT_DB_SSLMODE":        "require",
		"ASSISTANT_DSH_HOME":          filepath.Join(root, "dsh-home"),
		"ASSISTANT_BUNDLE_DIR":        filepath.Join(root, "bundle"),
		"ASSISTANT_DSH_PACKAGE":       filepath.Join(root, "node_modules", "@deepseek-ai", "dsh"),
		"ASSISTANT_NODE_BIN":          filepath.Join(root, "node"),
		"ASSISTANT_MODEL_MASTER_KEY":  strings.Repeat("ab", 32),
	}
}

func lookupMap(env map[string]string) func(string) string {
	return func(name string) string { return env[name] }
}

func TestLoadConfigEnabledRequiresExactTrueAndSkipsWhenOff(t *testing.T) {
	for _, value := range []string{"", "false", "TRUE", "True", "1", " true ", "yes"} {
		env := map[string]string{
			"ASSISTANT_ENABLED":          value,
			"ASSISTANT_DB_PASSWORD":      "<placeholder-password>",
			"ASSISTANT_MODEL_MASTER_KEY": "<placeholder-key>",
		}
		cfg, err := LoadConfig(lookupMap(env))
		if err != nil {
			t.Fatalf("disabled value %q must not require secrets: %v", value, err)
		}
		if cfg.Enabled {
			t.Fatalf("value %q enabled the service", value)
		}
		if cfg.ListenAddr != defaultListenAddr {
			t.Fatalf("default listen addr = %q", cfg.ListenAddr)
		}
	}
	env := map[string]string{"ASSISTANT_ENABLED": "true", "ASSISTANT_LISTEN_ADDR": "127.0.0.1:9999"}
	envWithRest := validEnabledEnv(t)
	for key, value := range env {
		envWithRest[key] = value
	}
	cfg, err := LoadConfig(lookupMap(envWithRest))
	if err != nil {
		t.Fatalf("valid enabled config: %v", err)
	}
	if !cfg.Enabled || cfg.ListenAddr != "127.0.0.1:9999" || cfg.PlatformRoot != "https://platform.example.test/api" ||
		cfg.PlatformAllowInsecureHTTP || cfg.DB.Password != "fixture-db-password-not-real" ||
		cfg.DSHVersion != assistantdsh.PinnedDSHVersion || cfg.DB.SSLMode != "require" {
		t.Fatalf("parsed config = %#v", cfg)
	}
	if _, err := LoadConfig(lookupMap(map[string]string{"ASSISTANT_ENABLED": "false", "ASSISTANT_LISTEN_ADDR": "not-an-addr"})); err == nil {
		t.Fatal("invalid listen addr must fail closed even when disabled")
	}
}

func TestLoadConfigPlatformURLHTTPSAndExplicitHTTPOptIn(t *testing.T) {
	cases := []struct {
		name         string
		mutate       func(map[string]string)
		wantErr      bool
		wantInsecure bool
	}{
		{"https default", func(map[string]string) {}, false, false},
		{"http external default rejected", func(e map[string]string) { e["ASSISTANT_PLATFORM_BASE_URL"] = "http://platform.example.test" }, true, false},
		{"http external loopback opt-in still rejected", func(e map[string]string) {
			e["ASSISTANT_PLATFORM_BASE_URL"] = "http://platform.example.test"
			e["ASSISTANT_ALLOW_LOOPBACK"] = "true"
		}, true, false},
		{"http loopback with loopback opt-in", func(e map[string]string) {
			e["ASSISTANT_PLATFORM_BASE_URL"] = "http://127.0.0.1:9033/api/"
			e["ASSISTANT_ALLOW_LOOPBACK"] = "true"
		}, false, true},
		{"http external internal opt-in", func(e map[string]string) {
			e["ASSISTANT_PLATFORM_BASE_URL"] = "http://platform.internal.test/api"
			e["ASSISTANT_ALLOW_INSECURE_HTTP"] = "true"
		}, false, true},
		{"http loopback without opt-in rejected", func(e map[string]string) {
			e["ASSISTANT_PLATFORM_BASE_URL"] = "http://127.0.0.1:9033"
		}, true, false},
		{"ftp rejected", func(e map[string]string) { e["ASSISTANT_PLATFORM_BASE_URL"] = "ftp://platform.example.test" }, true, false},
		{"userinfo rejected", func(e map[string]string) {
			e["ASSISTANT_PLATFORM_BASE_URL"] = "https://user:pass@platform.example.test"
		}, true, false},
		{"query rejected", func(e map[string]string) { e["ASSISTANT_PLATFORM_BASE_URL"] = "https://platform.example.test?x=1" }, true, false},
		{"fragment rejected", func(e map[string]string) { e["ASSISTANT_PLATFORM_BASE_URL"] = "https://platform.example.test/#frag" }, true, false},
		{"missing rejected", func(e map[string]string) { e["ASSISTANT_PLATFORM_BASE_URL"] = "" }, true, false},
		{"placeholder rejected", func(e map[string]string) { e["ASSISTANT_PLATFORM_BASE_URL"] = "https://<platform-placeholder>" }, true, false},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			env := validEnabledEnv(t)
			test.mutate(env)
			cfg, err := LoadConfig(lookupMap(env))
			if test.wantErr {
				if err == nil {
					t.Fatalf("expected config error, got %#v", cfg)
				}
				if strings.Contains(err.Error(), "pass@") || strings.Contains(err.Error(), "platform.example.test?") {
					t.Fatalf("config error leaked URL detail: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("LoadConfig: %v", err)
			}
			if cfg.PlatformAllowInsecureHTTP != test.wantInsecure {
				t.Fatalf("allowInsecure = %v want %v", cfg.PlatformAllowInsecureHTTP, test.wantInsecure)
			}
		})
	}
}

func TestLoadConfigDBAndSecretPlaceholdersFailClosedWithoutLeakingValues(t *testing.T) {
	const passwordMarker = "DB_SECRET_MARKER_987654"
	const keyMarker = "KEY_SECRET_MARKER_123456"
	cases := []struct {
		name   string
		mutate func(map[string]string)
		marker string
	}{
		{"empty password", func(e map[string]string) { e["ASSISTANT_DB_PASSWORD"] = "  " }, ""},
		{"placeholder password", func(e map[string]string) { e["ASSISTANT_DB_PASSWORD"] = "<db-password-placeholder>" }, passwordMarker},
		{"password marker placeholder", func(e map[string]string) { e["ASSISTANT_DB_PASSWORD"] = "placeholder-" + passwordMarker }, passwordMarker},
		{"missing host", func(e map[string]string) { e["ASSISTANT_DB_HOST"] = "" }, ""},
		{"placeholder host", func(e map[string]string) { e["ASSISTANT_DB_HOST"] = "<host>" }, ""},
		{"missing user", func(e map[string]string) { e["ASSISTANT_DB_USER"] = "" }, ""},
		{"missing name", func(e map[string]string) { e["ASSISTANT_DB_NAME"] = "" }, ""},
		{"invalid port", func(e map[string]string) { e["ASSISTANT_DB_PORT"] = "70000" }, ""},
		{"text port", func(e map[string]string) { e["ASSISTANT_DB_PORT"] = "abc" }, ""},
		{"bad sslmode", func(e map[string]string) { e["ASSISTANT_DB_SSLMODE"] = "any-driver" }, ""},
		{"empty master key", func(e map[string]string) { e["ASSISTANT_MODEL_MASTER_KEY"] = "" }, ""},
		{"placeholder master key", func(e map[string]string) { e["ASSISTANT_MODEL_MASTER_KEY"] = "<master-key-placeholder>" }, keyMarker},
		{"malformed master key", func(e map[string]string) { e["ASSISTANT_MODEL_MASTER_KEY"] = keyMarker }, keyMarker},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			env := validEnabledEnv(t)
			test.mutate(env)
			_, err := LoadConfig(lookupMap(env))
			if err == nil {
				t.Fatal("expected fail-closed config error")
			}
			for _, forbidden := range []string{passwordMarker, keyMarker, env["ASSISTANT_DB_PASSWORD"]} {
				if forbidden != "" && strings.Contains(err.Error(), forbidden) {
					t.Fatalf("config error leaked secret %q: %v", forbidden, err)
				}
			}
		})
	}
	env := validEnabledEnv(t)
	delete(env, "ASSISTANT_DB_SSLMODE")
	cfg, err := LoadConfig(lookupMap(env))
	if err != nil || cfg.DB.SSLMode != "disable" {
		t.Fatalf("default sslmode config=%#v err=%v", cfg.DB, err)
	}
	// Free-text driver-like env vars are ignored; the DB driver is fixed to
	// GoAdmin PostgreSQL by the transport adapter.
	env["ASSISTANT_DB_DRIVER"] = "sqlite"
	env["DB_DRIVER"] = "mysql"
	cfg, err = LoadConfig(lookupMap(env))
	if err != nil || cfg.DB.Host != "assistant-db.example.test" {
		t.Fatalf("driver env affected config: %#v err=%v", cfg.DB, err)
	}
}

func TestLoadConfigPrivatePathsAndDSHVersion(t *testing.T) {
	root := t.TempDir()
	base := validEnabledEnv(t)
	base["ASSISTANT_DSH_HOME"] = filepath.Join(root, "home")
	base["ASSISTANT_BUNDLE_DIR"] = filepath.Join(root, "bundle")
	base["ASSISTANT_DSH_PACKAGE"] = filepath.Join(root, "pkg")
	base["ASSISTANT_NODE_BIN"] = filepath.Join(root, "node")

	cases := []struct {
		name   string
		mutate func(map[string]string)
	}{
		{"relative home", func(e map[string]string) { e["ASSISTANT_DSH_HOME"] = "relative/home" }},
		{"placeholder home", func(e map[string]string) { e["ASSISTANT_DSH_HOME"] = "<home>" }},
		{"relative bundle", func(e map[string]string) { e["ASSISTANT_BUNDLE_DIR"] = "relative/bundle" }},
		{"relative package", func(e map[string]string) { e["ASSISTANT_DSH_PACKAGE"] = "relative/pkg" }},
		{"relative node", func(e map[string]string) { e["ASSISTANT_NODE_BIN"] = "node" }},
		{"wrong dsh version", func(e map[string]string) { e["ASSISTANT_DSH_VERSION"] = "0.3.0-rc.3" }},
		{"user profile path", func(e map[string]string) {
			home, err := os.UserHomeDir()
			if err == nil && home != "" {
				e["ASSISTANT_DSH_HOME"] = filepath.Join(home, ".dsh")
			} else {
				e["ASSISTANT_DSH_HOME"] = filepath.Join(string(filepath.Separator), ".dsh")
			}
		}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			env := map[string]string{}
			for key, value := range base {
				env[key] = value
			}
			test.mutate(env)
			_, err := LoadConfig(lookupMap(env))
			if err == nil {
				t.Fatal("expected private path/version error")
			}
			for _, value := range []string{env["ASSISTANT_DSH_HOME"]} {
				if value != "" && value != "<home>" && strings.Contains(err.Error(), value) {
					t.Fatalf("error leaked path %q: %v", value, err)
				}
			}
		})
	}
	env := map[string]string{}
	for key, value := range base {
		env[key] = value
	}
	env["ASSISTANT_DSH_VERSION"] = assistantdsh.PinnedDSHVersion
	if _, err := LoadConfig(lookupMap(env)); err != nil {
		t.Fatalf("explicit pinned version: %v", err)
	}
}

func TestMasterKeyBridgeRespectsRootAndFailsClosedOnConflicts(t *testing.T) {
	keyA := strings.Repeat("11", 32)
	keyB := strings.Repeat("22", 32)
	const badKey = "NOT_HEX_SECRET_MARKER_987654"

	cases := []struct {
		name         string
		canonical    string
		legacy       string
		alias        string
		wantErr      bool
		wantValue    string
		wantInjected bool
	}{
		{"alias only injects canonical", "", "", keyA, false, keyA, true},
		{"canonical root respected", keyA, "", "", false, keyA, false},
		{"legacy root respected", "", keyA, "", false, keyA, false},
		{"legacy root with matching alias", "", keyA, keyA, false, keyA, false},
		{"canonical+legacy matching alias", keyA, keyA, keyA, false, keyA, false},
		{"canonical+legacy conflict", keyA, keyB, "", true, "", false},
		{"canonical conflicts with alias", keyA, "", keyB, true, "", false},
		{"legacy conflicts with alias", "", keyA, keyB, true, "", false},
		{"missing all", "", "", "", true, "", false},
		{"invalid alias", "", "", badKey, true, "", false},
		{"root invalid does not fall back to alias", badKey, "", keyA, true, "", false},
		{"placeholder root", "<placeholder>", "", keyA, true, "", false},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			env := map[string]string{
				assistant.MasterKeyEnv:       test.canonical,
				assistant.LegacyMasterKeyEnv: test.legacy,
				aliasMasterKeyEnv:            test.alias,
			}
			value, inject, err := resolveMasterKeyBridge(lookupMap(env))
			if test.wantErr {
				if err == nil || value != "" || inject {
					t.Fatalf("expected fail closed, got value=%q inject=%v err=%v", value, inject, err)
				}
				for _, forbidden := range []string{keyA, keyB, badKey} {
					if forbidden != "" && strings.Contains(err.Error(), forbidden) {
						t.Fatalf("bridge error leaked key material: %v", err)
					}
				}
				return
			}
			if err != nil || value != test.wantValue || inject != test.wantInjected {
				t.Fatalf("bridge value=%q inject=%v err=%v", value, inject, err)
			}
			if err := applyMasterKeyBridge(lookupMap(env), func(name, got string) error {
				if name != assistant.MasterKeyEnv || got != test.wantValue {
					t.Fatalf("injected env %s mismatch", name)
				}
				return nil
			}); err != nil {
				t.Fatalf("apply bridge: %v", err)
			}
		})
	}
}

func TestApplyMasterKeyBridgeInjectsOnlyCanonicalAndKeepsKeyOutOfDSHEnv(t *testing.T) {
	key := strings.Repeat("5a", 32)
	set := map[string]string{}
	env := map[string]string{aliasMasterKeyEnv: key}
	if err := applyMasterKeyBridge(lookupMap(env), func(name, value string) error {
		set[name] = value
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if set[assistant.MasterKeyEnv] != key || len(set) != 1 {
		t.Fatalf("injected env = %#v", set)
	}
	if _, legacy := set[assistant.LegacyMasterKeyEnv]; legacy {
		t.Fatal("alias must not be copied to legacy env name")
	}

	// Real process environment check: alias-only bridge writes canonical, and
	// the DSH worker/provision environment exposes neither key name nor value.
	t.Setenv(assistant.MasterKeyEnv, "")
	t.Setenv(assistant.LegacyMasterKeyEnv, "")
	t.Setenv(aliasMasterKeyEnv, key)
	if err := applyMasterKeyBridge(os.Getenv, os.Setenv); err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv(assistant.MasterKeyEnv); got != key {
		t.Fatalf("canonical env was not injected")
	}
	scrubbed := strings.Join(assistantdsh.ProvisionEnvironment(t.TempDir()), "\x00")
	for _, forbidden := range []string{assistant.MasterKeyEnv, assistant.LegacyMasterKeyEnv, aliasMasterKeyEnv, key} {
		if strings.Contains(scrubbed, forbidden) {
			t.Fatalf("DSH environment leaked %q", forbidden)
		}
	}
}
