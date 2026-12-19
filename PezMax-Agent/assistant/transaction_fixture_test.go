package assistant

import (
	"database/sql"
)

// txFixture keeps transactional state entirely in memory. Store mutations
// execute against the fake maps while the transaction is active; commit keeps
// the mutated maps, rollback restores a deep snapshot captured at BeginTx.
// transaction.go routes commit/rollback through transactionHooks for this
// fake so no SQL driver dependency is needed in tests.
type txFixture struct {
	owner     *fakeAssistantConn
	snapshot  fakeTxSnapshot
	commits   int
	rollbacks int
	activeTx  *sql.Tx
}

type fakeTxSnapshot struct {
	owners        map[int64]map[string]any
	profiles      map[int64]map[string]any
	conversations map[string]map[string]any
	order         []string
	requests      map[string]map[string]any
	events        map[string][]map[string]any
	models        map[int64]map[string]any
}

func (f *fakeAssistantConn) enableTxFixture() *txFixture {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.txBackend != nil {
		return f.txBackend
	}
	fixture := &txFixture{owner: f}
	f.txBackend = fixture
	return fixture
}

func (f *fakeAssistantConn) BeginTx() *sql.Tx {
	fixture := f.enableTxFixture()
	f.mu.Lock()
	defer f.mu.Unlock()
	fixture.snapshot = fakeTxSnapshot{
		owners:        cloneRows(f.owners),
		profiles:      cloneRows(f.profiles),
		conversations: cloneStringRows(f.conversations),
		order:         append([]string(nil), f.conversationOrder...),
		requests:      cloneStringRows(f.requests),
		events:        cloneEvents(f.events),
		models:        cloneRows(f.models),
	}
	// transactionConnection only passes the tx token to QueryWithTx/ExecWithTx;
	// a zero sql.Tx is a sufficient non-nil marker because the hooks intercept
	// commit and rollback before database/sql touches it.
	tx := new(sql.Tx)
	fixture.activeTx = tx
	return tx
}

func (f *fakeAssistantConn) QueryWithTx(tx *sql.Tx, query string, args ...any) ([]map[string]any, error) {
	return f.Query(query, args...)
}

func (f *fakeAssistantConn) ExecWithTx(tx *sql.Tx, query string, args ...any) (sql.Result, error) {
	return f.Exec(query, args...)
}

func (f *fakeAssistantConn) commitStoreTransaction(tx *sql.Tx) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	fixture := f.txBackend
	if fixture == nil || fixture.activeTx != tx {
		return sql.ErrTxDone
	}
	fixture.commits++
	fixture.activeTx = nil
	return nil
}

func (f *fakeAssistantConn) rollbackStoreTransaction(tx *sql.Tx) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fixture := f.txBackend
	if fixture == nil || fixture.activeTx != tx {
		return
	}
	fixture.activeTx = nil
	fixture.restoreLocked()
}

func (fixture *txFixture) restoreLocked() {
	fixture.rollbacks++
	fixture.owner.owners = cloneRows(fixture.snapshot.owners)
	fixture.owner.profiles = cloneRows(fixture.snapshot.profiles)
	fixture.owner.conversations = cloneStringRows(fixture.snapshot.conversations)
	fixture.owner.conversationOrder = append([]string(nil), fixture.snapshot.order...)
	fixture.owner.requests = cloneStringRows(fixture.snapshot.requests)
	fixture.owner.events = cloneEvents(fixture.snapshot.events)
	fixture.owner.models = cloneRows(fixture.snapshot.models)
}

func cloneRows(input map[int64]map[string]any) map[int64]map[string]any {
	cloned := make(map[int64]map[string]any, len(input))
	for key, row := range input {
		cloned[key] = rowCopy(row)
	}
	return cloned
}

func cloneStringRows(input map[string]map[string]any) map[string]map[string]any {
	cloned := make(map[string]map[string]any, len(input))
	for key, row := range input {
		cloned[key] = rowCopy(row)
	}
	return cloned
}

func cloneEvents(input map[string][]map[string]any) map[string][]map[string]any {
	cloned := make(map[string][]map[string]any, len(input))
	for conversationID, events := range input {
		for _, event := range events {
			cloned[conversationID] = append(cloned[conversationID], rowCopy(event))
		}
	}
	return cloned
}
