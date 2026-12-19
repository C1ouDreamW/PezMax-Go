package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant"
	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant/identity"
	aruntime "github.com/PezMax/PezMax-Go/PezMax-Agent/assistant/runtime"
	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant/transport"
)

type cmdFakeResult struct{}

func (cmdFakeResult) LastInsertId() (int64, error) { return 0, nil }
func (cmdFakeResult) RowsAffected() (int64, error) { return 1, nil }

type cmdFakeDB struct {
	execErr   error
	queryErr  error
	pingErr   error
	schemaErr error
	execs     int
	queries   int
	closed    int
	order     *[]string
}

func (f *cmdFakeDB) Query(string, ...any) ([]map[string]any, error) {
	f.queries++
	if f.queryErr != nil {
		return nil, f.queryErr
	}
	return nil, nil
}

func (f *cmdFakeDB) Exec(string, ...any) (sql.Result, error) {
	f.execs++
	if f.execErr != nil {
		return nil, f.execErr
	}
	return cmdFakeResult{}, nil
}

func (f *cmdFakeDB) QueryWithTx(*sql.Tx, string, ...any) ([]map[string]any, error) {
	return nil, nil
}

func (f *cmdFakeDB) ExecWithTx(*sql.Tx, string, ...any) (sql.Result, error) {
	return cmdFakeResult{}, nil
}

func (f *cmdFakeDB) BeginTx() *sql.Tx { return nil }

func (f *cmdFakeDB) Ping(context.Context) error {
	if f.pingErr != nil {
		return f.pingErr
	}
	return nil
}

func (f *cmdFakeDB) SchemaReady(context.Context) error {
	if f.schemaErr != nil {
		return f.schemaErr
	}
	return nil
}

func (f *cmdFakeDB) Close() error {
	f.closed++
	if f.order != nil {
		*f.order = append(*f.order, "db-close")
	}
	return nil
}

type cmdFakeConnector struct {
	db       transport.Database
	err      error
	connects int
}

func (c *cmdFakeConnector) Connect(context.Context) (transport.Database, error) {
	c.connects++
	if c.err != nil {
		return nil, c.err
	}
	return c.db, nil
}

func writeCmdFixtureFile(t *testing.T, path string, mode os.FileMode, contents string) {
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

func enabledEnvWithFixtures(t *testing.T) map[string]string {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "dsh-home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(home, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	pkg := filepath.Join(root, "dsh-pkg")
	writeCmdFixtureFile(t, filepath.Join(pkg, "package.json"), 0o600,
		`{"name":"@deepseek-ai/dsh","version":"`+assistantDSHVersion+`"}`)
	writeCmdFixtureFile(t, filepath.Join(pkg, "lib", "bin.js"), 0o600, "// fixture cli")
	bundle := filepath.Join(root, "bundle")
	writeCmdFixtureFile(t, filepath.Join(bundle, "package.json"), 0o600, `{"name":"@pezmax/dsh-study","version":"0.1.0"}`)
	writeCmdFixtureFile(t, filepath.Join(bundle, "cordis.patch.yml"), 0o600, "- insert: []")
	writeCmdFixtureFile(t, filepath.Join(bundle, "src", "plugin.js"), 0o600, "export const study = true;")
	writeCmdFixtureFile(t, filepath.Join(bundle, "skills", "assistant", "SKILL.md"), 0o600, "---\nname: assistant\n---\nfixture")
	// The probe requires skills/subject-manager/SKILL.md (from health.go).
	writeCmdFixtureFile(t, filepath.Join(bundle, "skills", "subject-manager", "SKILL.md"), 0o600, "---\nname: subject-manager\n---\nfixture")
	node := filepath.Join(root, "node-fixture")
	writeCmdFixtureFile(t, node, 0o700, "fixture node binary marker")
	env := map[string]string{
		"ASSISTANT_ENABLED":           "true",
		"ASSISTANT_LISTEN_ADDR":       "127.0.0.1:9034",
		"ASSISTANT_PLATFORM_BASE_URL": "https://platform.example.test/api/",
		"ASSISTANT_DB_HOST":           "assistant-db.example.test",
		"ASSISTANT_DB_PORT":           "5432",
		"ASSISTANT_DB_NAME":           "assistantd",
		"ASSISTANT_DB_USER":           "assistantd",
		"ASSISTANT_DB_PASSWORD":       "fixture-db-password-not-real",
		"ASSISTANT_DB_SSLMODE":        "require",
		"ASSISTANT_DSH_HOME":          home,
		"ASSISTANT_BUNDLE_DIR":        bundle,
		"ASSISTANT_DSH_PACKAGE":       pkg,
		"ASSISTANT_NODE_BIN":          node,
		"ASSISTANT_MODEL_MASTER_KEY":  strings.Repeat("ab", 32),
	}
	return env
}

const assistantDSHVersion = "0.3.0-rc.4"

func getHealth(t *testing.T, url string) (int, []byte) {
	t.Helper()
	client := &http.Client{Timeout: 2 * time.Second}
	var lastErr error
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		resp, err := client.Get(url)
		if err == nil {
			defer resp.Body.Close()
			body, readErr := io.ReadAll(resp.Body)
			if readErr != nil {
				t.Fatalf("read %s: %v", url, readErr)
			}
			return resp.StatusCode, body
		}
		lastErr = err
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("GET %s did not become reachable: %v", url, lastErr)
	return 0, nil
}

func TestRunEnabledServesHealthReadyzAndClosesRuntimeBeforeDatabase(t *testing.T) {
	env := enabledEnvWithFixtures(t)
	key := env["ASSISTANT_MODEL_MASTER_KEY"]
	var order []string
	db := &cmdFakeDB{order: &order}
	connector := &cmdFakeConnector{db: db}
	deps := defaultDependencies()
	deps.lookup = lookupMap(env)
	injected := map[string]string{}
	deps.setenv = func(name, value string) error {
		injected[name] = value
		return nil
	}
	var constructedDB transport.PostgresConfig
	deps.newConnector = func(cfg transport.PostgresConfig) (transport.Connector, error) {
		constructedDB = cfg
		return connector, nil
	}
	var runnerClosed int
	runnerCalls := 0
	deps.newRunner = func(store aruntime.WorkerStore, cfg aruntime.Config) (assistant.Runner, func(), error) {
		runnerCalls++
		runner, closeFn, err := aruntime.New(store, cfg)
		if err != nil {
			return nil, nil, err
		}
		return runner, func() {
			order = append(order, "runner-close")
			runnerClosed++
			closeFn()
		}, nil
	}
	listening := make(chan string, 1)
	listenCalls := 0
	deps.listen = func(network, address string) (net.Listener, error) {
		listenCalls++
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		listening <- listener.Addr().String()
		return listener, nil
	}
	probeCalls := 0
	deps.newProbe = func(cfg aruntime.ProbeConfig) aruntime.Checker {
		probeCalls++
		if !cfg.Enabled {
			t.Error("enabled run created disabled probe")
		}
		return aruntime.NewProbe(cfg)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- runWithDependencies(ctx, deps) }()
	var addr string
	select {
	case addr = <-listening:
	case <-time.After(3 * time.Second):
		t.Fatal("enabled run did not create listener")
	}
	baseURL := "http://" + addr
	status, body := getHealth(t, baseURL+"/healthz")
	if status != http.StatusOK || !strings.Contains(string(body), `"alive":true`) {
		t.Fatalf("healthz status=%d body=%s", status, string(body))
	}
	status, body = getHealth(t, baseURL+"/readyz")
	var report aruntime.Report
	if err := json.Unmarshal(body, &report); err != nil {
		t.Fatalf("decode readyz: %v body=%s", err, string(body))
	}
	if status != http.StatusOK || !report.ReadyStatus() || report.Code != aruntime.CodeReady {
		t.Fatalf("readyz status=%d report=%#v body=%s", status, report, string(body))
	}
	select {
	case err := <-done:
		t.Fatalf("run returned before shutdown context cancellation: %v", err)
	default:
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run shutdown error: %v", err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("run did not stop after context cancellation")
	}

	if connector.connects != 1 || constructedDB.Host != env["ASSISTANT_DB_HOST"] || constructedDB.Password != env["ASSISTANT_DB_PASSWORD"] ||
		runnerCalls != 1 || probeCalls != 1 || listenCalls != 1 || db.execs < 6 || db.queries < 1 {
		t.Fatalf("dependency calls connector=%d cfg=%#v runner=%d probe=%d listen=%d db=%#v", connector.connects, constructedDB, runnerCalls, probeCalls, listenCalls, db)
	}
	if injected["PEZMAX_ASSISTANT_MASTER_KEY"] != key || len(injected) != 1 {
		t.Fatalf("master key bridge injection = %#v", injected)
	}
	if runnerClosed != 1 || db.closed != 1 || len(order) != 2 || order[0] != "runner-close" || order[1] != "db-close" {
		t.Fatalf("shutdown close order=%v runnerClosed=%d dbClosed=%d", order, runnerClosed, db.closed)
	}
	if strings.Contains(env["ASSISTANT_MODEL_MASTER_KEY"], "PLACEHOLDER") {
		t.Fatal("fixture key unexpectedly placeholder")
	}
}

func TestRunDisabledServesHealthOnlyWithoutOpeningDependencies(t *testing.T) {
	env := map[string]string{"ASSISTANT_ENABLED": "false", "ASSISTANT_LISTEN_ADDR": "127.0.0.1:9034"}
	deps := defaultDependencies()
	deps.lookup = lookupMap(env)
	setCalls := 0
	deps.setenv = func(name, value string) error {
		setCalls++
		return nil
	}
	connectorCalls := 0
	deps.newConnector = func(transport.PostgresConfig) (transport.Connector, error) {
		connectorCalls++
		return nil, errors.New("must not open DB")
	}
	resolverCalls := 0
	deps.newResolver = func(identity.PlatformConfig) (assistant.IdentityResolver, error) {
		resolverCalls++
		return nil, errors.New("must not build resolver")
	}
	runnerCalls := 0
	deps.newRunner = func(aruntime.WorkerStore, aruntime.Config) (assistant.Runner, func(), error) {
		runnerCalls++
		return nil, nil, errors.New("must not start runtime")
	}
	probeCalls := 0
	deps.newProbe = func(cfg aruntime.ProbeConfig) aruntime.Checker {
		probeCalls++
		return aruntime.NewProbe(cfg)
	}
	listening := make(chan string, 1)
	listenCalls := 0
	deps.listen = func(network, address string) (net.Listener, error) {
		listenCalls++
		if address != "127.0.0.1:9034" {
			t.Errorf("disabled listen address = %q", address)
		}
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		listening <- listener.Addr().String()
		return listener, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- runWithDependencies(ctx, deps) }()
	var addr string
	select {
	case addr = <-listening:
	case <-time.After(3 * time.Second):
		t.Fatal("disabled run did not create listener")
	}
	baseURL := "http://" + addr
	status, body := getHealth(t, baseURL+"/healthz")
	if status != http.StatusOK || !strings.Contains(string(body), `"alive":true`) {
		t.Fatalf("healthz status=%d body=%s", status, string(body))
	}
	status, body = getHealth(t, baseURL+"/readyz")
	var report aruntime.Report
	if err := json.Unmarshal(body, &report); err != nil {
		t.Fatalf("decode readyz: %v body=%s", err, string(body))
	}
	if status != http.StatusServiceUnavailable || report.Enabled || report.Ready || report.ReadyStatus() || report.Code != aruntime.CodeDisabled {
		t.Fatalf("disabled readyz status=%d report=%#v", status, report)
	}
	select {
	case err := <-done:
		t.Fatalf("disabled run returned before cancel: %v", err)
	default:
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("disabled run shutdown error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("disabled run did not stop")
	}
	if connectorCalls != 0 || resolverCalls != 0 || runnerCalls != 0 || probeCalls != 0 || setCalls != 0 || listenCalls != 1 {
		t.Fatalf("disabled dependency calls connector=%d resolver=%d runner=%d probe=%d setenv=%d listen=%d", connectorCalls, resolverCalls, runnerCalls, probeCalls, setCalls, listenCalls)
	}
}

func TestRunStartupFailuresAreSanitizedAndCloseOpenedResources(t *testing.T) {
	const marker = "STARTUP_SECRET_MARKER_456789"
	env := enabledEnvWithFixtures(t)
	env["ASSISTANT_DB_PASSWORD"] = "fixture-" + marker

	cases := []struct {
		name       string
		mutate     func(*dependencies, *cmdFakeDB, *int)
		wantErr    error
		wantClose  bool
		wantRunner bool
	}{
		{
			name: "connector constructor failure",
			mutate: func(deps *dependencies, _ *cmdFakeDB, _ *int) {
				deps.newConnector = func(transport.PostgresConfig) (transport.Connector, error) {
					return nil, errors.New("constructor diagnostic " + marker)
				}
			},
			wantErr: errStartupDatabase,
		},
		{
			name: "connect failure",
			mutate: func(deps *dependencies, _ *cmdFakeDB, _ *int) {
				deps.newConnector = func(transport.PostgresConfig) (transport.Connector, error) {
					return &cmdFakeConnector{err: errors.New("dial error " + marker)}, nil
				}
			},
			wantErr: errStartupDatabase,
		},
		{
			name: "schema failure closes database",
			mutate: func(deps *dependencies, db *cmdFakeDB, _ *int) {
				db.execErr = errors.New("schema SQL error " + marker)
				deps.newConnector = func(transport.PostgresConfig) (transport.Connector, error) {
					return &cmdFakeConnector{db: db}, nil
				}
			},
			wantErr: errStartupSchema, wantClose: true,
		},
		{
			name: "resolver failure closes database",
			mutate: func(deps *dependencies, db *cmdFakeDB, _ *int) {
				deps.newConnector = func(transport.PostgresConfig) (transport.Connector, error) {
					return &cmdFakeConnector{db: db}, nil
				}
				deps.newResolver = func(identity.PlatformConfig) (assistant.IdentityResolver, error) {
					return nil, errors.New("resolver detail " + marker)
				}
			},
			wantErr: errStartupPlatform, wantClose: true,
		},
		{
			name: "runtime failure closes database",
			mutate: func(deps *dependencies, db *cmdFakeDB, _ *int) {
				deps.newConnector = func(transport.PostgresConfig) (transport.Connector, error) {
					return &cmdFakeConnector{db: db}, nil
				}
				deps.newRunner = func(aruntime.WorkerStore, aruntime.Config) (assistant.Runner, func(), error) {
					return nil, nil, errors.New("runtime detail " + marker)
				}
			},
			wantErr: errStartupRuntime, wantClose: true,
		},
		{
			name: "listener failure closes runner and database",
			mutate: func(deps *dependencies, db *cmdFakeDB, runnerClosed *int) {
				deps.newConnector = func(transport.PostgresConfig) (transport.Connector, error) {
					return &cmdFakeConnector{db: db}, nil
				}
				deps.newRunner = func(store aruntime.WorkerStore, cfg aruntime.Config) (assistant.Runner, func(), error) {
					runner, closeFn, err := aruntime.New(store, cfg)
					if err != nil {
						return nil, nil, err
					}
					return runner, func() {
						(*runnerClosed)++
						closeFn()
					}, nil
				}
				deps.listen = func(string, string) (net.Listener, error) {
					return nil, errors.New("listen detail " + marker)
				}
			},
			wantErr: errStartupListen, wantClose: true, wantRunner: true,
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			db := &cmdFakeDB{}
			runnerClosed := 0
			deps := defaultDependencies()
			deps.lookup = lookupMap(env)
			deps.setenv = func(string, string) error { return nil }
			test.mutate(&deps, db, &runnerClosed)
			err := runWithDependencies(context.Background(), deps)
			if !errors.Is(err, test.wantErr) {
				t.Fatalf("run error = %v, want %v", err, test.wantErr)
			}
			if strings.Contains(err.Error(), marker) {
				t.Fatalf("startup error leaked diagnostic/secret: %v", err)
			}
			if test.wantClose && db.closed != 1 {
				t.Fatalf("database not closed once: %d", db.closed)
			}
			if test.wantRunner && runnerClosed != 1 {
				t.Fatalf("runner not closed once: %d", runnerClosed)
			}
		})
	}
}
