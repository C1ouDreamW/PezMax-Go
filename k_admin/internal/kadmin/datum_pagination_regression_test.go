package kadmin

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/GoAdminGroup/go-admin/modules/db"
)

type datumListErrorConn struct {
	db.Connection
	err error
}

func (c *datumListErrorConn) Query(string, ...interface{}) ([]map[string]interface{}, error) {
	return nil, c.err
}

// paginationAwareDatumConn emulates PostgreSQL LIMIT/OFFSET semantics on top
// of the seed fake, whose file/bookmark branches ignore the pagination clause.
// It also rejects a negative OFFSET like PostgreSQL does, so an overflow
// regression fails the test instead of silently passing.
type paginationAwareDatumConn struct {
	db.Connection
}

func (c *paginationAwareDatumConn) Query(query string, args ...interface{}) ([]map[string]interface{}, error) {
	if strings.Contains(query, "LIMIT ? OFFSET ?") && len(args) >= 2 {
		size := int(toDatumInt64(args[len(args)-2]))
		offset := int(toDatumInt64(args[len(args)-1]))
		if offset < 0 {
			return nil, errors.New("pq: OFFSET must not be negative")
		}
		rows, err := c.Connection.Query(query, args...)
		if err != nil {
			return nil, err
		}
		if offset >= len(rows) {
			return nil, nil
		}
		rows = rows[offset:]
		if size > 0 && size < len(rows) {
			rows = rows[:size]
		}
		return rows, nil
	}
	return c.Connection.Query(query, args...)
}

func assertNoDatumDBLeak(t *testing.T, path, body string) {
	t.Helper()
	if strings.Contains(body, "pq:") || strings.Contains(body, "OFFSET") || strings.Contains(body, "negative") {
		t.Fatalf("%s leaks database error: %s", path, body)
	}
}

func TestDatumAnonymousListsHandleExtremePageSafely(t *testing.T) {
	store, fakeDB := newDatumAuthStore(t, nil)
	seedDatumUser(t, fakeDB, "alice", "secret5", "1", false)
	aliceID := fakeDB.seedUserID("alice")
	seedApprovedFile(fakeDB, 1001, aliceID, "extreme.pdf", "高数", 1, 2024, 1)
	seedEbook(fakeDB, 2001, aliceID, "extreme.epub", "作者", "epub", "高数", 1)
	seedBookmarkRow(fakeDB, 3001, aliceID, "extreme", "https://example.com/extreme", "article", "default", 1)
	store.conn = &paginationAwareDatumConn{Connection: fakeDB}
	engine := datumEngine(t, store)

	for _, path := range []string{"/datum/file/list", "/datum/ebook/list", "/datum/bookmark/list"} {
		normal := datumJSON(t, engine, http.MethodGet, path+"?page=1&pageSize=10", "", nil)
		if normal.Code != http.StatusOK {
			t.Fatalf("%s normal status = %d, body = %s", path, normal.Code, normal.Body.String())
		}
		var normalBody map[string]interface{}
		if err := json.Unmarshal(normal.Body.Bytes(), &normalBody); err != nil {
			t.Fatalf("%s normal decode: %v", path, err)
		}
		if rows, ok := normalBody["rows"].([]interface{}); !ok || len(rows) != 1 {
			t.Fatalf("%s normal rows = %#v, want 1 row", path, normalBody["rows"])
		}

		extremePath := path + "?page=9223372036854775807&pageSize=100"
		extreme := datumJSON(t, engine, http.MethodGet, extremePath, "", nil)
		if extreme.Code != http.StatusOK && extreme.Code != http.StatusBadRequest {
			t.Fatalf("%s extreme status = %d, want 200 or 400, body = %s", path, extreme.Code, extreme.Body.String())
		}
		if extreme.Code == http.StatusOK {
			var body map[string]interface{}
			if err := json.Unmarshal(extreme.Body.Bytes(), &body); err != nil {
				t.Fatalf("%s extreme decode: %v", path, err)
			}
			if rows, ok := body["rows"].([]interface{}); !ok || len(rows) != 0 {
				t.Fatalf("%s extreme rows = %#v, want safe empty list", path, body["rows"])
			}
		}
		assertNoDatumDBLeak(t, extremePath, extreme.Body.String())
	}
}

func TestDatumAnonymousListsHideDatabaseErrors(t *testing.T) {
	store, fakeDB := newDatumAuthStore(t, nil)
	seedDatumUser(t, fakeDB, "alice", "secret5", "1", false)
	aliceID := fakeDB.seedUserID("alice")
	seedApprovedFile(fakeDB, 1101, aliceID, "leak.pdf", "高数", 1, 2024, 1)
	seedEbook(fakeDB, 2101, aliceID, "leak.epub", "作者", "epub", "高数", 1)
	seedBookmarkRow(fakeDB, 3101, aliceID, "leak", "https://example.com/leak", "article", "default", 1)
	store.conn = &datumListErrorConn{
		Connection: fakeDB,
		err:        errors.New("pq: OFFSET must not be negative"),
	}
	engine := datumEngine(t, store)

	for _, path := range []string{"/datum/file/list", "/datum/ebook/list", "/datum/bookmark/list"} {
		recorder := datumJSON(t, engine, http.MethodGet, path+"?page=1&pageSize=20", "", nil)
		if recorder.Code != http.StatusInternalServerError {
			t.Fatalf("%s status = %d, want 500, body = %s", path, recorder.Code, recorder.Body.String())
		}
		assertNoDatumDBLeak(t, path, recorder.Body.String())
	}
}
