package assistant

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
)

func TestBeginTurnRollsBackRequestEventsAndLeaseTogether(t *testing.T) {
	conn := newFakeConn()
	fixture := conn.enableTxFixture()
	store := mustStore(t, conn)
	conversation, err := store.CreateConversation(7, "事务回归")
	if err != nil {
		t.Fatal(err)
	}
	input := TurnRequest{RequestID: "tx-retry", BaseVersion: 1, Text: "验证整体回滚"}
	conn.addFault("SET state = 'running'", errors.New("lease apply failed"))
	if _, err := store.BeginTurn(7, conversation.ID, input); err == nil || !strings.Contains(err.Error(), "lease apply failed") {
		t.Fatalf("expected lease apply failure, got %s", err)
	}
	if fixture.rollbacks == 0 {
		t.Fatal("failed lease must roll back")
	}
	row := conn.conversations[conversation.ID]
	if version, lastSeq := scanInt64(row, "version"), scanInt64(row, "last_seq"); version != 1 || lastSeq != 0 {
		t.Fatalf("rollback left partial conversation state: version=%d lastSeq=%d", version, lastSeq)
	}
	if len(conn.requests) != 0 || len(conn.events) != 0 {
		t.Fatalf("partial rows survived rollback: requests=%d events=%d", len(conn.requests), len(conn.events))
	}
	conn.clearFaults()
	accepted, err := store.BeginTurn(7, conversation.ID, input)
	if err != nil || accepted.Replayed || accepted.Generation != 1 {
		t.Fatalf("retry after rollback must acquire a fresh first generation: %#v %v", accepted, err)
	}
	current, _ := store.GetConversation(7, conversation.ID)
	if current.State != ConversationStateRunning || current.Version != 2 {
		t.Fatalf("retry did not commit lease: %#v", current)
	}
}

type noTransactionConn struct {
	queryCalled bool
}

func (*noTransactionConn) BeginTx() *sql.Tx { return nil }
func (*noTransactionConn) Exec(string, ...interface{}) (sql.Result, error) {
	return nil, errors.New("exec must not happen before a valid transaction")
}
func (c *noTransactionConn) Query(string, ...interface{}) ([]map[string]interface{}, error) {
	c.queryCalled = true
	return nil, errors.New("query must not happen before a valid transaction")
}
func (c *noTransactionConn) QueryWithTx(*sql.Tx, string, ...interface{}) ([]map[string]interface{}, error) {
	c.queryCalled = true
	return nil, errors.New("query must not happen before a valid transaction")
}
func (c *noTransactionConn) ExecWithTx(*sql.Tx, string, ...interface{}) (sql.Result, error) {
	return nil, errors.New("exec must not happen before a valid transaction")
}

func TestBeginTurnRejectsUnavailableTransactionBeforeWriting(t *testing.T) {
	conn := &noTransactionConn{}
	store := mustStore(t, conn)
	_, err := store.BeginTurn(7, "conv_0123456789abcdef0123456789abcdef", TurnRequest{RequestID: "tx-none", BaseVersion: 1, Text: "不落下写入"})
	if err == nil || !strings.Contains(err.Error(), "begin transaction failed") {
		t.Fatalf("expected unavailable transaction error, got %v", err)
	}
	if conn.queryCalled {
		t.Fatal("turn must not query/write outside a valid SQL transaction")
	}
}
