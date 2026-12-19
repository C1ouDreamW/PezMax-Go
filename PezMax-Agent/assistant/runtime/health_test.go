package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type probeDBFixture struct {
	pingErr   error
	schemaErr error
	pings     int
	schemas   int
}

func (f *probeDBFixture) Ping(context.Context) error {
	f.pings++
	return f.pingErr
}

func (f *probeDBFixture) SchemaReady(context.Context) error {
	f.schemas++
	return f.schemaErr
}

type probeFixture struct {
	config ProbeConfig
	db     *probeDBFixture
	root   string
}

func newProbeFixture(t *testing.T) probeFixture {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(home, 0o700); err != nil {
		t.Fatal(err)
	}
	node := filepath.Join(root, "node.exe")
	writeFixtureFile(t, node, 0o700, "fixture-node-binary")
	pkg := filepath.Join(root, "pkg")
	writeFixtureFile(t, filepath.Join(pkg, "package.json"), 0o600, `{"name":"@deepseek-ai/dsh","version":"`+assistantDSHVersion()+`"}`)
	writeFixtureFile(t, filepath.Join(pkg, "lib", "bin.js"), 0o600, "// fixture cli")
	bundle := filepath.Join(root, "bundle")
	writeFixtureFile(t, filepath.Join(bundle, "package.json"), 0o600, `{"name":"@pezmax/dsh-study","version":"0.1.0"}`)
	writeFixtureFile(t, filepath.Join(bundle, "cordis.patch.yml"), 0o600, "- insert: []")
	writeFixtureFile(t, filepath.Join(bundle, "src", "plugin.js"), 0o600, "export const id = 'study';")
	writeFixtureFile(t, filepath.Join(bundle, "skills", "subject-manager", "SKILL.md"), 0o600, "---\nname: subject-manager\n---\nfixture")
	db := &probeDBFixture{}
	return probeFixture{
		root: root,
		db:   db,
		config: ProbeConfig{
			Enabled: true, Database: db, DSHHome: home, BundleDir: bundle, DSHPackage: pkg, NodePath: node,
		},
	}
}

func assistantDSHVersion() string {
	return "0.3.0-rc.4"
}

func writeFixtureFile(t *testing.T, path string, mode os.FileMode, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), mode); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReadinessProbeDisabledNeverTouchesDBOrFilesystem(t *testing.T) {
	db := &probeDBFixture{}
	probe := NewProbe(ProbeConfig{
		Enabled: false, Database: db,
		DSHHome: filepath.Join(t.TempDir(), "missing"), BundleDir: "/missing", DSHPackage: "/missing", NodePath: "/missing",
	})
	report := probe.Check(context.Background())
	if report.Enabled || report.Ready || report.Code != CodeDisabled || report.ReadyStatus() || report.HTTPStatus() != 503 {
		t.Fatalf("disabled report = %#v", report)
	}
	if db.pings != 0 || db.schemas != 0 {
		t.Fatalf("disabled probe touched database: %#v", db)
	}
	var nilProbe *Probe
	if got := nilProbe.Check(context.Background()); got != (Report{Enabled: false, Ready: false, Code: CodeDisabled}) {
		t.Fatalf("nil probe report = %#v", got)
	}
}

func TestReadinessProbeReadyAndFailureCodes(t *testing.T) {
	fixture := newProbeFixture(t)
	probe := NewProbe(fixture.config)
	report := probe.Check(context.Background())
	if report != (Report{Enabled: true, Ready: true, Code: CodeReady}) || !report.ReadyStatus() || report.HTTPStatus() != 200 {
		t.Fatalf("ready report = %#v", report)
	}
	if fixture.db.pings != 1 || fixture.db.schemas != 1 {
		t.Fatalf("db checks = %#v", fixture.db)
	}

	cases := []struct {
		name   string
		mutate func(*ProbeConfig, *probeDBFixture)
		code   string
	}{
		{"db unavailable", func(c *ProbeConfig, d *probeDBFixture) { d.pingErr = errors.New("connect refused") }, CodeDBUnavailable},
		{"schema incomplete", func(c *ProbeConfig, d *probeDBFixture) { d.schemaErr = errors.New("missing table") }, CodeSchemaNotReady},
		{"missing node", func(c *ProbeConfig, _ *probeDBFixture) { c.NodePath = filepath.Join(fixture.root, "absent-node") }, CodeNodeNotReady},
		{"directory node", func(c *ProbeConfig, _ *probeDBFixture) { c.NodePath = filepath.Join(fixture.root, "bundle") }, CodeNodeNotReady},
		{"missing dsh manifest", func(c *ProbeConfig, _ *probeDBFixture) { c.DSHPackage = filepath.Join(fixture.root, "absent-pkg") }, CodeDSHPackageInvalid},
		{"wrong dsh version", func(c *ProbeConfig, _ *probeDBFixture) {
			c.DSHPackage = filepath.Join(fixture.root, "wrong-pkg")
			writeFixtureFile(t, filepath.Join(c.DSHPackage, "package.json"), 0o600, `{"name":"@deepseek-ai/dsh","version":"0.3.0-rc.3"}`)
			writeFixtureFile(t, filepath.Join(c.DSHPackage, "lib", "bin.js"), 0o600, "// wrong")
		}, CodeDSHPackageInvalid},
		{"wrong dsh package name", func(c *ProbeConfig, _ *probeDBFixture) {
			c.DSHPackage = filepath.Join(fixture.root, "alias-pkg")
			writeFixtureFile(t, filepath.Join(c.DSHPackage, "package.json"), 0o600, `{"name":"@deepseek-ai/dsh-desktop-host","version":"`+assistantDSHVersion()+`"}`)
			writeFixtureFile(t, filepath.Join(c.DSHPackage, "lib", "bin.js"), 0o600, "// alias")
		}, CodeDSHPackageInvalid},
		{"missing bundle", func(c *ProbeConfig, _ *probeDBFixture) { c.BundleDir = filepath.Join(fixture.root, "absent-bundle") }, CodeBundleInvalid},
		{"bundle wrong manifest", func(c *ProbeConfig, _ *probeDBFixture) {
			c.BundleDir = filepath.Join(fixture.root, "bad-bundle")
			writeFixtureFile(t, filepath.Join(c.BundleDir, "package.json"), 0o600, `{"name":"@other/study","version":"0.1.0"}`)
		}, CodeBundleInvalid},
		{"bundle missing source", func(c *ProbeConfig, _ *probeDBFixture) {
			c.BundleDir = filepath.Join(fixture.root, "empty-src-bundle")
			writeFixtureFile(t, filepath.Join(c.BundleDir, "package.json"), 0o600, `{"name":"@pezmax/dsh-study","version":"0.1.0"}`)
			writeFixtureFile(t, filepath.Join(c.BundleDir, "cordis.patch.yml"), 0o600, "- insert: []")
			writeFixtureFile(t, filepath.Join(c.BundleDir, "skills", "subject-manager", "SKILL.md"), 0o600, "fixture")
			if err := os.MkdirAll(filepath.Join(c.BundleDir, "src"), 0o700); err != nil {
				t.Fatal(err)
			}
		}, CodeBundleInvalid},
		{"missing home", func(c *ProbeConfig, _ *probeDBFixture) { c.DSHHome = filepath.Join(fixture.root, "absent-home") }, CodeDSHHomeNotReady},
		{"home is file", func(c *ProbeConfig, _ *probeDBFixture) { c.DSHHome = filepath.Join(fixture.root, "node.exe") }, CodeDSHHomeNotReady},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			cfg := fixture.config
			db := &probeDBFixture{}
			cfg.Database = db
			test.mutate(&cfg, db)
			got := NewProbe(cfg).Check(context.Background())
			if !got.Enabled || got.Ready || got.ReadyStatus() || got.HTTPStatus() != 503 || got.Code != test.code {
				t.Fatalf("report = %#v, want code %q", got, test.code)
			}
		})
	}
}

func TestReadinessReportJSONContainsOnlyStableFields(t *testing.T) {
	encoded, err := json.Marshal(Report{Enabled: true, Ready: false, Code: CodeDBUnavailable})
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded) != 3 || decoded["enabled"] != true || decoded["ready"] != false || decoded["code"] != CodeDBUnavailable {
		t.Fatalf("report JSON = %s", encoded)
	}
	fixture := newProbeFixture(t)
	fixture.config.NodePath = filepath.Join(fixture.root, "missing-node-secret-path")
	report := NewProbe(fixture.config).Check(context.Background())
	encoded, _ = json.Marshal(report)
	for _, forbidden := range []string{fixture.root, "password", "host", "127.0.0.1", "node_modules"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("report leaked %q: %s", forbidden, encoded)
		}
	}
}
