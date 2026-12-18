package assistant

import (
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/GoAdminGroup/go-admin/modules/db"
	_ "github.com/mattn/go-sqlite3"
)

// workspaceSQLiteProxy supplies db.Connection's Query result shape over a real
// SQLite database; all other embedded methods remain irrelevant to this test.
type workspaceSQLiteProxy struct {
	*sql.DB
	db.Connection
}

func (p *workspaceSQLiteProxy) Name() string   { return db.DriverSqlite }
func (p *workspaceSQLiteProxy) Close() []error { return []error{p.DB.Close()} }
func (p *workspaceSQLiteProxy) BeginTx() *sql.Tx {
	tx, err := p.DB.Begin()
	if err != nil {
		panic(err)
	}
	return tx
}

func (p *workspaceSQLiteProxy) Exec(query string, args ...interface{}) (sql.Result, error) {
	return p.DB.Exec(query, args...)
}

func (p *workspaceSQLiteProxy) Query(query string, args ...interface{}) ([]map[string]interface{}, error) {
	rows, err := p.DB.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	all := make([]map[string]interface{}, 0)
	for rows.Next() {
		values := make([]interface{}, len(columns))
		destinations := make([]interface{}, len(columns))
		for index := range values {
			destinations[index] = &values[index]
		}
		if err := rows.Scan(destinations...); err != nil {
			return nil, err
		}
		row := make(map[string]interface{}, len(columns))
		for index, column := range columns {
			row[column] = values[index]
		}
		all = append(all, row)
	}
	return all, rows.Err()
}

func TestSQLiteWorkspaceMigrationAddsMissingColumnAndIsIdempotent(t *testing.T) {
	database, err := sql.Open("sqlite3", fmt.Sprintf("file:assistant-workspace-%d?mode=memory&cache=shared", time.Now().UnixNano()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Error(err)
		}
	})
	_, err = database.Exec(`CREATE TABLE ptmj_assistant_conversation (
		id varchar(64) PRIMARY KEY,
		user_id bigint NOT NULL,
		title varchar(120) NOT NULL DEFAULT '新会话',
		state varchar(16) NOT NULL DEFAULT 'idle',
		version bigint NOT NULL DEFAULT 1,
		generation bigint NOT NULL DEFAULT 0,
		last_seq bigint NOT NULL DEFAULT 0,
		active_request_id varchar(128),
		active_generation bigint,
		dsh_session_id varchar(64) NOT NULL DEFAULT '',
		created_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`)
	if err != nil {
		t.Fatal(err)
	}

	conn := &workspaceSQLiteProxy{DB: database}
	for attempt := 0; attempt < 2; attempt++ {
		if err := EnsureSchema(conn); err != nil {
			t.Fatalf("EnsureSchema attempt %d: %v", attempt+1, err)
		}
		rows, err := database.Query("SELECT workspace FROM ptmj_assistant_conversation LIMIT 0")
		if err != nil {
			t.Fatalf("workspace is unavailable after migration: %v", err)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
