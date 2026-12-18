package datum

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
)

type inkPostgresRepositoryConn struct{ *schemaSQLConnection }

func inkPostgresSQL(query string) string {
	for index, count := 1, strings.Count(query, "?"); index <= count; index++ {
		query = strings.Replace(query, "?", "$"+strconv.Itoa(index), 1)
	}
	return query
}

func (c *inkPostgresRepositoryConn) Query(query string, args ...interface{}) ([]map[string]interface{}, error) {
	return c.schemaSQLConnection.Query(inkPostgresSQL(query), args...)
}

func (c *inkPostgresRepositoryConn) QueryWithTx(tx *sql.Tx, query string, args ...interface{}) ([]map[string]interface{}, error) {
	return c.schemaSQLConnection.QueryWithTx(tx, inkPostgresSQL(query), args...)
}

func (c *inkPostgresRepositoryConn) ExecWithTx(tx *sql.Tx, query string, args ...interface{}) (sql.Result, error) {
	return c.schemaSQLConnection.ExecWithTx(tx, inkPostgresSQL(query), args...)
}

// 真实 PostgreSQL 16：只使用 migrationPostgres 校验过前缀的一次性库。
func TestInkPostgresSchemaAndAtomicRevisions(t *testing.T) {
	database := migrationPostgres(t)
	database.SetMaxOpenConns(8)
	conn := &inkPostgresRepositoryConn{schemaSQLConnection: &schemaSQLConnection{database: database}}
	if err := EnsureSchema(conn); err != nil {
		t.Fatalf("create real ink schema: %v", err)
	}
	repo := NewInkRepo(conn)
	const ownerID int64 = 71
	const otherUserID int64 = 72
	// 与 kadmin HTTP 集成包使用不同文档，防止并发测试包在共享一次库内碰撞。
	key := "9107:" + strings.Repeat("c", 64)
	content := `{"v":1,"w":100,"h":200,"strokes":[{"id":"笔-a","pts":[10.125,20.25,0.333]}]}`
	save := func(userID int64, pageNo int64, title string, revision int64) (InkPage, bool, error) {
		return repo.SavePage(InkPageWrite{
			UserID: userID, DocKind: "file", DocKey: key, PageNo: pageNo,
			DocTitle: title, BaseRevision: revision, Content: content, StrokeCount: 1,
		})
	}

	runTwo := func(revision int64, title string) int {
		results := make(chan struct {
			ok  bool
			err error
		}, 2)
		var wg sync.WaitGroup
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, ok, err := save(ownerID, 1, title, revision)
				results <- struct {
					ok  bool
					err error
				}{ok, err}
			}()
		}
		wg.Wait()
		close(results)
		succeeded := 0
		for result := range results {
			if result.err != nil {
				t.Fatal(result.err)
			}
			if result.ok {
				succeeded++
			}
		}
		return succeeded
	}

	// 同版本首存只能有一个成功，数据库唯一键而非 fake 提供最后防线。
	if succeeded := runTwo(0, "高数-π"); succeeded != 1 {
		t.Fatalf("concurrent first save successes = %d, want 1", succeeded)
	}
	page, found, err := repo.FindPage(ownerID, "file", key, 1)
	if err != nil || !found || page.Revision != 1 {
		t.Fatalf("first save = %+v found=%v err=%v", page, found, err)
	}
	if page.ContentSize != int64(len(content)) {
		t.Fatalf("UTF-8 content_size=%d want %d", page.ContentSize, len(content))
	}
	var decoded struct {
		Strokes []struct {
			ID     string    `json:"id"`
			Points []float64 `json:"pts"`
		} `json:"strokes"`
	}
	if err := json.Unmarshal([]byte(page.Content), &decoded); err != nil ||
		len(decoded.Strokes) != 1 || decoded.Strokes[0].Points[2] != 0.333 {
		t.Fatalf("raw JSON precision/unicode changed: %+v, %v", decoded, err)
	}
	if other, found, err := repo.FindPage(otherUserID, "file", key, 1); err != nil || found || other.UserID == ownerID {
		t.Fatalf("another account can read the note: %+v %v %v", other, found, err)
	}

	// 同版本更新同样只能写一个 revision；另一个以零行表示 409。
	if succeeded := runTwo(1, "Z-old"); succeeded != 1 {
		t.Fatalf("concurrent update successes = %d, want 1", succeeded)
	}
	page, found, err = repo.FindPage(ownerID, "file", key, 1)
	if err != nil || !found || page.Revision != 2 {
		t.Fatalf("concurrent update revision=%d found=%v err=%v", page.Revision, found, err)
	}
	if _, found, _ := repo.FindPage(ownerID, "file", key, 1); !found {
		t.Fatal("stored note disappeared after competing updates")
	}

	// 现在让第二页拥有较小字典序的新标题，不能再用 MAX(doc_title) 拼列表。
	if _, ok, err := save(ownerID, 2, "Z-old", 0); err != nil || !ok {
		t.Fatalf("second page save: ok=%v err=%v", ok, err)
	}
	if _, ok, err := save(ownerID, 2, "A-recent", 1); err != nil || !ok {
		t.Fatalf("second page rename: ok=%v err=%v", ok, err)
	}
	list, err := repo.ListDocuments(ownerID, 1, 10)
	if err != nil || list.Total != 1 {
		t.Fatalf("list documents = %+v err=%v", list, err)
	}
	documents := list.Items.([]InkDocument)
	if len(documents) != 1 || documents[0].DocTitle != "A-recent" || documents[0].PageCount != 2 {
		t.Fatalf("latest title/doc summary = %+v", documents)
	}
}

// Opt-in real PostgreSQL-only coverage for the write budget and the content-free
// index. It uses its own owner/document key so it can share the disposable
// migration database with the HTTP integration package.
func TestInkPostgresCumulativeBudgetAndIndex(t *testing.T) {
	database := migrationPostgres(t)
	database.SetMaxOpenConns(8)
	conn := &inkPostgresRepositoryConn{schemaSQLConnection: &schemaSQLConnection{database: database}}
	if err := EnsureSchema(conn); err != nil {
		t.Fatalf("create real ink schema: %v", err)
	}
	repo := NewInkRepo(conn)
	const ownerID int64 = 73
	key := "9207:" + strings.Repeat("e", 64)
	content := `{"v":1,"pad":"` + strings.Repeat("x", (2<<20)-256) + `"}`
	for pageNo := int64(1); pageNo <= 8; pageNo++ {
		page, ok, err := repo.SavePage(InkPageWrite{
			UserID: ownerID, DocKind: "file", DocKey: key, DocTitle: "budget",
			PageNo: pageNo, BaseRevision: 0, Content: content, StrokeCount: 1,
		})
		if err != nil || !ok || page.Revision != 1 {
			t.Fatalf("seed real page %d: page=%+v ok=%v err=%v", pageNo, page, ok, err)
		}
	}
	if _, ok, err := repo.SavePage(InkPageWrite{
		UserID: ownerID, DocKind: "file", DocKey: key, PageNo: 9,
		BaseRevision: 0, Content: content, StrokeCount: 1,
	}); !errors.Is(err, ErrInkDocumentTooLarge) || ok {
		t.Fatalf("ninth real page: ok=%v err=%v, want ErrInkDocumentTooLarge", ok, err)
	}
	if _, found, err := repo.FindPage(ownerID, "file", key, 9); err != nil || found {
		t.Fatalf("rejected real page exists=%v err=%v", found, err)
	}
	// Replacing the first page must net out its old bytes, and the transaction
	// must commit the new revision without letting the total creep.
	if page, ok, err := repo.SavePage(InkPageWrite{
		UserID: ownerID, DocKind: "file", DocKey: key, PageNo: 1,
		BaseRevision: 1, Content: content, StrokeCount: 1,
	}); err != nil || !ok || page.Revision != 2 {
		t.Fatalf("real same-size replacement: page=%+v ok=%v err=%v", page, ok, err)
	}
	index, err := repo.ListPageIndex(ownerID, "file", key)
	if err != nil {
		t.Fatal(err)
	}
	if len(index.Pages) != 8 || index.Pages[0].Revision != 2 || index.TotalBytes <= 16<<20-(8<<12) {
		t.Fatalf("real metadata index = %+v", index)
	}
	if index.Pages[7].PageNo != 8 || index.Pages[7].Revision != 1 {
		t.Fatalf("real metadata ordering = %+v", index.Pages)
	}
}
