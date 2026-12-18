package assistant

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"strings"
	"sync"

	"github.com/mattn/go-sqlite3"
)

// txFixture wraps the repository's existing sqlite driver, rather than mock
// away its transaction lifecycle. Rollback restores the older in-memory fake;
// the real SQL engine independently proves the same operations were reverted.
type txFixture struct {
	owner     *fakeAssistantConn
	db        *sql.DB
	snapshot  fakeTxSnapshot
	commits   int
	rollbacks int
	activeTx  *sql.Tx
}

type fakeTxSnapshot struct {
	profiles      map[int64]map[string]any
	conversations map[string]map[string]any
	order         []string
	requests      map[string]map[string]any
	events        map[string][]map[string]any
	models        map[int64]map[string]any
}

var fixtureDrivers sync.Once
var fixtureConnections sync.Map

func (f *fakeAssistantConn) enableTxFixture() *txFixture {
	name := fmt.Sprintf("file:assistant-tx-%p?mode=memory&cache=shared&_txlock=immediate&_busy_timeout=5000", f)
	fixtureDrivers.Do(func() { sql.Register("pezmax-assistant-fixture", &fixtureDriver{}) })
	fixture := &txFixture{owner: f}
	fixtureConnections.Store(name, fixture)
	database, err := sql.Open("pezmax-assistant-fixture", name)
	if err != nil {
		panic(err)
	}
	database.SetMaxOpenConns(1)
	fixture.db = database
	f.txBackend = fixture
	for _, statement := range SchemaStatements() {
		if _, err := database.Exec(statement); err != nil {
			panic(fmt.Errorf("sqlite fixture schema: %w", err))
		}
	}
	return fixture
}

type fixtureDriver struct{}

func (*fixtureDriver) Open(name string) (driver.Conn, error) {
	base := &sqlite3.SQLiteDriver{}
	connection, err := base.Open(name)
	if err != nil {
		return nil, err
	}
	item, _ := fixtureConnections.Load(name)
	return &fixtureDriverConn{SQLiteConn: connection.(*sqlite3.SQLiteConn), fixture: item.(*txFixture)}, nil
}

type fixtureDriverConn struct {
	*sqlite3.SQLiteConn
	fixture *txFixture
}

func (connection *fixtureDriverConn) Begin() (driver.Tx, error) {
	inner, err := connection.SQLiteConn.Begin()
	if err != nil {
		return nil, err
	}
	innerFixture := connection.fixture
	innerFixture.owner.mu.Lock()
	innerFixture.snapshot = fakeTxSnapshot{
		profiles:      cloneRows(innerFixture.owner.profiles),
		conversations: cloneStringRows(innerFixture.owner.conversations),
		order:         append([]string(nil), innerFixture.owner.conversationOrder...),
		requests:      cloneStringRows(innerFixture.owner.requests),
		events:        cloneEvents(innerFixture.owner.events),
		models:        cloneRows(innerFixture.owner.models),
	}
	innerFixture.owner.mu.Unlock()
	return &fixtureTransaction{Tx: inner, fixture: innerFixture}, nil
}

// database/sql prefers driver.ConnBeginTx when it is present. Keep this
// fixture-only entrypoint on the same wrapper as Begin, or Commit/Rollback
// would bypass the connection's synchronization hooks.
func (connection *fixtureDriverConn) BeginTx(_ context.Context, _ driver.TxOptions) (driver.Tx, error) {
	return connection.Begin()
}

type fixtureTransaction struct {
	driver.Tx
	fixture *txFixture
	done    bool
}

func (tx *fixtureTransaction) Commit() error {
	if tx.done {
		return sql.ErrTxDone
	}
	tx.done = true
	err := tx.Tx.Commit()
	tx.fixture.owner.mu.Lock()
	if err == nil {
		tx.fixture.commits++
		tx.fixture.activeTx = nil
	} else {
		tx.fixture.activeTx = nil
		tx.fixture.restore()
	}
	tx.fixture.owner.mu.Unlock()
	return err
}

func (tx *fixtureTransaction) Rollback() error {
	if tx.done {
		return sql.ErrTxDone
	}
	tx.done = true
	err := tx.Tx.Rollback()
	tx.fixture.activeTx = nil
	tx.fixture.owner.mu.Lock()
	tx.fixture.restore()
	tx.fixture.owner.mu.Unlock()
	return err
}

func (fixture *txFixture) QueryWithTx(tx *sql.Tx, query string, args ...any) ([]map[string]any, error) {
	fixture.owner.mu.Lock()
	fixture.owner.recordLocked("QT:", query, args)
	fault := fixture.owner.checkFaultLocked(query)
	fixture.owner.mu.Unlock()
	if fault != nil {
		return nil, fault
	}
	result, err := tx.Query(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(query), "FOR UPDATE")), args...)
	if err != nil {
		return nil, err
	}
	defer result.Close()
	columns, err := result.Columns()
	if err != nil {
		return nil, err
	}
	var rows []map[string]any
	for result.Next() {
		values := make([]any, len(columns))
		for i := range values {
			values[i] = new(any)
		}
		if err := result.Scan(values...); err != nil {
			return nil, err
		}
		row := make(map[string]any, len(columns))
		for i, name := range columns {
			row[name] = *(values[i].(*any))
		}
		rows = append(rows, row)
	}
	return rows, result.Err()
}

func (fixture *txFixture) ExecWithTx(tx *sql.Tx, query string, args ...any) (sql.Result, error) {
	fixture.owner.mu.Lock()
	fixture.owner.recordLocked("ET:", query, args)
	fault := fixture.owner.checkFaultLocked(query)
	fixture.owner.mu.Unlock()
	if fault != nil {
		return nil, fault
	}
	return tx.Exec(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(query), "FOR UPDATE")), args...)
}

func (fixture *txFixture) restore() {
	fixture.rollbacks++
	fixture.owner.profiles = cloneRows(fixture.snapshot.profiles)
	fixture.owner.conversations = cloneStringRows(fixture.snapshot.conversations)
	fixture.owner.conversationOrder = append([]string(nil), fixture.snapshot.order...)
	fixture.owner.requests = cloneStringRows(fixture.snapshot.requests)
	fixture.owner.events = cloneEvents(fixture.snapshot.events)
	fixture.owner.models = cloneRows(fixture.snapshot.models)
}

func cloneRows(input map[int64]map[string]any) map[int64]map[string]any {
	result := make(map[int64]map[string]any, len(input))
	for key, row := range input {
		result[key] = rowCopy(row)
	}
	return result
}

func cloneStringRows(input map[string]map[string]any) map[string]map[string]any {
	result := make(map[string]map[string]any, len(input))
	for key, row := range input {
		result[key] = rowCopy(row)
	}
	return result
}

func cloneEvents(input map[string][]map[string]any) map[string][]map[string]any {
	result := make(map[string][]map[string]any, len(input))
	for conversationID, events := range input {
		for _, event := range events {
			result[conversationID] = append(result[conversationID], rowCopy(event))
		}
	}
	return result
}
