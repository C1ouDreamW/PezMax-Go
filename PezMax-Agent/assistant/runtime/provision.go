package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistantdsh"
)

// provisionStudyBundle puts only the explicitly reviewed package files into
// this conversation's DSH home. Tests and temporary smoke fixtures are never
// part of an installed study preset.
func provisionStudyBundle(ctx context.Context, config assistantdsh.Config, bundleDir string) error {
	for _, path := range []string{config.NodePath, config.CLIPath, config.Home, config.Workspace, bundleDir} {
		if !filepath.IsAbs(path) {
			return fmt.Errorf("assistant requires absolute isolated sdk-minimal storage")
		}
	}
	if config.Profile != DSHProfile {
		return fmt.Errorf("assistant requires isolated sdk-minimal storage")
	}
	checkVersion := config.VersionCheck
	if checkVersion == nil {
		checkVersion = assistantdsh.VerifyDSHVersion
	}
	if err := checkVersion(config.CLIPath); err != nil {
		return err
	}
	command := exec.CommandContext(ctx, config.NodePath, config.CLIPath, "--profile", config.Profile, "--dump-default-config")
	command.Dir = config.Workspace
	command.Env = assistantdsh.ProvisionEnvironment(config.Home)
	var output bytes.Buffer
	command.Stdout = &output
	command.Stderr = io.Discard
	if err := command.Run(); err != nil {
		return fmt.Errorf("initialize private DSH profile: %w", err)
	}
	if output.Len() > 8*1024*1024 {
		return fmt.Errorf("private DSH configuration exceeds limits")
	}
	manifestBytes, err := readBundleFile(bundleDir, "package.json")
	if err != nil {
		return err
	}
	var bundle struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(manifestBytes, &bundle); err != nil || bundle.Name != "@pezmax/dsh-study" || bundle.Version == "" {
		return fmt.Errorf("assistant bundle manifest does not match the study preset")
	}
	profileDir := filepath.Join(config.Home, "profiles", config.Profile)
	manifestPath := filepath.Join(profileDir, "package.json")
	generated, err := os.ReadFile(manifestPath)
	if err != nil {
		return fmt.Errorf("read private DSH manifest: %w", err)
	}
	var privateManifest map[string]any
	if err := json.Unmarshal(generated, &privateManifest); err != nil {
		return fmt.Errorf("invalid private DSH manifest: %w", err)
	}
	dependencies, err := objectValue(privateManifest, "dependencies")
	if err != nil {
		return err
	}
	dependencies[bundle.Name] = bundle.Version
	dsh, err := objectValue(privateManifest, "dsh")
	if err != nil {
		return err
	}
	profileConfig, err := objectValue(dsh, "profile")
	if err != nil {
		return err
	}
	bundles, ok := profileConfig["bundles"].([]any)
	if profileConfig["bundles"] != nil && !ok {
		return fmt.Errorf("private DSH bundle list is invalid")
	}
	registered := false
	for _, value := range bundles {
		if value == bundle.Name {
			registered = true
			break
		}
	}
	if !registered {
		profileConfig["bundles"] = append(bundles, bundle.Name)
	}
	encoded, err := json.MarshalIndent(privateManifest, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(manifestPath, append(encoded, '\n'), 0o600); err != nil {
		return fmt.Errorf("write private DSH manifest: %w", err)
	}
	if err := os.Chmod(manifestPath, 0o600); err != nil {
		return fmt.Errorf("secure private DSH manifest: %w", err)
	}
	destination := filepath.Join(profileDir, "node_modules", "@pezmax", "dsh-study")
	if err := os.MkdirAll(filepath.Join(destination, "src"), 0o700); err != nil {
		return fmt.Errorf("prepare private study bundle: %w", err)
	}
	for _, name := range []string{"package.json", "cordis.patch.yml"} {
		contents, err := readBundleFile(bundleDir, name)
		if err != nil {
			return err
		}
		if err := writePrivateFile(filepath.Join(destination, name), contents, "install private study bundle"); err != nil {
			return err
		}
	}
	entries, err := os.ReadDir(filepath.Join(bundleDir, "src"))
	if err != nil {
		return fmt.Errorf("read private study bundle: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".js" {
			continue
		}
		contents, err := readBundleFile(bundleDir, filepath.Join("src", entry.Name()))
		if err != nil {
			return err
		}
		if err := writePrivateFile(filepath.Join(destination, "src", entry.Name()), contents, "install private study code"); err != nil {
			return err
		}
	}
	// The Skill is user-invocable only. It lives in this conversation's private
	// DSH_HOME skills root, never in an existing user profile or skill folder.
	skill, err := readBundleFile(bundleDir, filepath.Join("skills", "subject-manager", "SKILL.md"))
	if err != nil {
		return err
	}
	skillDirectory := filepath.Join(config.Home, "skills", "subject-manager")
	if err := os.MkdirAll(skillDirectory, 0o700); err != nil {
		return fmt.Errorf("prepare private study skill: %w", err)
	}
	if err := writePrivateFile(filepath.Join(skillDirectory, "SKILL.md"), skill, "install private study skill"); err != nil {
		return err
	}
	return nil
}

func writePrivateFile(path string, contents []byte, label string) error {
	if err := os.WriteFile(path, contents, 0o600); err != nil {
		return fmt.Errorf("%s: %w", label, err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return fmt.Errorf("%s: %w", label, err)
	}
	return nil
}

func objectValue(parent map[string]any, key string) (map[string]any, error) {
	if parent[key] == nil {
		parent[key] = map[string]any{}
	}
	value, ok := parent[key].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("private DSH manifest field %s has an invalid type", key)
	}
	return value, nil
}

func readBundleFile(root, relative string) ([]byte, error) {
	file, err := os.Open(filepath.Join(root, relative))
	if err != nil {
		return nil, fmt.Errorf("open study bundle file: %w", err)
	}
	defer file.Close()
	contents, err := io.ReadAll(io.LimitReader(file, 1024*1024+1))
	if err != nil || len(contents) > 1024*1024 {
		return nil, fmt.Errorf("study bundle file is unreadable or exceeds limits")
	}
	return contents, nil
}
