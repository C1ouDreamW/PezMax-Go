package assistant

import (
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/GoAdminGroup/go-admin/modules/db"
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
		t.Fatalf("expected lease apply failure, got %v", err)
	}
	if fixture.rollbacks == 0 {
		t.Fatal("failed lease must really roll back")
	}
	var version, lastSeq, requests, events int64
	if err := fixture.db.QueryRow(`SELECT version, last_seq FROM ptmj_assistant_conversation WHERE id = ?`, conversation.ID).Scan(&version, &lastSeq); err != nil {
		t.Fatal(err)
	}
	if version != 1 || lastSeq != 0 {
		t.Fatalf("sqlite kept partial state: version=%d lastSeq=%d", version, lastSeq)
	}
	for table, target := range map[string]*int64{"ptmj_assistant_request": &requests, "ptmj_assistant_event": &events} {
		if err := fixture.db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(target); err != nil {
			t.Fatal(err)
		}
	}
	if requests != 0 || events != 0 {
		t.Fatalf("partial rows survived rollback: requests=%d events=%d", requests, events)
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
	db.Connection
	queryCalled bool
}

func (*noTransactionConn) BeginTx() *sql.Tx { return nil }
func (c *noTransactionConn) Query(string, ...interface{}) ([]map[string]interface{}, error) {
	c.queryCalled = true
	return nil, errors.New("query must not happen before a valid transaction")
}

func TestBeginTurnRejectsUnavailableTransactionBeforeWriting(t *testing.T) {
	conn := &noTransactionConn{}
	store := mustStore(t, conn)
	_, err := store.BeginTurn(7, "conv_0123456789abcdef0123456789abcdef", TurnRequest{RequestID: "no-tx", BaseVersion: 1, Text: "不落下写入"})
	if err == nil || !strings.Contains(err.Error(), "begin transaction failed") {
		t.Fatalf("expected unavailable transaction error, got %v", err)
	}
	if conn.queryCalled {
		t.Fatal("turn must not query/write outside a valid SQL transaction")
	}
}
