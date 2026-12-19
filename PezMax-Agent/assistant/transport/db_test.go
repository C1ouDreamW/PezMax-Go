package transport

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/GoAdminGroup/go-admin/modules/config"
	"github.com/GoAdminGroup/go-admin/modules/db"
)

type fakeGoAdminConnection struct {
	db.Connection
	queries  []string
	execs    []string
	txQuerys []string
	txExecs  []string
	beginTx  int
	closed   int
	queryErr error
	closeErr error
	name     string
	user     string
}

func (f *fakeGoAdminConnection) Query(query string, args ...any) ([]map[string]any, error) {
	f.queries = append(f.queries, query)
	if f.queryErr != nil {
		return nil, f.queryErr
	}
	if strings.Contains(query, "current_user") && f.name != "" && f.user != "" {
		return []map[string]any{{"dbname": f.name, "username": f.user}}, nil
	}
	return nil, nil
}

func TestPrivateDatabaseRequiresDedicatedRoleAndActualIdentity(t *testing.T) {
	if err := requireDedicatedDatabase("ptmj", "assistant_test"); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("business database must not be reused: %v", err)
	}
	if err := requireDedicatedDatabase("assistant_lab", "postgres"); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("shared privileged role must not be reused: %v", err)
	}
	if err := requireDedicatedDatabase("assistant_lab", "assistant_lab"); err != nil {
		t.Fatalf("dedicated lab database should be accepted: %v", err)
	}
	conn := &fakeGoAdminConnection{name: "assistant_lab", user: "assistant_lab"}
	cfg := config.Database{Name: "assistant_lab", User: "assistant_lab"}
	if err := verifyDedicatedConnection(context.Background(), conn, cfg); err != nil {
		t.Fatalf("matching private connection identity failed: %v", err)
	}
	conn.name = "ptmj"
	if err := verifyDedicatedConnection(context.Background(), conn, cfg); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("wrong database identity must fail closed: %v", err)
	}
}

func (f *fakeGoAdminConnection) Exec(query string, args ...any) (sql.Result, error) {
	f.execs = append(f.execs, query)
	return driverResult(1), nil
}

func (f *fakeGoAdminConnection) QueryWithTx(tx *sql.Tx, query string, args ...any) ([]map[string]any, error) {
	f.txQuerys = append(f.txQuerys, query)
	return nil, nil
}

func (f *fakeGoAdminConnection) ExecWithTx(tx *sql.Tx, query string, args ...any) (sql.Result, error) {
	f.txExecs = append(f.txExecs, query)
	return driverResult(2), nil
}

func (f *fakeGoAdminConnection) BeginTx() *sql.Tx {
	f.beginTx++
	return nil
}

func (f *fakeGoAdminConnection) GetDB(string) *sql.DB { return nil }

func (f *fakeGoAdminConnection) Close() []error {
	f.closed++
	if f.closeErr != nil {
		return []error{f.closeErr}
	}
	return nil
}

type driverResult int64

func (r driverResult) LastInsertId() (int64, error) { return 0, nil }
func (r driverResult) RowsAffected() (int64, error) { return int64(r), nil }

func validPostgres() PostgresConfig {
	return PostgresConfig{
		Host: "assistant-db.internal.example", Port: "5432", Name: "assistantd",
		User: "assistantd", Password: "fixture-db-password-not-real", SSLMode: "require",
	}
}

func TestPostgresConfigValidationFailsClosedWithoutLeakingSecrets(t *testing.T) {
	valid := validPostgres()
	if _, err := NewPostgresConnector(valid); err != nil {
		t.Fatalf("valid config: %v", err)
	}
	const secretMarker = "DB_PASSWORD_SECRET_MARKER_987"
	cases := []struct {
		name   string
		mutate func(*PostgresConfig)
	}{
		{"empty password", func(c *PostgresConfig) { c.Password = "   " }},
		{"placeholder password", func(c *PostgresConfig) { c.Password = "<placeholder-password>" }},
		{"password marker", func(c *PostgresConfig) { c.Password = "placeholder" + secretMarker }},
		{"empty host", func(c *PostgresConfig) { c.Host = "" }},
		{"placeholder user", func(c *PostgresConfig) { c.User = "<user>" }},
		{"bad port text", func(c *PostgresConfig) { c.Port = "not-a-port" }},
		{"port zero", func(c *PostgresConfig) { c.Port = "0" }},
		{"bad sslmode", func(c *PostgresConfig) { c.SSLMode = "any-driver" }},
		{"control char", func(c *PostgresConfig) { c.Host = "db\nhost" }},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			cfg := valid
			test.mutate(&cfg)
			_, err := NewPostgresConnector(cfg)
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("error = %v, want ErrInvalidConfig", err)
			}
			for _, forbidden := range []string{secretMarker, cfg.Password, valid.Password} {
				if forbidden != "" && strings.Contains(err.Error(), forbidden) {
					t.Fatalf("error leaked secret %q: %v", forbidden, err)
				}
			}
		})
	}
}

func TestPostgresConnectorUsesFixedGoAdminPostgresConfigAndInjectsOpener(t *testing.T) {
	cfg := validPostgres()
	opened := 0
	var captured config.Database
	connector, err := NewPostgresConnectorWithOpener(cfg, func(database config.Database) (db.Connection, error) {
		opened++
		captured = database
		return &fakeGoAdminConnection{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if opened != 0 {
		t.Fatal("constructor opened database eagerly")
	}
	database, err := connector.Connect(context.Background())
	if err != nil || database == nil {
		t.Fatalf("Connect: %v", err)
	}
	if opened != 1 || captured.Driver != config.DriverPostgresql || captured.Host != cfg.Host ||
		captured.Port != cfg.Port || captured.User != cfg.User || captured.Pwd != cfg.Password ||
		captured.Name != cfg.Name || captured.Params["sslmode"] != cfg.SSLMode || captured.Dsn != "" {
		t.Fatalf("GoAdmin config = %#v opened=%d", captured, opened)
	}
}

func TestGoAdminDatabaseDelegatesQueriesTransactionsAndSanitizesErrors(t *testing.T) {
	cfg := validPostgres()
	fake := &fakeGoAdminConnection{}
	connector, err := NewPostgresConnectorWithOpener(cfg, func(config.Database) (db.Connection, error) { return fake, nil })
	if err != nil {
		t.Fatal(err)
	}
	database, err := connector.Connect(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	if _, err := database.Query("SELECT 1 WHERE a = ?", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec("UPDATE x SET a = ?", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := database.QueryWithTx(nil, "SELECT 2 WHERE a = ?", 2); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecWithTx(nil, "UPDATE y SET a = ?", 2); err != nil {
		t.Fatal(err)
	}
	_ = database.BeginTx()
	if len(fake.queries) < 1 || len(fake.execs) != 1 || len(fake.txQuerys) != 1 || len(fake.txExecs) != 1 || fake.beginTx != 1 {
		t.Fatalf("delegation counts queries=%#v execs=%#v txq=%#v txe=%#v begin=%d", fake.queries, fake.execs, fake.txQuerys, fake.txExecs, fake.beginTx)
	}

	// Ping uses the real GoAdmin *sql.DB handle; absent handle is unavailable.
	if err := database.Ping(context.Background()); err == nil {
		t.Fatal("nil sql.DB must fail Ping")
	}

	if err := database.SchemaReady(context.Background()); err != nil {
		t.Fatalf("SchemaReady: %v", err)
	}
	start := len(fake.queries)
	if start < 6 || !strings.Contains(fake.queries[len(fake.queries)-1], "ptmj_assistant_model") {
		t.Fatalf("schema readiness queries = %#v", fake.queries)
	}
	fake.queryErr = errors.New("relation missing secret SQL")
	if err := database.SchemaReady(context.Background()); !errors.Is(err, ErrSchema) {
		t.Fatalf("missing schema error = %v", err)
	}
	if strings.Contains(ErrSchema.Error(), "relation") || strings.Contains(ErrSchema.Error(), "SQL") {
		t.Fatalf("schema error leaked details: %v", ErrSchema)
	}
	if err := database.Close(); err != nil || fake.closed != 1 {
		t.Fatalf("Close err=%v closed=%d", err, fake.closed)
	}

	// Opener failures never copy DSN/password into transport errors.
	const password = "fixture-secret-must-not-leak"
	badCfg := cfg
	badCfg.Password = password
	failing, err := NewPostgresConnectorWithOpener(badCfg, func(config.Database) (db.Connection, error) {
		return nil, errors.New("dial failed for password " + password)
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := failing.Connect(context.Background()); !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), password) {
		t.Fatalf("sanitized connect error = %v", err)
	}
}
