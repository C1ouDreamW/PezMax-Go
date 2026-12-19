package runtime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistantdsh"
)

// Stable readiness codes. The HTTP probe response only carries these codes and
// the enabled/ready booleans so it can never disclose database addresses,
// filesystem paths, credentials, or provider configuration.
const (
	CodeReady             = "ASSISTANT_READY"
	CodeDisabled          = "ASSISTANT_DISABLED"
	CodeUnavailable       = "ASSISTANT_UNAVAILABLE"
	CodeDBUnavailable     = "ASSISTANT_DB_UNAVAILABLE"
	CodeSchemaNotReady    = "ASSISTANT_SCHEMA_NOT_READY"
	CodeNodeNotReady      = "ASSISTANT_NODE_NOT_READY"
	CodeDSHPackageInvalid = "ASSISTANT_DSH_PACKAGE_INVALID"
	CodeBundleInvalid     = "ASSISTANT_BUNDLE_INVALID"
	CodeDSHHomeNotReady   = "ASSISTANT_DSH_HOME_NOT_READY"
)

// Report is the complete public readiness payload. Keep this struct limited to
// these three fields: paths, keys and addresses are deployment-private facts.
type Report struct {
	Enabled bool   `json:"enabled"`
	Ready   bool   `json:"ready"`
	Code    string `json:"code"`
}

// ReadyStatus is the stable boolean helper for HTTP clients: a report is usable
// only when the service is explicitly enabled and every readiness check passed.
func (r Report) ReadyStatus() bool {
	return r.Enabled && r.Ready
}

// HTTPStatus maps the report to the expected probe status: 200 only for an
// enabled+ready report, otherwise 503. Clients should still inspect Enabled and
// Ready because intermediate proxies can alter status handling.
func (r Report) HTTPStatus() int {
	if r.ReadyStatus() {
		return httpStatusOK
	}
	return httpStatusServiceUnavailable
}

const (
	httpStatusOK                 = 200
	httpStatusServiceUnavailable = 503
)

// Checker is the injectable readiness seam consumed by the HTTP service.
type Checker interface {
	Check(context.Context) Report
}

// DatabaseProbe verifies the independent assistant database and its private
// schema without exposing DSN details. transport.GoAdminDatabase implements it
// for production; tests inject deterministic fakes.
type DatabaseProbe interface {
	Ping(context.Context) error
	SchemaReady(context.Context) error
}

// ProbeConfig is the deployment input for readiness checks. Database is the
// only network-adjacent check; no model provider is contacted by this probe.
type ProbeConfig struct {
	Enabled    bool
	Database   DatabaseProbe
	DSHHome    string
	BundleDir  string
	DSHPackage string
	NodePath   string
}

// Probe implements Checker. It performs no filesystem or database work when
// Enabled is false, so the default OFF service never opens the assistant DB or
// inspects runtime assets.
type Probe struct {
	config ProbeConfig
}

func NewProbe(config ProbeConfig) *Probe {
	return &Probe{config: config}
}

var _ Checker = (*Probe)(nil)

func (p *Probe) Check(ctx context.Context) Report {
	if p == nil || !p.config.Enabled {
		return Report{Enabled: false, Ready: false, Code: CodeDisabled}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Report{Enabled: true, Ready: false, Code: CodeUnavailable}
	}
	db := p.config.Database
	if db == nil {
		return Report{Enabled: true, Ready: false, Code: CodeDBUnavailable}
	}
	if err := db.Ping(ctx); err != nil {
		return Report{Enabled: true, Ready: false, Code: CodeDBUnavailable}
	}
	if err := db.SchemaReady(ctx); err != nil {
		return Report{Enabled: true, Ready: false, Code: CodeSchemaNotReady}
	}
	if !validNodeBinary(p.config.NodePath) {
		return Report{Enabled: true, Ready: false, Code: CodeNodeNotReady}
	}
	if !validDSHPackage(p.config.DSHPackage) {
		return Report{Enabled: true, Ready: false, Code: CodeDSHPackageInvalid}
	}
	if !validBundle(p.config.BundleDir) {
		return Report{Enabled: true, Ready: false, Code: CodeBundleInvalid}
	}
	if !validPrivateHome(p.config.DSHHome) {
		return Report{Enabled: true, Ready: false, Code: CodeDSHHomeNotReady}
	}
	return Report{Enabled: true, Ready: true, Code: CodeReady}
}

func validNodeBinary(path string) bool {
	if !privateAbsolutePath(path) {
		return false
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	// On Unix a Node executable must carry an execute bit. Windows does not
	// expose POSIX mode bits reliably, so regular-file existence is checked.
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
		return false
	}
	return true
}

func validDSHPackage(packageDir string) bool {
	if !privateAbsolutePath(packageDir) {
		return false
	}
	contents, err := os.ReadFile(filepath.Join(packageDir, "package.json"))
	if err != nil {
		return false
	}
	var manifest struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(contents, &manifest); err != nil {
		return false
	}
	// Require the exact published package, not the desktop host alias accepted
	// by the worker version helper.
	if manifest.Name != "@deepseek-ai/dsh" || manifest.Version != assistantdsh.PinnedDSHVersion {
		return false
	}
	cli := filepath.Join(packageDir, "lib", "bin.js")
	info, err := os.Stat(cli)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	return assistantdsh.VerifyDSHVersion(cli) == nil
}

func validBundle(bundleDir string) bool {
	if !privateAbsolutePath(bundleDir) {
		return false
	}
	manifestBytes, err := os.ReadFile(filepath.Join(bundleDir, "package.json"))
	if err != nil {
		return false
	}
	var manifest struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return false
	}
	if manifest.Name != "@pezmax/dsh-study" || strings.TrimSpace(manifest.Version) == "" {
		return false
	}
	for _, required := range []string{
		"cordis.patch.yml",
		filepath.Join("skills", "subject-manager", "SKILL.md"),
	} {
		info, err := os.Stat(filepath.Join(bundleDir, required))
		if err != nil || !info.Mode().IsRegular() {
			return false
		}
	}
	entries, err := os.ReadDir(filepath.Join(bundleDir, "src"))
	if err != nil {
		return false
	}
	hasJS := false
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".js" {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			return false
		}
		hasJS = true
	}
	return hasJS
}

func validPrivateHome(home string) bool {
	if !privateAbsolutePath(home) {
		return false
	}
	info, err := os.Stat(home)
	if err != nil || !info.IsDir() {
		return false
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return false
	}
	// Writable check without leaking the path or leaving a probe file behind.
	file, err := os.CreateTemp(home, ".assistant-ready-*")
	if err != nil {
		return false
	}
	name := file.Name()
	closeErr := file.Close()
	removeErr := os.Remove(name)
	return closeErr == nil && removeErr == nil
}

func privateAbsolutePath(path string) bool {
	if path == "" || strings.ContainsAny(path, "\x00\r\n") {
		return false
	}
	return filepath.IsAbs(path)
}
