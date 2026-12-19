package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant"
	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistantdsh"
)

const (
	providerContextWindow = 65536
	providerMaxTokens     = 8192
	studyProfileMaxChars  = 480
)

func validateWorkerIdentity(ownerID int64, conversationID string) error {
	if ownerID <= 0 {
		return errors.New("assistant owner is required")
	}
	if conversationID == "" || conversationID == "." || conversationID == ".." || len(conversationID) > 128 {
		return errors.New("assistant conversation id is invalid")
	}
	if filepath.Base(conversationID) != conversationID {
		return errors.New("assistant conversation id must be one path segment")
	}
	for _, r := range conversationID {
		if r < 0x20 || r == 0x7f || r == '/' || r == '\\' || r == ':' {
			return errors.New("assistant conversation id is invalid")
		}
	}
	return nil
}

func (s *supervisor) startWorker(ctx context.Context, ownerID int64, conversationID string, profile assistant.Profile, model assistant.WorkerModel, platformToken, dshSession string) (worker, error) {
	if err := validateWorkerIdentity(ownerID, conversationID); err != nil {
		return nil, err
	}
	home := filepath.Join(s.config.StorageDir, ownerHash(ownerID), conversationID)
	workspace := filepath.Join(home, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		return nil, fmt.Errorf("prepare private DSH workspace: %w", err)
	}
	if err := os.Chmod(home, 0o700); err != nil {
		return nil, fmt.Errorf("secure private DSH home: %w", err)
	}
	config := assistantdsh.Config{
		NodePath:  s.config.NodePath,
		CLIPath:   s.config.CLIPath,
		Profile:   DSHProfile,
		Home:      home,
		Workspace: workspace,
	}
	hostConfig, err := encodeHostConfig(s.config.CatalogURL, profile)
	if err != nil {
		return nil, err
	}
	providerBytes, err := assistantdsh.ProviderPolicy(assistantdsh.ProviderConfig{
		Provider:      ModelProvider,
		Model:         model.Model,
		BaseURL:       model.BaseURL,
		APIKeyEnv:     ModelAPIKeyEnv,
		ContextWindow: providerContextWindow,
		MaxTokens:     providerMaxTokens,
	})
	if err != nil {
		return nil, err
	}
	minimalBytes, err := assistantdsh.MinimalPolicy(workspace)
	if err != nil {
		return nil, err
	}
	// Secrets live only in the child environment, never in argv or patches.
	config.Environment = map[string]string{
		"PEZMAX_DSH_CONFIG": hostConfig,
		ModelAPIKeyEnv:      model.APIKey,
		CatalogTokenEnv:     platformToken,
	}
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
	if err := provisionStudyBundle(ctx, config, s.config.BundleDir); err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	runtimeWorker, err := assistantdsh.Start(config)
	if err != nil {
		return nil, err
	}
	if err := runtimeWorker.Initialize(ctx, ModelProvider, model.Model, providerMaxTokens); err != nil {
		_ = runtimeWorker.Interrupt()
		return nil, err
	}
	existingSession, err := fileExists(filepath.Join(home, "sessions"))
	if err != nil {
		_ = runtimeWorker.Interrupt()
		return nil, err
	}
	if existingSession {
		if err := runtimeWorker.Resume(ctx, dshSession); err != nil {
			_ = runtimeWorker.Interrupt()
			return nil, err
		}
	}
	return runtimeWorker, nil
}

func ownerHash(ownerID int64) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d", ownerID)))
	return hex.EncodeToString(sum[:16])
}

func writePrivatePatch(home, name string, contents []byte) (string, error) {
	path := filepath.Join(home, name)
	if err := os.WriteFile(path, contents, 0o600); err != nil {
		return "", fmt.Errorf("write private DSH patch: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return "", fmt.Errorf("secure private DSH patch: %w", err)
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
		"catalog":      map[string]string{"baseUrl": catalog, "tokenEnv": CatalogTokenEnv},
		"studyProfile": map[string]any{"text": profileText, "maxChars": studyProfileMaxChars},
	})
	return string(encoded), err
}
