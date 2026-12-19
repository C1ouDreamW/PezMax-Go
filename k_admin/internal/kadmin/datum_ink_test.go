package kadmin

import (
	"database/sql"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	_ "github.com/mattn/go-sqlite3"
)

// ---------------------------------------------------------------------------
// fake ptmj_ink_page storage layered over the shared fakeDatumDB (which keeps
// serving the session/user queries the auth middleware issues)
// ---------------------------------------------------------------------------

type fakeInkRow struct {
	userID      int64
	kind, key   string
	title       string
	pageNo      int64
	revision    int64
	content     string
	strokeCount int64
	updateSeq   int
}

type fakeInkDB struct {
	*fakeDatumDB
	inkMu   sync.Mutex
	pages   []*fakeInkRow
	clock   int
	queries []string
	txDB    *sql.DB
}

func newFakeInkStore(t *testing.T) (*Store, *fakeDatumDB, *fakeInkDB) {
	t.Helper()
	store, db := newDatumAuthStore(t, nil)
	txDB, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = txDB.Close() })
	ink := &fakeInkDB{fakeDatumDB: db, txDB: txDB}
	store.conn = ink
	return store, db, ink
}

// The fake keeps the document bytes in memory, but still needs a real non-nil
// *sql.Tx for BeginTx because InkRepo.SavePage's API takes one. Queries go back
// through fakeInkDB.Query, so none of the dummy transaction's SQL is executed.
func (f *fakeInkDB) BeginTx() *sql.Tx {
	if f.txDB == nil {
		return nil
	}
	tx, err := f.txDB.Begin()
	if err != nil {
		return nil
	}
	return tx
}

func (f *fakeInkDB) QueryWithTx(_ *sql.Tx, query string, args ...interface{}) ([]map[string]interface{}, error) {
	return f.Query(query, args...)
}

func (f *fakeInkDB) ExecWithTx(_ *sql.Tx, query string, args ...interface{}) (sql.Result, error) {
	return f.Exec(query, args...)
}

func (f *fakeInkRow) row() map[string]interface{} {
	return map[string]interface{}{
		"user_id": f.userID, "doc_kind": f.kind, "doc_key": f.key, "doc_title": f.title,
		"page_no": f.pageNo, "revision": f.revision, "content": f.content,
		"content_size": int64(len(f.content)), "stroke_count": f.strokeCount,
		"create_time": "2026-12-18 10:00:00", "update_time": fmt.Sprintf("2026-12-18 10:%02d:00", f.updateSeq),
	}
}

func (f *fakeInkDB) find(userID int64, kind, key string, pageNo int64) *fakeInkRow {
	for _, page := range f.pages {
		if page.userID == userID && page.kind == kind && page.key == key && page.pageNo == pageNo {
			return page
		}
	}
	return nil
}

func (f *fakeInkDB) Query(query string, args ...interface{}) ([]map[string]interface{}, error) {
	if !strings.Contains(query, "ptmj_ink_page") {
		return f.fakeDatumDB.Query(query, args...)
	}
	f.inkMu.Lock()
	defer f.inkMu.Unlock()
	f.queries = append(f.queries, query)
	switch {
	case strings.Contains(query, "pg_advisory_xact_lock"):
		return []map[string]interface{}{{"pg_advisory_xact_lock": nil}}, nil
	case strings.Contains(query, "content_bytes"):
		var count, size int64
		for _, page := range f.pages {
			if page.userID == toDatumInt64(args[0]) && page.kind == toDatumString(args[1]) && page.key == toDatumString(args[2]) {
				count++
				size += int64(len(page.content))
			}
		}
		return []map[string]interface{}{{"page_count": count, "content_bytes": size}}, nil
	case strings.Contains(query, "INSERT INTO ptmj_ink_page"):
		userID, kind, key, pageNo := toDatumInt64(args[0]), toDatumString(args[1]), toDatumString(args[2]), toDatumInt64(args[4])
		if f.find(userID, kind, key, pageNo) != nil {
			return nil, nil // ON CONFLICT DO NOTHING
		}
		f.clock++
		page := &fakeInkRow{userID: userID, kind: kind, key: key, title: toDatumString(args[3]), pageNo: pageNo,
			revision: 1, content: toDatumString(args[5]), strokeCount: toDatumInt64(args[7]), updateSeq: f.clock}
		f.pages = append(f.pages, page)
		return []map[string]interface{}{page.row()}, nil
	case strings.Contains(query, "UPDATE ptmj_ink_page"):
		page := f.find(toDatumInt64(args[4]), toDatumString(args[5]), toDatumString(args[6]), toDatumInt64(args[7]))
		if page == nil || page.revision != toDatumInt64(args[8]) {
			return nil, nil
		}
		f.clock++
		page.title, page.content, page.strokeCount = toDatumString(args[0]), toDatumString(args[1]), toDatumInt64(args[3])
		page.revision++
		page.updateSeq = f.clock
		return []map[string]interface{}{page.row()}, nil
	case strings.Contains(query, "count(*)"):
		return []map[string]interface{}{{"count": int64(len(f.documents(toDatumInt64(args[0]))))}}, nil
	case strings.Contains(query, "GROUP BY doc_kind, doc_key"):
		docs := f.documents(toDatumInt64(args[0]))
		size, offset := int(toDatumInt64(args[1])), int(toDatumInt64(args[2]))
		if offset >= len(docs) {
			return nil, nil
		}
		docs = docs[offset:]
		if size < len(docs) {
			docs = docs[:size]
		}
		return docs, nil
	case strings.Contains(query, "page_no = ?"):
		page := f.find(toDatumInt64(args[0]), toDatumString(args[1]), toDatumString(args[2]), toDatumInt64(args[3]))
		if page == nil {
			return nil, nil
		}
		return []map[string]interface{}{page.row()}, nil
	case strings.Contains(query, "ORDER BY page_no"):
		rows := []map[string]interface{}{}
		for _, page := range f.pages {
			if page.userID == toDatumInt64(args[0]) && page.kind == toDatumString(args[1]) && page.key == toDatumString(args[2]) {
				rows = append(rows, page.row())
			}
		}
		sort.Slice(rows, func(i, j int) bool { return toDatumInt64(rows[i]["page_no"]) < toDatumInt64(rows[j]["page_no"]) })
		return rows, nil
	}
	return nil, fmt.Errorf("fakeInkDB: unsupported query: %s", query)
}

// documents emulates the ListDocuments aggregate (HAVING sum(stroke_count) > 0,
// newest update first).
func (f *fakeInkDB) documents(userID int64) []map[string]interface{} {
	type agg struct {
		kind, key, title string
		pages, strokes   int64
		latest           int
		latestPage       int64
	}
	byDoc := map[string]*agg{}
	order := []string{}
	for _, page := range f.pages {
		if page.userID != userID {
			continue
		}
		id := page.kind + "/" + page.key
		doc, ok := byDoc[id]
		if !ok {
			doc = &agg{kind: page.kind, key: page.key}
			byDoc[id] = doc
			order = append(order, id)
		}
		if page.updateSeq > doc.latest || (page.updateSeq == doc.latest && page.pageNo >= doc.latestPage) {
			doc.title = page.title
			doc.latestPage = page.pageNo
		}
		if page.strokeCount > 0 {
			doc.pages++
		}
		doc.strokes += page.strokeCount
		if page.updateSeq > doc.latest {
			doc.latest = page.updateSeq
		}
	}
	rows := []map[string]interface{}{}
	latest := map[string]int{}
	for _, id := range order {
		doc := byDoc[id]
		if doc.strokes <= 0 {
			continue
		}
		latest[doc.kind+"/"+doc.key] = doc.latest
		rows = append(rows, map[string]interface{}{
			"doc_kind": doc.kind, "doc_key": doc.key, "doc_title": doc.title,
			"page_count": doc.pages, "stroke_count": doc.strokes,
			"update_time": fmt.Sprintf("2026-12-18 10:%02d:00", doc.latest),
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		return latest[toDatumString(rows[i]["doc_kind"])+"/"+toDatumString(rows[i]["doc_key"])] >
			latest[toDatumString(rows[j]["doc_kind"])+"/"+toDatumString(rows[j]["doc_key"])]
	})
	return rows
}

func (f *fakeInkDB) Exec(query string, args ...interface{}) (sql.Result, error) {
	if !strings.Contains(query, "ptmj_ink_page") {
		return f.fakeDatumDB.Exec(query, args...)
	}
	f.inkMu.Lock()
	defer f.inkMu.Unlock()
	if strings.Contains(query, "DELETE FROM ptmj_ink_page") {
		kept := f.pages[:0]
		var removed int64
		for _, page := range f.pages {
			if page.userID == toDatumInt64(args[0]) && page.kind == toDatumString(args[1]) && page.key == toDatumString(args[2]) {
				removed++
				continue
			}
			kept = append(kept, page)
		}
		f.pages = kept
		return fakeDatumResult{rows: removed}, nil
	}
	return nil, fmt.Errorf("fakeInkDB: unsupported exec: %s", query)
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

const inkLocalKey = "4f3c2a1b0e9d8c7b6a5f4e3d2c1b0a9f8e7d6c5b4a3f2e1d0c9b8a7f6e5d4c3b"

func inkContent(strokes int) map[string]interface{} {
	list := make([]interface{}, 0, strokes)
	for i := 0; i < strokes; i++ {
		list = append(list, map[string]interface{}{
			"id": fmt.Sprintf("s%d", i), "tool": "pen", "color": "#1f2937", "width": 2, "opacity": 1,
			"pts": []float64{10, 10, 0.5, 20, 20, 0.6},
		})
	}
	return map[string]interface{}{"v": 1, "w": 595.28, "h": 841.89, "strokes": list}
}

func inkSave(t *testing.T, engine *gin.Engine, token string, body map[string]interface{}) (int, map[string]interface{}) {
	t.Helper()
	recorder := datumJSON(t, engine, http.MethodPut, "/datum/ink/page", token, body)
	return recorder.Code, datumBody(t, recorder)
}

func inkData(t *testing.T, body map[string]interface{}) map[string]interface{} {
	t.Helper()
	data, ok := body["data"].(map[string]interface{})
	if !ok {
		t.Fatalf("missing data in %v", body)
	}
	return data
}

// ---------------------------------------------------------------------------
// tests
// ---------------------------------------------------------------------------

func TestDatumInkRequiresSession(t *testing.T) {
	store, _, _ := newFakeInkStore(t)
	engine := datumEngine(t, store)
	for _, target := range []struct{ method, path string }{
		{http.MethodGet, "/datum/ink/list"},
		{http.MethodGet, "/datum/ink/index?docKind=file&docKey=1"},
		{http.MethodGet, "/datum/ink/page?docKind=file&docKey=1&pageNo=1"},
		{http.MethodGet, "/datum/ink/document?docKind=file&docKey=1"},
		{http.MethodDelete, "/datum/ink/document?docKind=file&docKey=1"},
		{http.MethodPut, "/datum/ink/page"},
	} {
		recorder := datumJSON(t, engine, target.method, target.path, "", nil)
		if recorder.Code != http.StatusUnauthorized {
			t.Errorf("%s %s status = %d, want 401", target.method, target.path, recorder.Code)
		}
	}
}

func TestDatumInkSaveReadAndRevisionConflict(t *testing.T) {
	store, db, _ := newFakeInkStore(t)
	seedDatumUser(t, db, "alice", "secret5", "1", false)
	engine := datumEngine(t, store)
	token := datumBookmarkLogin(t, engine, store, "alice", "secret5")

	code, body := inkSave(t, engine, token, map[string]interface{}{
		"docKind": "file", "docKey": "1007", "docTitle": "高数期末", "pageNo": 2, "baseRevision": 0, "content": inkContent(2),
	})
	if code != http.StatusOK || inkData(t, body)["revision"].(float64) != 1 {
		t.Fatalf("first save = %d %v", code, body)
	}

	// 同一页再以 baseRevision 0 首存：另一台设备已建页，必须冲突而不是覆盖
	code, body = inkSave(t, engine, token, map[string]interface{}{
		"docKind": "file", "docKey": "1007", "pageNo": 2, "baseRevision": 0, "content": inkContent(5),
	})
	if code != http.StatusConflict {
		t.Fatalf("duplicate first save = %d %v, want 409", code, body)
	}
	conflict := inkData(t, body)
	if conflict["revision"].(float64) != 1 {
		t.Fatalf("conflict revision = %v", conflict)
	}
	if strokes := conflict["content"].(map[string]interface{})["strokes"].([]interface{}); len(strokes) != 2 {
		t.Fatalf("conflict must carry the stored content, got %d strokes", len(strokes))
	}

	code, body = inkSave(t, engine, token, map[string]interface{}{
		"docKind": "file", "docKey": "1007", "pageNo": 2, "baseRevision": 1, "content": inkContent(3),
	})
	if code != http.StatusOK || inkData(t, body)["revision"].(float64) != 2 {
		t.Fatalf("second save = %d %v", code, body)
	}
	// 过期版本被拒
	code, _ = inkSave(t, engine, token, map[string]interface{}{
		"docKind": "file", "docKey": "1007", "pageNo": 2, "baseRevision": 1, "content": inkContent(1),
	})
	if code != http.StatusConflict {
		t.Fatalf("stale save = %d, want 409", code)
	}

	recorder := datumJSON(t, engine, http.MethodGet, "/datum/ink/document?docKind=file&docKey=1007", token, nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("document status = %d body %s", recorder.Code, recorder.Body.String())
	}
	pages := inkData(t, datumBody(t, recorder))["pages"].([]interface{})
	if len(pages) != 1 {
		t.Fatalf("pages = %v", pages)
	}
	page := pages[0].(map[string]interface{})
	if page["pageNo"].(float64) != 2 || page["revision"].(float64) != 2 || page["strokeCount"].(float64) != 3 {
		t.Fatalf("page = %v", page)
	}
	if strokes := page["content"].(map[string]interface{})["strokes"].([]interface{}); len(strokes) != 3 {
		t.Fatalf("stored strokes = %d, want 3", len(strokes))
	}
}

func TestDatumInkIsPrivatePerAccount(t *testing.T) {
	store, db, ink := newFakeInkStore(t)
	seedDatumUser(t, db, "alice", "secret5", "1", false)
	seedDatumUser(t, db, "bob", "secret5", "1", false)
	engine := datumEngine(t, store)
	alice := datumBookmarkLogin(t, engine, store, "alice", "secret5")
	bob := datumBookmarkLogin(t, engine, store, "bob", "secret5")

	if code, body := inkSave(t, engine, alice, map[string]interface{}{
		"docKind": "local", "docKey": strings.ToUpper(inkLocalKey), "pageNo": 1, "baseRevision": 0, "content": inkContent(1),
	}); code != http.StatusOK {
		t.Fatalf("alice save = %d %v", code, body)
	}
	// 本地文档键统一小写存储
	if ink.pages[0].key != inkLocalKey {
		t.Fatalf("stored key = %q", ink.pages[0].key)
	}

	recorder := datumJSON(t, engine, http.MethodGet, "/datum/ink/document?docKind=local&docKey="+inkLocalKey, bob, nil)
	if pages := inkData(t, datumBody(t, recorder))["pages"].([]interface{}); len(pages) != 0 {
		t.Fatalf("bob sees alice's ink: %v", pages)
	}
	// bob 在同一文档同一页首存不与 alice 冲突
	if code, body := inkSave(t, engine, bob, map[string]interface{}{
		"docKind": "local", "docKey": inkLocalKey, "pageNo": 1, "baseRevision": 0, "content": inkContent(4),
	}); code != http.StatusOK {
		t.Fatalf("bob save = %d %v", code, body)
	}
	// bob 删除自己的笔记不影响 alice
	recorder = datumJSON(t, engine, http.MethodDelete, "/datum/ink/document?docKind=local&docKey="+inkLocalKey, bob, nil)
	if recorder.Code != http.StatusOK || inkData(t, datumBody(t, recorder))["deletedPages"].(float64) != 1 {
		t.Fatalf("bob delete = %d %s", recorder.Code, recorder.Body.String())
	}
	recorder = datumJSON(t, engine, http.MethodGet, "/datum/ink/document?docKind=local&docKey="+inkLocalKey, alice, nil)
	pages := inkData(t, datumBody(t, recorder))["pages"].([]interface{})
	if len(pages) != 1 || pages[0].(map[string]interface{})["strokeCount"].(float64) != 1 {
		t.Fatalf("alice pages after bob delete = %v", pages)
	}
}

func TestDatumInkListSkipsEmptyDocumentsNewestFirst(t *testing.T) {
	store, db, _ := newFakeInkStore(t)
	seedDatumUser(t, db, "alice", "secret5", "1", false)
	engine := datumEngine(t, store)
	token := datumBookmarkLogin(t, engine, store, "alice", "secret5")

	for _, save := range []map[string]interface{}{
		{"docKind": "file", "docKey": "11", "docTitle": "线代", "pageNo": 1, "baseRevision": 0, "content": inkContent(2)},
		{"docKind": "file", "docKey": "12", "docTitle": "已清空", "pageNo": 1, "baseRevision": 0, "content": inkContent(0)},
		{"docKind": "file", "docKey": "13", "docTitle": "概率论", "pageNo": 3, "baseRevision": 0, "content": inkContent(1)},
	} {
		if code, body := inkSave(t, engine, token, save); code != http.StatusOK {
			t.Fatalf("seed save = %d %v", code, body)
		}
	}
	recorder := datumJSON(t, engine, http.MethodGet, "/datum/ink/list?pageNum=1&pageSize=10", token, nil)
	body := datumBody(t, recorder)
	rows := body["rows"].([]interface{})
	if recorder.Code != http.StatusOK || body["total"].(float64) != 2 || len(rows) != 2 {
		t.Fatalf("list = %d %v", recorder.Code, body)
	}
	first := rows[0].(map[string]interface{})
	if first["docKey"] != "13" || first["docTitle"] != "概率论" || first["pageCount"].(float64) != 1 {
		t.Fatalf("first row = %v", first)
	}
}

func TestDatumInkRejectsInvalidInput(t *testing.T) {
	store, db, ink := newFakeInkStore(t)
	seedDatumUser(t, db, "alice", "secret5", "1", false)
	engine := datumEngine(t, store)
	token := datumBookmarkLogin(t, engine, store, "alice", "secret5")

	oversized := inkContent(1)
	oversized["pad"] = strings.Repeat("x", datumInkPageMaxBytes)
	huge := inkContent(1)
	huge["pad"] = strings.Repeat("x", datumInkRequestMaxBytes)
	cases := []struct {
		name string
		body map[string]interface{}
		want int
	}{
		{"unknown kind", map[string]interface{}{"docKind": "ebook", "docKey": "1", "pageNo": 1, "content": inkContent(1)}, http.StatusBadRequest},
		{"bad file id", map[string]interface{}{"docKind": "file", "docKey": "abc", "pageNo": 1, "content": inkContent(1)}, http.StatusBadRequest},
		{"bad local key", map[string]interface{}{"docKind": "local", "docKey": "C:/exam.pdf", "pageNo": 1, "content": inkContent(1)}, http.StatusBadRequest},
		{"page zero", map[string]interface{}{"docKind": "file", "docKey": "1", "pageNo": 0, "content": inkContent(1)}, http.StatusBadRequest},
		{"negative base", map[string]interface{}{"docKind": "file", "docKey": "1", "pageNo": 1, "baseRevision": -1, "content": inkContent(1)}, http.StatusBadRequest},
		{"string content", map[string]interface{}{"docKind": "file", "docKey": "1", "pageNo": 1, "content": "<svg/>"}, http.StatusBadRequest},
		{"future version", map[string]interface{}{"docKind": "file", "docKey": "1", "pageNo": 1, "content": map[string]interface{}{"v": 2, "strokes": []interface{}{}}}, http.StatusBadRequest},
		{"content over 2MB", map[string]interface{}{"docKind": "file", "docKey": "1", "pageNo": 1, "content": oversized}, http.StatusUnprocessableEntity},
		{"body over limit", map[string]interface{}{"docKind": "file", "docKey": "1", "pageNo": 1, "content": huge}, http.StatusUnprocessableEntity},
	}
	for _, tc := range cases {
		if code, body := inkSave(t, engine, token, tc.body); code != tc.want {
			t.Errorf("%s: status = %d %v, want %d", tc.name, code, body, tc.want)
		}
	}
	if len(ink.pages) != 0 {
		t.Fatalf("invalid saves must not write rows, got %d", len(ink.pages))
	}
	// v1 only requires the versioned JSON envelope; strokes/engine fields no
	// longer have to match one exact shape on the server.
	if code, body := inkSave(t, engine, token, map[string]interface{}{
		"docKind": "file", "docKey": "1", "pageNo": 1, "baseRevision": 0,
		"content": map[string]interface{}{"v": 1, "engine": map[string]interface{}{"opaque": true}},
	}); code != http.StatusOK {
		t.Fatalf("version-only content = %d %v, want 200", code, body)
	}
	if len(ink.pages) != 1 || ink.pages[0].strokeCount != 0 {
		t.Fatalf("version-only content metadata = %+v", ink.pages)
	}
	recorder := datumJSON(t, engine, http.MethodGet, "/datum/ink/document?docKind=local&docKey=../x", token, nil)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("bad document key status = %d", recorder.Code)
	}
}

func TestDatumInkVersionedFileKey(t *testing.T) {
	store, db, _ := newFakeInkStore(t)
	seedDatumUser(t, db, "alice", "secret5", "1", false)
	engine := datumEngine(t, store)
	token := datumBookmarkLogin(t, engine, store, "alice", "secret5")
	key := "1007:" + inkLocalKey
	upper := "1007:" + strings.ToUpper(inkLocalKey)
	code, _ := inkSave(t, engine, token, map[string]interface{}{
		"docKind": "file", "docKey": upper, "pageNo": 1, "baseRevision": 0, "content": inkContent(1),
	})
	if code != http.StatusOK {
		t.Fatalf("versioned file save = %d, want 200", code)
	}
	recorder := datumJSON(t, engine, http.MethodGet, "/datum/ink/document?docKind=file&docKey="+key, token, nil)
	if recorder.Code != http.StatusOK || len(inkData(t, datumBody(t, recorder))["pages"].([]interface{})) != 1 {
		t.Fatalf("versioned file read = %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestDatumInkIndexAndConditionalPageReads(t *testing.T) {
	store, db, _ := newFakeInkStore(t)
	seedDatumUser(t, db, "alice", "secret5", "1", false)
	seedDatumUser(t, db, "bob", "secret5", "1", false)
	engine := datumEngine(t, store)
	alice := datumBookmarkLogin(t, engine, store, "alice", "secret5")
	bob := datumBookmarkLogin(t, engine, store, "bob", "secret5")

	if code, body := inkSave(t, engine, alice, map[string]interface{}{
		"docKind": "file", "docKey": "1007", "docTitle": "高数", "pageNo": 1,
		"baseRevision": 0, "content": inkContent(2),
	}); code != http.StatusOK {
		t.Fatalf("save page 1 = %d %v", code, body)
	}
	if code, body := inkSave(t, engine, alice, map[string]interface{}{
		"docKind": "file", "docKey": "1007", "docTitle": "高数", "pageNo": 1,
		"baseRevision": 1, "content": inkContent(3),
	}); code != http.StatusOK {
		t.Fatalf("update page 1 = %d %v", code, body)
	}
	if code, body := inkSave(t, engine, alice, map[string]interface{}{
		"docKind": "file", "docKey": "1007", "docTitle": "高数", "pageNo": 2,
		"baseRevision": 0, "content": inkContent(1),
	}); code != http.StatusOK {
		t.Fatalf("save page 2 = %d %v", code, body)
	}

	indexRecorder := datumJSON(t, engine, http.MethodGet,
		"/datum/ink/index?docKind=file&docKey=1007", alice, nil)
	if indexRecorder.Code != http.StatusOK {
		t.Fatalf("index = %d %s", indexRecorder.Code, indexRecorder.Body.String())
	}
	index := inkData(t, datumBody(t, indexRecorder))
	if index["pageCount"].(float64) != 2 || index["totalBytes"].(float64) <= 0 {
		t.Fatalf("index summary = %v", index)
	}
	metas := index["pages"].([]interface{})
	if len(metas) != 2 {
		t.Fatalf("index pages = %v", metas)
	}
	first := metas[0].(map[string]interface{})
	second := metas[1].(map[string]interface{})
	if first["pageNo"].(float64) != 1 || first["revision"].(float64) != 2 ||
		second["pageNo"].(float64) != 2 || second["revision"].(float64) != 1 ||
		first["size"].(float64) <= 0 || first["updateTime"] == "" {
		t.Fatalf("index metadata = %v %v", first, second)
	}
	if _, leaked := first["content"]; leaked {
		t.Fatal("index must not include page content")
	}
	bobIndex := datumJSON(t, engine, http.MethodGet,
		"/datum/ink/index?docKind=file&docKey=1007", bob, nil)
	if pages := inkData(t, datumBody(t, bobIndex))["pages"].([]interface{}); len(pages) != 0 {
		t.Fatalf("bob sees alice's index: %v", pages)
	}

	pageRecorder := datumJSON(t, engine, http.MethodGet,
		"/datum/ink/page?docKind=file&docKey=1007&pageNo=1", alice, nil)
	if pageRecorder.Code != http.StatusOK {
		t.Fatalf("page read = %d %s", pageRecorder.Code, pageRecorder.Body.String())
	}
	etag := pageRecorder.Header().Get("ETag")
	if etag == "" || pageRecorder.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("page conditional headers: ETag=%q Cache-Control=%q",
			etag, pageRecorder.Header().Get("Cache-Control"))
	}
	page := inkData(t, datumBody(t, pageRecorder))
	if page["revision"].(float64) != 2 || len(page["content"].(map[string]interface{})["strokes"].([]interface{})) != 3 ||
		page["size"].(float64) <= 0 {
		t.Fatalf("page data = %v", page)
	}
	notModified := datumJSONWithHeaders(t, engine, http.MethodGet,
		"/datum/ink/page?docKind=file&docKey=1007&pageNo=1", alice, nil,
		map[string]string{"If-None-Match": etag})
	if notModified.Code != http.StatusNotModified || notModified.Body.Len() != 0 {
		t.Fatalf("If-None-Match = %d body=%q", notModified.Code, notModified.Body.String())
	}
	currentRevision := datumJSON(t, engine, http.MethodGet,
		"/datum/ink/page?docKind=file&docKey=1007&pageNo=1&revision=2", alice, nil)
	if currentRevision.Code != http.StatusOK {
		t.Fatalf("current revision read = %d", currentRevision.Code)
	}
	oldRevision := datumJSON(t, engine, http.MethodGet,
		"/datum/ink/page?docKind=file&docKey=1007&pageNo=1&revision=1", alice, nil)
	if oldRevision.Code != http.StatusGone {
		t.Fatalf("old revision read = %d, want 410", oldRevision.Code)
	}
	// "page" is accepted as an alias for the issue's query name; "pageNo" is
	// the current client/index name.
	aliasRead := datumJSON(t, engine, http.MethodGet,
		"/datum/ink/page?docKind=file&docKey=1007&page=2", alice, nil)
	if aliasRead.Code != http.StatusOK {
		t.Fatalf("page alias read = %d", aliasRead.Code)
	}
	missing := datumJSON(t, engine, http.MethodGet,
		"/datum/ink/page?docKind=file&docKey=1007&pageNo=9", alice, nil)
	if missing.Code != http.StatusNotFound {
		t.Fatalf("missing page = %d, want 404", missing.Code)
	}
	otherAccount := datumJSON(t, engine, http.MethodGet,
		"/datum/ink/page?docKind=file&docKey=1007&pageNo=1", bob, nil)
	if otherAccount.Code != http.StatusNotFound {
		t.Fatalf("other account page read = %d", otherAccount.Code)
	}

	if code, body := inkSave(t, engine, alice, map[string]interface{}{
		"docKind": "file", "docKey": "1007", "pageNo": 1,
		"baseRevision": 2, "content": inkContent(4),
	}); code != http.StatusOK {
		t.Fatalf("second update = %d %v", code, body)
	}
	changed := datumJSONWithHeaders(t, engine, http.MethodGet,
		"/datum/ink/page?docKind=file&docKey=1007&pageNo=1", alice, nil,
		map[string]string{"If-None-Match": etag})
	if changed.Code != http.StatusOK || changed.Header().Get("ETag") == etag {
		t.Fatalf("stale ETag must return the new page, got %d ETag=%q",
			changed.Code, changed.Header().Get("ETag"))
	}
	if page := inkData(t, datumBody(t, changed)); page["revision"].(float64) != 3 {
		t.Fatalf("new revision = %v", page["revision"])
	}
	expired := datumJSON(t, engine, http.MethodGet,
		"/datum/ink/page?docKind=file&docKey=1007&pageNo=1&revision=2", alice, nil)
	if expired.Code != http.StatusGone {
		t.Fatalf("expired revision read = %d, want 410", expired.Code)
	}
}

func TestDatumInkWriteIsBoundedAndLegacyReadStillProtected(t *testing.T) {
	store, db, ink := newFakeInkStore(t)
	seedDatumUser(t, db, "alice", "secret5", "1", false)
	engine := datumEngine(t, store)
	token := datumBookmarkLogin(t, engine, store, "alice", "secret5")
	payload := inkContent(1)
	payload["pad"] = strings.Repeat("x", datumInkPageMaxBytes-512)
	for pageNo := 1; pageNo <= 8; pageNo++ {
		if code, body := inkSave(t, engine, token, map[string]interface{}{
			"docKind": "file", "docKey": "1007", "pageNo": pageNo, "baseRevision": 0, "content": payload,
		}); code != http.StatusOK {
			t.Fatalf("seed page %d = %d %v", pageNo, code, body)
		}
	}
	if code, body := inkSave(t, engine, token, map[string]interface{}{
		"docKind": "file", "docKey": "1007", "pageNo": 9, "baseRevision": 0, "content": payload,
	}); code != http.StatusUnprocessableEntity {
		t.Fatalf("ninth full page = %d %v, want 422", code, body)
	}
	if len(ink.pages) != 8 {
		t.Fatalf("rejected cumulative write still created a row: %d", len(ink.pages))
	}
	// Replacing an existing page only grows the total by the byte delta.
	if code, body := inkSave(t, engine, token, map[string]interface{}{
		"docKind": "file", "docKey": "1007", "pageNo": 1, "baseRevision": 1, "content": payload,
	}); code != http.StatusOK {
		t.Fatalf("same-size page replacement = %d %v, want 200", code, body)
	}
	// Simulate a legacy row written before the cumulative cap. The index must
	// remain available, while the legacy full-document endpoint still refuses
	// to materialize over 16 MiB.
	legacy := `{"v":1,"pad":"` + strings.Repeat("x", datumInkPageMaxBytes-256) + `"}`
	ink.inkMu.Lock()
	ink.pages = append(ink.pages, &fakeInkRow{
		userID: db.users["alice"].UserID, kind: "file", key: "1007", title: "legacy",
		pageNo: 9, revision: 1, content: legacy, strokeCount: 1, updateSeq: 9,
	})
	ink.inkMu.Unlock()
	recorder := datumJSON(t, engine, http.MethodGet, "/datum/ink/index?docKind=file&docKey=1007", token, nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("legacy index = %d %s", recorder.Code, recorder.Body.String())
	}
	index := inkData(t, datumBody(t, recorder))
	if pages := index["pages"].([]interface{}); len(pages) != 9 {
		t.Fatalf("legacy index pages = %d, want 9", len(pages))
	}
	for _, raw := range index["pages"].([]interface{}) {
		if _, leaked := raw.(map[string]interface{})["content"]; leaked {
			t.Fatal("the metadata index must not include page content")
		}
	}
	recorder = datumJSON(t, engine, http.MethodGet, "/datum/ink/document?docKind=file&docKey=1007", token, nil)
	if recorder.Code != http.StatusUnprocessableEntity {
		t.Fatalf("oversized document read = %d, want 422", recorder.Code)
	}
	oldSlots := datumInkDocumentReadSlots
	datumInkDocumentReadSlots = make(chan struct{}, 1)
	datumInkDocumentReadSlots <- struct{}{}
	defer func() { datumInkDocumentReadSlots = oldSlots }()
	recorder = datumJSON(t, engine, http.MethodGet, "/datum/ink/document?docKind=file&docKey=1007", token, nil)
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("busy document read = %d, want 503", recorder.Code)
	}
	datumInkDocumentReadSlots = oldSlots

	ink.pages = []*fakeInkRow{{userID: db.users["alice"].UserID, kind: "file", key: "1007", pageNo: 1, revision: 1, content: `{"v":1`}}
	recorder = datumJSON(t, engine, http.MethodGet, "/datum/ink/document?docKind=file&docKey=1007", token, nil)
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("corrupt stored page read = %d, want 500", recorder.Code)
	}
}
