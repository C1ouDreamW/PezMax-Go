package kadmin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/GoAdminGroup/go-admin/internal/kadmin/assistant"
	"github.com/GoAdminGroup/go-admin/internal/kadmin/assistantdsh"
)

func (s *assistantSupervisor) startWorker(ctx context.Context, ownerID int64, conversationID string, profile assistant.Profile, model assistant.WorkerModel, platformToken, dshSession string) (*assistantdsh.Runtime, error) {
	home := filepath.Join(s.deployment.StorageDir, ownerHash(ownerID), conversationID)
	workspace := filepath.Join(home, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		return nil, err
	}
	config := assistantdsh.Config{NodePath: s.deployment.NodePath, CLIPath: s.deployment.CLIPath, Profile: "sdk-minimal", Home: home, Workspace: workspace}
	hostConfig, err := encodeHostConfig(s.deployment.CatalogURL, profile)
	if err != nil {
		return nil, err
	}
	providerBytes, err := assistantdsh.ProviderPolicy(assistantdsh.ProviderConfig{Provider: "pezmax-byok", Model: model.Model, BaseURL: model.BaseURL, APIKeyEnv: "PEZMAX_MODEL_API_KEY", ContextWindow: 65536, MaxTokens: 8192})
	if err != nil {
		return nil, err
	}
	minimalBytes, err := assistantdsh.MinimalPolicy(workspace)
	if err != nil {
		return nil, err
	}
	config.Environment = map[string]string{"PEZMAX_DSH_CONFIG": hostConfig, "PEZMAX_MODEL_API_KEY": model.APIKey, "PEZMAX_CATALOG_TOKEN": platformToken}
	for _, patch := range []struct {
		name string
		data []byte
	}{{"minimal.json", minimalBytes}, {"provider.json", providerBytes}} {
		path, err := writePrivatePatch(home, patch.name, patch.data)
		if err != nil {
			return nil, err
		}
		config.PatchPaths = append(config.PatchPaths, path)
	}
	if err := provisionStudyBundle(ctx, config, s.deployment.BundleDir); err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	runtime, err := assistantdsh.Start(config)
	if err != nil {
		return nil, err
	}
	if err := runtime.Initialize(ctx, "pezmax-byok", model.Model, 8192); err != nil {
		_ = runtime.Interrupt()
		return nil, err
	}
	existingSession, err := fileExists(filepath.Join(home, "sessions"))
	if err != nil {
		_ = runtime.Interrupt()
		return nil, err
	}
	if existingSession {
		if err := runtime.Resume(ctx, dshSession); err != nil {
			_ = runtime.Interrupt()
			return nil, err
		}
	}
	return runtime, nil
}

func writePrivatePatch(home, name string, contents []byte) (string, error) {
	path := filepath.Join(home, name)
	if err := os.WriteFile(path, contents, 0o600); err != nil {
		return "", fmt.Errorf("write private DSH patch: %w", err)
	}
	return path, nil
}

func fileExists(path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, fmt.Errorf("inspect private DSH session: %w", err)
}

func encodeHostConfig(catalog string, profile assistant.Profile) (string, error) {
	profileText := "尚未设置专业、年级或课程。不要假设这些背景；需要帮助用户逐步明确学习目标。"
	if profile.Major != "" || profile.Grade != "" || profile.Goal != "" || len(profile.Subjects) > 0 {
		profileText = "专业:" + profile.Major + "；年级:" + profile.Grade + "；课程:" + strings.Join(profile.Subjects, "、") + "；目标:" + profile.Goal
	}
	encoded, err := json.Marshal(map[string]any{
		"catalog":      map[string]string{"baseUrl": catalog, "tokenEnv": "PEZMAX_CATALOG_TOKEN"},
		"studyProfile": map[string]any{"text": profileText, "maxChars": 480},
	})
	return string(encoded), err
}
