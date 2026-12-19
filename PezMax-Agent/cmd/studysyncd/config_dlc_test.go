package main

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigDLCDirOptionalAndValidated(t *testing.T) {
	dataDir := t.TempDir()
	base := map[string]string{
		enabledEnv:     "true",
		dataDirEnv:     dataDir,
		platformURLEnv: "https://platform.example/api",
	}

	// Unset/empty means DLC off and does not require the directory.
	cfg, err := LoadConfig(lookupFrom(base))
	if err != nil {
		t.Fatalf("LoadConfig without DLC dir: %v", err)
	}
	if cfg.DLCDir != "" {
		t.Fatalf("DLCDir=%q want empty", cfg.DLCDir)
	}

	// An absolute path is accepted without requiring it to exist at startup.
	dlcDir := filepath.Join(t.TempDir(), "not-created-yet")
	withDLC := map[string]string{}
	for k, v := range base {
		withDLC[k] = v
	}
	withDLC[dlcDirEnv] = dlcDir
	cfg, err = LoadConfig(lookupFrom(withDLC))
	if err != nil {
		t.Fatalf("LoadConfig with absolute DLC dir: %v", err)
	}
	if cfg.DLCDir != filepath.Clean(dlcDir) {
		t.Fatalf("DLCDir=%q want %q", cfg.DLCDir, filepath.Clean(dlcDir))
	}

	// Validation also applies when the sync service is disabled.
	disabledCfg, err := LoadConfig(lookupFrom(map[string]string{dlcDirEnv: dlcDir}))
	if err != nil || disabledCfg.Enabled || disabledCfg.DLCDir != filepath.Clean(dlcDir) {
		t.Fatalf("disabled cfg=%+v err=%v", disabledCfg, err)
	}

	absBase := t.TempDir()
	invalidCases := []struct {
		name   string
		dlcDir string
	}{
		{"relative", "relative-dlc"},
		{"dot relative", "./dlc"},
		{"whitespace only", "   "},
		{"leading whitespace", " " + dlcDir},
		{"trailing whitespace", dlcDir + " "},
		{"internal space", filepath.Join(absBase, "dlc dir")},
		{"tab", filepath.Join(absBase, "dlc\tdir")},
		{"newline", filepath.Join(absBase, "dlc\ndir")},
		{"nul control", filepath.Join(absBase, "dlc\x00dir")},
		{"placeholder", filepath.Join(absBase, "<placeholder>")},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			values := map[string]string{}
			for k, v := range base {
				values[k] = v
			}
			values[dlcDirEnv] = tc.dlcDir
			_, err := LoadConfig(lookupFrom(values))
			if !errors.Is(err, ErrConfigInvalid) {
				t.Fatalf("dlcDir=%q err=%v want ErrConfigInvalid", tc.dlcDir, err)
			}
			if strings.Contains(err.Error(), tc.dlcDir) || strings.Contains(err.Error(), absBase) || strings.Contains(err.Error(), dataDir) {
				t.Fatalf("config error echoed path %q: %v", tc.dlcDir, err)
			}
		})
	}

	// Invalid DLC config is rejected even while sync is disabled.
	_, err = LoadConfig(lookupFrom(map[string]string{dlcDirEnv: "relative-dlc"}))
	if !errors.Is(err, ErrConfigInvalid) {
		t.Fatalf("disabled invalid DLC dir err=%v want ErrConfigInvalid", err)
	}
}
