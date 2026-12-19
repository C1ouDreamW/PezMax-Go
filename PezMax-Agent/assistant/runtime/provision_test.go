package runtime

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistantdsh"
)

func provisionFixture(t *testing.T) (assistantdsh.Config, string) {
	t.Helper()
	executable, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(executable) {
		executable, err = filepath.Abs(executable)
		if err != nil {
			t.Fatal(err)
		}
	}
	home, root := t.TempDir(), t.TempDir()
	workspace := filepath.Join(root, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	cli := filepath.Join(root, "cli", "bin.js")
	if err := os.MkdirAll(filepath.Dir(cli), 0o700); err != nil {
		t.Fatal(err)
	}
	helper := `import fs from 'node:fs';
import path from 'node:path';
if (process.argv.slice(2).join(' ') !== '--profile sdk-minimal --dump-default-config') process.exit(2);
const profile = path.join(process.env.DSH_HOME, 'profiles', 'sdk-minimal');
fs.mkdirSync(profile, { recursive: true, mode: 0o700 });
fs.writeFileSync(path.join(profile, 'package.json'), JSON.stringify({ name: 'private-profile', version: '1.0.0', other: 42 }));
process.stdout.write(JSON.stringify({ profile: 'sdk-minimal' }));
`
	if err := os.WriteFile(cli, []byte(helper), 0o600); err != nil {
		t.Fatal(err)
	}
	bundle := filepath.Join(root, "bundle")
	if err := os.MkdirAll(filepath.Join(bundle, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"package.json":     `{"name":"@pezmax/dsh-study","version":"0.1.0"}`,
		"cordis.patch.yml": "- insert: []", "src/plugin.js": "export const id = 'study';",
		"skills/subject-manager/SKILL.md": "---\nname: subject-manager\ndescription: fixture\ndisable-model-invocation: true\nuser-invocable: true\n---\nfixture",
		"src/unrelated.txt":               "not installed", "test/ignored.js": "not installed",
	}
	for name, contents := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(bundle, name)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bundle, name), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return assistantdsh.Config{NodePath: executable, CLIPath: cli, Profile: DSHProfile, Home: home, Workspace: workspace, Environment: map[string]string{}, VersionCheck: func(string) error { return nil }}, bundle
}

func TestProvisionStudyBundleInstallsOnlyAllowedFiles(t *testing.T) {
	config, bundle := provisionFixture(t)
	for range 2 {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := provisionStudyBundle(ctx, config, bundle)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
	}
	profile := filepath.Join(config.Home, "profiles", "sdk-minimal")
	contents, err := os.ReadFile(filepath.Join(profile, "package.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]any
	_ = json.Unmarshal(contents, &manifest)
	if !strings.Contains(string(contents), `"@pezmax/dsh-study": "0.1.0"`) || strings.Count(string(contents), `"@pezmax/dsh-study"`) != 2 || manifest["other"] != float64(42) {
		t.Fatalf("unexpected private manifest: %s", contents)
	}
	for _, relative := range []string{"package.json", "cordis.patch.yml", "src/plugin.js"} {
		if _, err := os.Stat(filepath.Join(profile, "node_modules", "@pezmax", "dsh-study", relative)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(profile, "node_modules", "@pezmax", "dsh-study", "src", "unrelated.txt")); !os.IsNotExist(err) {
		t.Fatalf("unexpected fixture was installed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(profile, "node_modules", "@pezmax", "dsh-study", "skills", "subject-manager", "SKILL.md")); !os.IsNotExist(err) {
		t.Fatalf("skill source leaked into package files: %v", err)
	}
	skill, err := os.ReadFile(filepath.Join(config.Home, "skills", "subject-manager", "SKILL.md"))
	if err != nil || !strings.Contains(string(skill), "name: subject-manager") {
		t.Fatalf("private user-only skill was not installed: %v", err)
	}
}

func TestProvisionStudyBundleRejectsMissingSourceAndFailingDump(t *testing.T) {
	config, _ := provisionFixture(t)
	if err := provisionStudyBundle(context.Background(), config, filepath.Join(filepath.Dir(config.Workspace), "missing")); err == nil {
		t.Fatal("missing bundle must fail")
	}
	config.CLIPath = filepath.Join(filepath.Dir(config.CLIPath), "absent-helper.mjs")
	if err := provisionStudyBundle(context.Background(), config, filepath.Dir(config.Workspace)); err == nil {
		t.Fatal("failed dump must fail")
	}
}

func TestProvisionStudyBundleRejectsWrongManifestAndUnsafeIsolation(t *testing.T) {
	for _, manifest := range []string{
		`{"name":"@other/dsh-study","version":"0.1.0"}`,
		`{"name":"@pezmax/dsh-study","version":""}`,
		`{"name":"@pezmax/dsh-study"}`,
		`not-json`,
	} {
		config, bundle := provisionFixture(t)
		if err := os.WriteFile(filepath.Join(bundle, "package.json"), []byte(manifest), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := provisionStudyBundle(context.Background(), config, bundle); err == nil {
			t.Fatalf("manifest %s must fail", manifest)
		}
	}
	config, bundle := provisionFixture(t)
	for name, mutate := range map[string]func(*assistantdsh.Config){
		"profile":            func(c *assistantdsh.Config) { c.Profile = "desktop" },
		"empty profile":      func(c *assistantdsh.Config) { c.Profile = "" },
		"relative home":      func(c *assistantdsh.Config) { c.Home = "relative-home" },
		"relative workspace": func(c *assistantdsh.Config) { c.Workspace = "relative-workspace" },
		"relative node":      func(c *assistantdsh.Config) { c.NodePath = "node" },
		"relative cli":       func(c *assistantdsh.Config) { c.CLIPath = "cli/bin.js" },
	} {
		candidate := config
		mutate(&candidate)
		if err := provisionStudyBundle(context.Background(), candidate, bundle); err == nil {
			t.Errorf("%s: unsafe isolation input must fail", name)
		}
	}
	if err := provisionStudyBundle(context.Background(), config, "relative-bundle"); err == nil {
		t.Fatal("relative bundle path must fail")
	}
}
