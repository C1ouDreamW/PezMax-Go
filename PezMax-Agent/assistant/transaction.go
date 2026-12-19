package assistant

import (
	"context"
	"database/sql"
	"fmt"
)

// transactionConnection routes a shallow Store copy through one real SQL tx.
// Store.mu remains held by the caller, so data fields and its SQL view belong
// to the same generation; the original Store is never mutated.
type transactionConnection struct {
	Connection
	tx *sql.Tx
}

// transactionHooks is an optional test-fake seam. Real db.Connection values do
// not implement it and always use database/sql commit/rollback; the in-memory
// fake uses it to restore snapshots without requiring a SQL driver dependency.
type transactionHooks interface {
	commitStoreTransaction(*sql.Tx) error
	rollbackStoreTransaction(*sql.Tx)
}

func (c transactionConnection) Query(query string, args ...interface{}) ([]map[string]interface{}, error) {
	return c.Connection.QueryWithTx(c.tx, query, args...)
}

func (c transactionConnection) Exec(query string, args ...interface{}) (sql.Result, error) {
	return c.Connection.ExecWithTx(c.tx, query, args...)
}

// runStoreTransaction keeps request registration, public events and state
// transition in one commit. Compensation outside a transaction cannot repair
// an abandoned writer if the process dies between those statements.
func runStoreTransaction[T any](store *Store, apply func(*Store) (T, error)) (T, error) {
	return runStoreTransactionContext(context.Background(), store, apply)
}

func runStoreTransactionContext[T any](ctx context.Context, store *Store, apply func(*Store) (T, error)) (result T, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	tx := store.conn.BeginTx()
	if tx == nil {
		return result, fmt.Errorf("assistant: begin transaction failed")
	}
	// Select fields explicitly. Cloning a used sync.Mutex also copies its
	// wait/notification state and corrupts the surrounding control plane.
	bound := &Store{
		conn:  transactionConnection{Connection: store.conn, tx: tx},
		clock: store.clock, random: store.random, allowLoopback: store.allowLoopback,
		memoryKeys: store.memoryKeys,
	}
	commitTx := func() error { return tx.Commit() }
	rollbackTx := func() { _ = tx.Rollback() }
	if hooks, ok := store.conn.(transactionHooks); ok {
		commitTx = func() error { return hooks.commitStoreTransaction(tx) }
		rollbackTx = func() { hooks.rollbackStoreTransaction(tx) }
	}
	committed := false
	defer func() {
		if !committed {
			rollbackTx()
		}
	}()
	if err = ctx.Err(); err != nil {
		return result, fmt.Errorf("assistant transaction canceled: %w", err)
	}
	result, err = apply(bound)
	if err != nil {
		return result, err
	}
	if err = ctx.Err(); err != nil {
		return result, fmt.Errorf("assistant transaction canceled: %w", err)
	}
	if err = commitTx(); err != nil {
		return result, fmt.Errorf("assistant transaction commit: %w", err)
	}
	committed = true
	return result, nil
}

func runStoreTransaction2[A, B any](store *Store, apply func(*Store) (A, B, error)) (A, B, error) {
	type pair struct {
		first  A
		second B
	}
	result, err := runStoreTransaction(store, func(bound *Store) (pair, error) {
		first, second, err := apply(bound)
		return pair{first: first, second: second}, err
	})
	return result.first, result.second, err
}

func (s *Store) loadConversationForUpdate(ownerID int64, conversationID string) (conversationRecord, error) {
	if err := validateOpaqueID(conversationID, 64, "conversation id"); err != nil {
		return conversationRecord{}, err
	}
	rows, err := s.conn.Query(`SELECT id, title, workspace, state, version, generation, last_seq,
		active_request_id, active_generation, updated_at
		FROM ptmj_assistant_conversation WHERE id = ? AND user_id = ? FOR UPDATE`,
		conversationID, ownerID)
	if err != nil {
		return conversationRecord{}, fmt.Errorf("lock assistant conversation: %w", err)
	}
	if len(rows) == 0 {
		return conversationRecord{}, ErrNotFound
	}
	row := rows[0]
	return conversationRecord{
		Conversation: Conversation{
			ID: scanString(row, "id"), Title: scanString(row, "title"), Workspace: scanString(row, "workspace"), State: scanString(row, "state"),
			Version: scanInt64(row, "version"), Generation: scanInt64(row, "generation"),
			LastSeq: scanInt64(row, "last_seq"), ActiveRequestID: scanNullableString(row, "active_request_id"),
			UpdatedAt: scanString(row, "updated_at"),
		},
		ActiveGeneration: scanInt64(row, "active_generation"),
	}, nil
}
