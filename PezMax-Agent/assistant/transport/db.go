// Package transport owns the standalone assistant's private database
// connection seam. It deliberately instantiates only GoAdmin's PostgreSQL
// configuration and never accepts a caller-selected SQL driver.
package transport

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/GoAdminGroup/go-admin/modules/config"
	"github.com/GoAdminGroup/go-admin/modules/db"
	_ "github.com/GoAdminGroup/go-admin/modules/db/drivers/postgres"

	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant"
)

var (
	ErrInvalidConfig = errors.New("assistant transport: invalid database config")
	ErrUnavailable   = errors.New("assistant transport: database unavailable")
	ErrSchema        = errors.New("assistant transport: private schema not ready")
)

// PostgresConfig has no Driver field on purpose: the standalone deployment may
// only use the assistant-private PostgreSQL role configured by ASSISTANT_DB_*.
// It is converted internally to GoAdmin's config.Database.
type PostgresConfig struct {
	Host     string
	Port     string
	Name     string
	User     string
	Password string
	SSLMode  string
}

// Database is the adapter surface consumed by assistant.Store, schema setup
// and the readiness probe. It delegates every SQL call to the real GoAdmin
// db.Connection instead of fabricating transactions or connection errors.
type Database interface {
	assistant.Connection
	Ping(ctx context.Context) error
	SchemaReady(ctx context.Context) error
	Close() error
}

// Connector opens an independent assistant-private database. Tests inject a
// fake Connector through the command startup seam without opening sockets.
type Connector interface {
	Connect(ctx context.Context) (Database, error)
}

type GoAdminOpener func(config.Database) (db.Connection, error)

type goAdminConnector struct {
	database config.Database
	opener   GoAdminOpener
}

// NewPostgresConnector validates and captures GoAdmin's config.Database. No
// connection is opened until Connect is called.
func NewPostgresConnector(cfg PostgresConfig) (Connector, error) {
	database, err := toGoAdminConfig(cfg)
	if err != nil {
		return nil, err
	}
	return newGoAdminConnector(database, nil), nil
}

func newGoAdminConnector(database config.Database, opener GoAdminOpener) *goAdminConnector {
	if opener == nil {
		opener = openGoAdminConnection
	}
	return &goAdminConnector{database: database, opener: opener}
}

// NewPostgresConnectorWithOpener is the narrow test seam for the real config
// conversion while avoiding any database socket in unit tests.
func NewPostgresConnectorWithOpener(cfg PostgresConfig, opener GoAdminOpener) (Connector, error) {
	if opener == nil {
		return nil, fmt.Errorf("%w: opener is required", ErrInvalidConfig)
	}
	database, err := toGoAdminConfig(cfg)
	if err != nil {
		return nil, err
	}
	return newGoAdminConnector(database, opener), nil
}

func toGoAdminConfig(cfg PostgresConfig) (config.Database, error) {
	if err := validatePostgresConfig(cfg); err != nil {
		return config.Database{}, err
	}
	return config.Database{
		Driver:          config.DriverPostgresql,
		Host:            strings.TrimSpace(cfg.Host),
		Port:            strings.TrimSpace(cfg.Port),
		User:            strings.TrimSpace(cfg.User),
		Pwd:             cfg.Password,
		Name:            strings.TrimSpace(cfg.Name),
		MaxIdleConns:    4,
		MaxOpenConns:    12,
		ConnMaxLifetime: time.Hour,
		ConnMaxIdleTime: 15 * time.Minute,
		Params:          map[string]string{"sslmode": normalizedSSLMode(cfg.SSLMode)},
	}, nil
}

func validatePostgresConfig(cfg PostgresConfig) error {
	for name, value := range map[string]string{
		"host": cfg.Host, "port": cfg.Port, "name": cfg.Name, "user": cfg.User,
	} {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" || strings.ContainsAny(trimmed, "\x00\r\n") || isPlaceholder(trimmed) {
			return fmt.Errorf("%w: %s is required", ErrInvalidConfig, name)
		}
	}
	// Never leak the secret value; placeholder/empty passwords fail closed.
	if strings.TrimSpace(cfg.Password) == "" || strings.ContainsAny(cfg.Password, "\x00\r\n") || isPlaceholder(strings.TrimSpace(cfg.Password)) {
		return fmt.Errorf("%w: password is required", ErrInvalidConfig)
	}
	port := strings.TrimSpace(cfg.Port)
	var parsed int
	if _, err := fmt.Sscanf(port, "%d", &parsed); err != nil || parsed < 1 || parsed > 65535 || fmt.Sprintf("%d", parsed) != port {
		return fmt.Errorf("%w: port is invalid", ErrInvalidConfig)
	}
	switch normalizedSSLMode(cfg.SSLMode) {
	case "disable", "allow", "prefer", "require", "verify-ca", "verify-full":
	default:
		return fmt.Errorf("%w: sslmode is not supported", ErrInvalidConfig)
	}
	return requireDedicatedDatabase(cfg.Name, cfg.User)
}

func requireDedicatedDatabase(name, user string) error {
	name = strings.ToLower(strings.TrimSpace(name))
	user = strings.ToLower(strings.TrimSpace(user))
	if !strings.HasPrefix(name, "assistant") || !strings.HasPrefix(user, "assistant") {
		return fmt.Errorf("%w: assistant database and role must be dedicated", ErrInvalidConfig)
	}
	return nil
}

func normalizedSSLMode(raw string) string {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return "disable"
	}
	return trimmed
}

func isPlaceholder(value string) bool {
	lower := strings.ToLower(value)
	if strings.HasPrefix(value, "<") && strings.HasSuffix(value, ">") {
		return true
	}
	for _, marker := range []string{"placeholder", "change-me", "changeme"} {
		if strings.HasPrefix(lower, marker) {
			return true
		}
	}
	return false
}

func openGoAdminConnection(databaseCfg config.Database) (connection db.Connection, err error) {
	// GoAdmin's InitDB pings the database and panics on failure; convert that
	// panic to a sanitized error without copying DSN or driver text.
	defer func() {
		if recovered := recover(); recovered != nil {
			connection = nil
			err = ErrUnavailable
		}
	}()
	if databaseCfg.Driver != config.DriverPostgresql {
		return nil, ErrInvalidConfig
	}
	connection = db.GetConnectionByDriver(config.DriverPostgresql).InitDB(map[string]config.Database{
		"default": databaseCfg,
	})
	if connection == nil || connection.GetDB("default") == nil {
		return nil, ErrUnavailable
	}
	return connection, nil
}

func (c *goAdminConnector) Connect(ctx context.Context) (Database, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, ErrUnavailable
	}
	connection, err := c.opener(c.database)
	if err != nil {
		// Keep transport errors sanitized: host/user/password and GoAdmin panic
		// payloads must never reach logs or HTTP responses.
		return nil, ErrUnavailable
	}
	if connection == nil {
		return nil, ErrUnavailable
	}
	if err := ctx.Err(); err != nil {
		_ = connection.Close()
		return nil, ErrUnavailable
	}
	return &GoAdminDatabase{connection: connection, database: c.database}, nil
}

// GoAdminDatabase adapts GoAdmin's db.Connection to assistant.Connection and
// adds only ping/schema-verification/close helpers for readiness. All SQL and
// transaction calls go straight to the real connection.
type GoAdminDatabase struct {
	connection db.Connection
	database   config.Database
}

var _ Database = (*GoAdminDatabase)(nil)
var _ assistant.Connection = (*GoAdminDatabase)(nil)

func (d *GoAdminDatabase) Query(query string, args ...any) ([]map[string]any, error) {
	if d == nil || d.connection == nil {
		return nil, ErrUnavailable
	}
	return d.connection.Query(query, args...)
}

func (d *GoAdminDatabase) Exec(query string, args ...any) (sql.Result, error) {
	if d == nil || d.connection == nil {
		return nil, ErrUnavailable
	}
	return d.connection.Exec(query, args...)
}

func (d *GoAdminDatabase) QueryWithTx(tx *sql.Tx, query string, args ...any) ([]map[string]any, error) {
	if d == nil || d.connection == nil {
		return nil, ErrUnavailable
	}
	return d.connection.QueryWithTx(tx, query, args...)
}

func (d *GoAdminDatabase) ExecWithTx(tx *sql.Tx, query string, args ...any) (sql.Result, error) {
	if d == nil || d.connection == nil {
		return nil, ErrUnavailable
	}
	return d.connection.ExecWithTx(tx, query, args...)
}

func (d *GoAdminDatabase) BeginTx() *sql.Tx {
	if d == nil || d.connection == nil {
		return nil
	}
	// Delegate to the real GoAdmin connection; do not fabricate an error or nil
	// transaction to hide a closed/unavailable database.
	return d.connection.BeginTx()
}

func (d *GoAdminDatabase) Ping(ctx context.Context) error {
	if d == nil || d.connection == nil {
		return ErrUnavailable
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ErrUnavailable
	}
	raw := d.connection.GetDB("default")
	if raw == nil {
		return ErrUnavailable
	}
	if err := raw.PingContext(ctx); err != nil {
		return ErrUnavailable
	}
	return verifyDedicatedConnection(ctx, d.connection, d.database)
}

func verifyDedicatedConnection(ctx context.Context, connection db.Connection, expected config.Database) error {
	if err := ctx.Err(); err != nil {
		return ErrUnavailable
	}
	rows, err := connection.Query("SELECT current_user AS username, current_database() AS dbname")
	if err != nil || len(rows) != 1 {
		return ErrUnavailable
	}
	name, user := "", ""
	if value, ok := rows[0]["dbname"].(string); ok {
		name = value
	} else if value, ok := rows[0]["dbname"].([]byte); ok {
		name = string(value)
	}
	if value, ok := rows[0]["username"].(string); ok {
		user = value
	} else if value, ok := rows[0]["username"].([]byte); ok {
		user = string(value)
	}
	if name != strings.TrimSpace(expected.Name) || user != strings.TrimSpace(expected.User) {
		return ErrInvalidConfig
	}
	return ctx.Err()
}

// SchemaReady checks every private table and the migrated workspace column.
// LIMIT 0 verifies object existence without reading owner data.
var schemaReadinessQueries = []string{
	`SELECT owner_id, issuer, subject FROM assistant_owner LIMIT 0`,
	`SELECT user_id, major, grade, subjects, goal, preferences, revision, updated_at FROM ptmj_assistant_profile LIMIT 0`,
	`SELECT id, user_id, title, workspace, state, version, generation, last_seq, active_request_id, active_generation, dsh_session_id, created_at, updated_at FROM ptmj_assistant_conversation LIMIT 0`,
	`SELECT conversation_id, request_id, user_id, input_digest, generation, accepted_version, state, created_at, updated_at FROM ptmj_assistant_request LIMIT 0`,
	`SELECT conversation_id, seq, source_event_id, kind, payload, generation, created_at FROM ptmj_assistant_event LIMIT 0`,
	`SELECT user_id, base_url, model, api_key_ciphertext, api_key_nonce, remember, major_preference, grade_preference, updated_at FROM ptmj_assistant_model LIMIT 0`,
}

func (d *GoAdminDatabase) SchemaReady(ctx context.Context) error {
	if d == nil || d.connection == nil {
		return ErrSchema
	}
	if ctx == nil {
		ctx = context.Background()
	}
	for _, query := range schemaReadinessQueries {
		if err := ctx.Err(); err != nil {
			return ErrSchema
		}
		if _, err := d.connection.Query(query); err != nil {
			return ErrSchema
		}
	}
	if err := ctx.Err(); err != nil {
		return ErrSchema
	}
	return nil
}

func (d *GoAdminDatabase) Close() error {
	if d == nil || d.connection == nil {
		return nil
	}
	errs := d.connection.Close()
	if len(errs) == 0 {
		return nil
	}
	for _, err := range errs {
		if err != nil {
			return ErrUnavailable
		}
	}
	return nil
}
