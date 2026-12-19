package datum

import (
	"errors"
	"fmt"

	"github.com/GoAdminGroup/go-admin/modules/db"
)

const InkDocumentMaxContentBytes int64 = 16 << 20

var ErrInkDocumentTooLarge = errors.New("ink document content exceeds limit")

// InkRepo owns ptmj_ink_page: one row per (user, document, page) holding the
// account-private handwriting layer drawn over a document. The server treats
// content as an opaque client document (only size/shape are validated by the
// handler); revision is the server-side optimistic-concurrency counter and is
// unrelated to any counter inside the content.
type InkRepo struct {
	conn db.Connection
}

func NewInkRepo(conn db.Connection) *InkRepo {
	return &InkRepo{conn: conn}
}

// InkPage is one stored page layer.
type InkPage struct {
	UserID      int64
	DocKind     string
	DocKey      string
	DocTitle    string
	PageNo      int64
	Revision    int64
	Content     string
	ContentSize int64
	StrokeCount int64
	CreateTime  string
	UpdateTime  string
}

// InkDocument summarizes one annotated document of a user.
type InkDocument struct {
	DocKind     string
	DocKey      string
	DocTitle    string
	PageCount   int64
	StrokeCount int64
	UpdateTime  string
}

// InkPageMeta is the content-free view of a stored page used by the index and
// lazy loaders. It deliberately has no Content field.
type InkPageMeta struct {
	PageNo      int64
	Revision    int64
	ContentSize int64
	StrokeCount int64
	UpdateTime  string
}

// InkDocumentIndex is the metadata-only index of a user's document.
type InkDocumentIndex struct {
	Pages      []InkPageMeta
	TotalBytes int64
}

// InkPageWrite carries a conditional page save.
type InkPageWrite struct {
	UserID       int64
	DocKind      string
	DocKey       string
	DocTitle     string
	PageNo       int64
	BaseRevision int64
	Content      string
	StrokeCount  int64
}

const inkPageColumns = `user_id, doc_kind, doc_key, doc_title, page_no, revision, content, content_size, stroke_count, create_time, update_time`

func scanInkPage(row map[string]interface{}) InkPage {
	return InkPage{
		UserID:      ScanInt64(row["user_id"]),
		DocKind:     ScanString(row["doc_kind"]),
		DocKey:      ScanString(row["doc_key"]),
		DocTitle:    ScanString(row["doc_title"]),
		PageNo:      ScanInt64(row["page_no"]),
		Revision:    ScanInt64(row["revision"]),
		Content:     ScanString(row["content"]),
		ContentSize: ScanInt64(row["content_size"]),
		StrokeCount: ScanInt64(row["stroke_count"]),
		CreateTime:  ScanString(row["create_time"]),
		UpdateTime:  ScanString(row["update_time"]),
	}
}

// ListPages returns every stored page of one document owned by userID,
// ordered by page number.
func (r *InkRepo) ListPages(userID int64, docKind, docKey string) ([]InkPage, error) {
	footprint, err := r.conn.Query(`SELECT count(*) AS page_count, coalesce(sum(content_size), 0) AS content_bytes
		FROM ptmj_ink_page WHERE user_id = ? AND doc_kind = ? AND doc_key = ?`, userID, docKind, docKey)
	if err != nil {
		return nil, err
	}
	if len(footprint) > 0 && ScanInt64(footprint[0]["content_bytes"]) > InkDocumentMaxContentBytes {
		return nil, ErrInkDocumentTooLarge
	}
	rows, err := r.conn.Query(`SELECT `+inkPageColumns+` FROM ptmj_ink_page
		WHERE user_id = ? AND doc_kind = ? AND doc_key = ? ORDER BY page_no ASC`, userID, docKind, docKey)
	if err != nil {
		return nil, err
	}
	pages := make([]InkPage, 0, len(rows))
	for _, row := range rows {
		pages = append(pages, scanInkPage(row))
	}
	return pages, nil
}

// ListPageIndex returns every stored page's metadata without selecting Content.
// Reads do not reject a legacy row that already exceeds 16 MiB: the index stays
// available so the client can still inspect the document and open individual
// pages. New writes are bounded atomically in SavePage.
func (r *InkRepo) ListPageIndex(userID int64, docKind, docKey string) (InkDocumentIndex, error) {
	rows, err := r.conn.Query(`SELECT page_no, revision, content_size, stroke_count, update_time
		FROM ptmj_ink_page WHERE user_id = ? AND doc_kind = ? AND doc_key = ?
		ORDER BY page_no ASC`, userID, docKind, docKey)
	if err != nil {
		return InkDocumentIndex{}, err
	}
	index := InkDocumentIndex{Pages: make([]InkPageMeta, 0, len(rows))}
	for _, row := range rows {
		page := InkPageMeta{
			PageNo:      ScanInt64(row["page_no"]),
			Revision:    ScanInt64(row["revision"]),
			ContentSize: ScanInt64(row["content_size"]),
			StrokeCount: ScanInt64(row["stroke_count"]),
			UpdateTime:  ScanString(row["update_time"]),
		}
		index.Pages = append(index.Pages, page)
		index.TotalBytes += page.ContentSize
	}
	return index, nil
}

// FindPage loads one page of the owner; found is false when the row is absent.
func (r *InkRepo) FindPage(userID int64, docKind, docKey string, pageNo int64) (InkPage, bool, error) {
	rows, err := r.conn.Query(`SELECT `+inkPageColumns+` FROM ptmj_ink_page
		WHERE user_id = ? AND doc_kind = ? AND doc_key = ? AND page_no = ?`, userID, docKind, docKey, pageNo)
	if err != nil {
		return InkPage{}, false, err
	}
	if len(rows) == 0 {
		return InkPage{}, false, nil
	}
	return scanInkPage(rows[0]), true, nil
}

// SavePage writes a page only when the stored revision still equals BaseRevision
// (0 = the page must not exist yet). ok is false on a revision conflict.
//
// A transaction-scoped PostgreSQL advisory lock keyed by user and document
// serialises page saves for one document. The cumulative byte check and the
// conditional write therefore cannot be interleaved by two pages/accounts:
// total - replaced page + new page must stay within InkDocumentMaxContentBytes.
// The transaction is rolled back when the limit is hit or the revision moved.
func (r *InkRepo) SavePage(write InkPageWrite) (InkPage, bool, error) {
	tx := r.conn.BeginTx()
	if tx == nil {
		return InkPage{}, false, errors.New("begin ink save transaction failed")
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if _, err := r.conn.QueryWithTx(tx,
		`SELECT pg_advisory_xact_lock(hashtext('ptmj_ink_page'), hashtext(?))`,
		inkDocumentLockKey(write.UserID, write.DocKind, write.DocKey)); err != nil {
		return InkPage{}, false, err
	}
	existingRows, err := r.conn.QueryWithTx(tx, `SELECT content_size FROM ptmj_ink_page
		WHERE user_id = ? AND doc_kind = ? AND doc_key = ? AND page_no = ?`,
		write.UserID, write.DocKind, write.DocKey, write.PageNo)
	if err != nil {
		return InkPage{}, false, err
	}
	var replaced int64
	if len(existingRows) > 0 {
		replaced = ScanInt64(existingRows[0]["content_size"])
	}
	totalRows, err := r.conn.QueryWithTx(tx, `SELECT coalesce(sum(content_size), 0) AS content_bytes
		FROM ptmj_ink_page WHERE user_id = ? AND doc_kind = ? AND doc_key = ?`,
		write.UserID, write.DocKind, write.DocKey)
	if err != nil {
		return InkPage{}, false, err
	}
	var total int64
	if len(totalRows) > 0 {
		total = ScanInt64(totalRows[0]["content_bytes"])
	}
	if total-replaced+int64(len(write.Content)) > InkDocumentMaxContentBytes {
		return InkPage{}, false, ErrInkDocumentTooLarge
	}

	var rows []map[string]interface{}
	if write.BaseRevision <= 0 {
		// ON CONFLICT DO NOTHING：并发首存时只有一个成功，另一个拿到 0 行即冲突。
		rows, err = r.conn.QueryWithTx(tx, `INSERT INTO ptmj_ink_page
			(user_id, doc_kind, doc_key, doc_title, page_no, revision, content, content_size, stroke_count, create_time, update_time)
			VALUES (?, ?, ?, ?, ?, 1, ?, ?, ?, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)
			ON CONFLICT (user_id, doc_kind, doc_key, page_no) DO NOTHING
			RETURNING `+inkPageColumns,
			write.UserID, write.DocKind, write.DocKey, write.DocTitle, write.PageNo,
			write.Content, int64(len(write.Content)), write.StrokeCount)
	} else {
		rows, err = r.conn.QueryWithTx(tx, `UPDATE ptmj_ink_page SET
			doc_title = ?, revision = revision + 1, content = ?, content_size = ?, stroke_count = ?, update_time = CURRENT_TIMESTAMP
			WHERE user_id = ? AND doc_kind = ? AND doc_key = ? AND page_no = ? AND revision = ?
			RETURNING `+inkPageColumns,
			write.DocTitle, write.Content, int64(len(write.Content)), write.StrokeCount,
			write.UserID, write.DocKind, write.DocKey, write.PageNo, write.BaseRevision)
	}
	if err != nil {
		return InkPage{}, false, err
	}
	if len(rows) == 0 {
		return InkPage{}, false, nil
	}
	saved := scanInkPage(rows[0])
	if err := tx.Commit(); err != nil {
		return InkPage{}, false, err
	}
	committed = true
	return saved, true, nil
}

func inkDocumentLockKey(userID int64, docKind, docKey string) string {
	return fmt.Sprintf("%d:%d:%s:%s", userID, len(docKind), docKind, docKey)
}

// DeleteDocument removes every page of one document owned by userID and
// reports how many rows went away.
func (r *InkRepo) DeleteDocument(userID int64, docKind, docKey string) (int64, error) {
	result, err := r.conn.Exec(`DELETE FROM ptmj_ink_page WHERE user_id = ? AND doc_kind = ? AND doc_key = ?`,
		userID, docKind, docKey)
	if err != nil {
		return 0, err
	}
	affected, _ := result.RowsAffected()
	return affected, nil
}

// ListDocuments pages through the owner's annotated documents, newest first.
// Pages cleared to zero strokes keep their row (revision stays monotonic) but
// do not count as annotated; documents with no strokes left are omitted.
func (r *InkRepo) ListDocuments(userID int64, page, size int) (Page, error) {
	if page < 1 {
		page = 1
	}
	if size < 1 {
		size = 20
	}
	countRows, err := r.conn.Query(`SELECT count(*) AS count FROM (
		SELECT 1 FROM ptmj_ink_page WHERE user_id = ? GROUP BY doc_kind, doc_key HAVING sum(stroke_count) > 0
	) AS ink_docs`, userID)
	if err != nil {
		return Page{}, err
	}
	var total int64
	if len(countRows) > 0 {
		total = ScanInt64(countRows[0]["count"])
	}
	rows, err := r.conn.Query(`SELECT doc_kind, doc_key,
		(array_agg(doc_title ORDER BY update_time DESC, page_no DESC))[1] AS doc_title,
		sum(CASE WHEN stroke_count > 0 THEN 1 ELSE 0 END) AS page_count,
		sum(stroke_count) AS stroke_count, max(update_time) AS update_time
		FROM ptmj_ink_page WHERE user_id = ?
		GROUP BY doc_kind, doc_key HAVING sum(stroke_count) > 0
		ORDER BY max(update_time) DESC, doc_kind ASC, doc_key ASC LIMIT ? OFFSET ?`, userID, size, (page-1)*size)
	if err != nil {
		return Page{}, err
	}
	documents := make([]InkDocument, 0, len(rows))
	for _, row := range rows {
		documents = append(documents, InkDocument{
			DocKind:     ScanString(row["doc_kind"]),
			DocKey:      ScanString(row["doc_key"]),
			DocTitle:    ScanString(row["doc_title"]),
			PageCount:   ScanInt64(row["page_count"]),
			StrokeCount: ScanInt64(row["stroke_count"]),
			UpdateTime:  ScanString(row["update_time"]),
		})
	}
	return Page{Items: documents, Total: total, Page: page, PageSize: size}, nil
}
