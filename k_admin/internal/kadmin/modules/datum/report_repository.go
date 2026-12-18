package datum

import (
	"errors"

	"github.com/GoAdminGroup/go-admin/internal/kadmin/platform/pagination"
	"github.com/GoAdminGroup/go-admin/modules/db"
)

// ReportRepo owns ptmj_report (file reports). result: 0 pending,
// 1 confirmed, 2 dismissed; the audit timeline is submodule concern —
// this layer stores the current verdict and its timestamps.
type ReportRepo struct {
	conn db.Connection
}

func NewReportRepo(conn db.Connection) *ReportRepo {
	return &ReportRepo{conn: conn}
}

func (r *ReportRepo) Create(fileID, userID int64, reason, remark string) (int64, error) {
	rows, err := r.conn.Query(`INSERT INTO ptmj_report (file_id, user_id, reason, result, remark, create_by, create_time, update_by, update_time)
		VALUES (?, ?, ?, '0', ?, ?, CURRENT_TIMESTAMP, ?, CURRENT_TIMESTAMP) RETURNING report_id`,
		fileID, userID, reason, remark, userID, userID)
	if err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, errReportNoID
	}
	return ScanInt64(rows[0]["report_id"]), nil
}

func (r *ReportRepo) FindByID(reportID int64) (Report, bool, error) {
	rows, err := r.conn.Query(`SELECT report_id, file_id, user_id, reason, result, create_by, create_time, update_by, update_time, remark
		FROM ptmj_report WHERE report_id = ?`, reportID)
	if err != nil {
		return Report{}, false, err
	}
	if len(rows) == 0 {
		return Report{}, false, nil
	}
	return scanReport(rows[0]), true, nil
}

// FindByFileAndReporter detects a pending report of one file by one user.
// Closed history must not block a fresh report after the previous case was
// decided; the pending-only partial unique index backs this filter up.
func (r *ReportRepo) FindByFileAndReporter(fileID, userID int64) (Report, bool, error) {
	rows, err := r.conn.Query(`SELECT report_id, file_id, user_id, reason, result, create_by, create_time, update_by, update_time, remark
		FROM ptmj_report WHERE file_id = ? AND user_id = ? AND result = '0'
		ORDER BY report_id DESC LIMIT 1`, fileID, userID)
	if err != nil {
		return Report{}, false, err
	}
	if len(rows) == 0 {
		return Report{}, false, nil
	}
	return scanReport(rows[0]), true, nil
}

// ListByFile feeds the report timeline view (newest first).
func (r *ReportRepo) ListByFile(fileID int64) ([]Report, error) {
	rows, err := r.conn.Query(`SELECT report_id, file_id, user_id, reason, result, create_by, create_time, update_by, update_time, remark
		FROM ptmj_report WHERE file_id = ? ORDER BY report_id DESC`, fileID)
	if err != nil {
		return nil, err
	}
	reports := make([]Report, 0, len(rows))
	for _, row := range rows {
		reports = append(reports, scanReport(row))
	}
	return reports, nil
}

// ReportedFile is one row of the desktop "my reports" feedback list: the
// report plus enough target context for the UI to render what was reported
// and the current verdict.
type ReportedFile struct {
	Report
	FileName    string `json:"fileName"`
	FileSubject string `json:"fileSubject"`
	FileSchool  string `json:"fileSchool"`
}

// ListByReporter pages the reports one user filed, joined with the target
// file rows so the desktop can show feedback (result 0/1/2) in context.
func (r *ReportRepo) ListByReporter(userID int64, page, size int) (Page, error) {
	page, size = normalizePage(page, size)
	offset, err := pagination.Offset(page, size)
	if err != nil {
		return Page{}, err
	}
	const where = "WHERE rp.user_id = ?"
	args := []interface{}{userID}

	countRows, err := r.conn.Query(`SELECT count(*) AS count FROM ptmj_report rp `+where, args...)
	if err != nil {
		return Page{}, err
	}
	total := ScanInt64(countRows[0]["count"])

	queryArgs := append(append([]interface{}{}, args...), size, offset)
	rows, err := r.conn.Query(`SELECT rp.report_id, rp.file_id, rp.user_id, rp.reason, rp.result,
			rp.create_by, rp.create_time, rp.update_by, rp.update_time, rp.remark,
			f.file_name, f.file_subject, f.file_school
		FROM ptmj_report rp
		LEFT JOIN ptmj_file f ON f.file_id = rp.file_id AND f.user_id = (SELECT min(user_id) FROM ptmj_file mf WHERE mf.file_id = rp.file_id)
		`+where+`
		ORDER BY rp.report_id DESC
		LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return Page{}, err
	}
	items := make([]ReportedFile, 0, len(rows))
	for _, row := range rows {
		items = append(items, ReportedFile{
			Report:      scanReport(row),
			FileName:    ScanString(row["file_name"]),
			FileSubject: ScanString(row["file_subject"]),
			FileSchool:  ScanString(row["file_school"]),
		})
	}
	return Page{Items: items, Total: total, Page: page, PageSize: size}, nil
}

// ListByResult pages admin moderation queues; only 0/1/2 are valid results.
// An unknown verdict must not degrade into an unfiltered dump of every report.
func (r *ReportRepo) ListByResult(result string, page, size int) (Page, error) {
	page, size = normalizePage(page, size)
	if result != "0" && result != "1" && result != "2" {
		return Page{}, ErrInvalidReportResult
	}
	offset, err := pagination.Offset(page, size)
	if err != nil {
		return Page{}, err
	}
	where := "WHERE result = ?"
	args := []interface{}{result}
	countRows, err := r.conn.Query(`SELECT count(*) AS count FROM ptmj_report `+where, args...)
	if err != nil {
		return Page{}, err
	}
	total := ScanInt64(countRows[0]["count"])
	queryArgs := append(append([]interface{}{}, args...), size, offset)
	rows, err := r.conn.Query(`SELECT report_id, file_id, user_id, reason, result, create_by, create_time, update_by, update_time, remark
		FROM ptmj_report `+where+` ORDER BY report_id DESC LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return Page{}, err
	}
	reports := make([]Report, 0, len(rows))
	for _, row := range rows {
		reports = append(reports, scanReport(row))
	}
	return Page{Items: reports, Total: total, Page: page, PageSize: size}, nil
}

// SetResult records the moderation verdict once: settled reports (result
// '1'/'2') must never be re-judged, so the update is pending-only.
func (r *ReportRepo) SetResult(reportID int64, result, updateBy, remark string) error {
	execResult, err := r.conn.Exec(`UPDATE ptmj_report SET result = ?, update_by = ?, update_time = CURRENT_TIMESTAMP, remark = ?
		WHERE report_id = ? AND result = '0'`, result, updateBy, remark, reportID)
	if err != nil {
		return err
	}
	if affected, _ := execResult.RowsAffected(); affected == 0 {
		return ErrNotFound
	}
	return nil
}

// BookmarkReportRepo owns ptmj_bookmark_report; same shape as ReportRepo
// with the bookmark target and a pending-only unique (bookmark_id, user_id)
// index, so a closed report does not block later submissions.
type BookmarkReportRepo struct {
	conn db.Connection
}

func NewBookmarkReportRepo(conn db.Connection) *BookmarkReportRepo {
	return &BookmarkReportRepo{conn: conn}
}

func (r *BookmarkReportRepo) Create(bookmarkID, userID int64, reason, remark string) (int64, error) {
	rows, err := r.conn.Query(`INSERT INTO ptmj_bookmark_report (bookmark_id, user_id, reason, result, remark, create_by, create_time, update_by, update_time)
		VALUES (?, ?, ?, '0', ?, ?, CURRENT_TIMESTAMP, ?, CURRENT_TIMESTAMP) RETURNING report_id`,
		bookmarkID, userID, reason, remark, userID, userID)
	if err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, errReportNoID
	}
	return ScanInt64(rows[0]["report_id"]), nil
}

func (r *BookmarkReportRepo) FindByID(reportID int64) (BookmarkReport, bool, error) {
	rows, err := r.conn.Query(`SELECT report_id, bookmark_id, user_id, reason, result, create_by, create_time, update_by, update_time, remark
		FROM ptmj_bookmark_report WHERE report_id = ?`, reportID)
	if err != nil {
		return BookmarkReport{}, false, err
	}
	if len(rows) == 0 {
		return BookmarkReport{}, false, nil
	}
	return scanBookmarkReport(rows[0]), true, nil
}

func (r *BookmarkReportRepo) ListByBookmark(bookmarkID int64) ([]BookmarkReport, error) {
	rows, err := r.conn.Query(`SELECT report_id, bookmark_id, user_id, reason, result, create_by, create_time, update_by, update_time, remark
		FROM ptmj_bookmark_report WHERE bookmark_id = ? ORDER BY report_id DESC`, bookmarkID)
	if err != nil {
		return nil, err
	}
	reports := make([]BookmarkReport, 0, len(rows))
	for _, row := range rows {
		reports = append(reports, scanBookmarkReport(row))
	}
	return reports, nil
}

// FindByReporterAndBookmark detects a pending report of one bookmark by one
// user; the pending-only partial unique index backs this up concurrently.
func (r *BookmarkReportRepo) FindByReporterAndBookmark(bookmarkID, userID int64) (BookmarkReport, bool, error) {
	rows, err := r.conn.Query(`SELECT report_id, bookmark_id, user_id, reason, result, create_by, create_time, update_by, update_time, remark
		FROM ptmj_bookmark_report WHERE bookmark_id = ? AND user_id = ? AND result = '0'
		ORDER BY report_id DESC LIMIT 1`, bookmarkID, userID)
	if err != nil {
		return BookmarkReport{}, false, err
	}
	if len(rows) == 0 {
		return BookmarkReport{}, false, nil
	}
	return scanBookmarkReport(rows[0]), true, nil
}

// ReportedBookmark is one row of the desktop "my bookmark reports" feedback
// list: the report plus target context for rendering the verdict.
type ReportedBookmark struct {
	BookmarkReport
	BookmarkTitle string `json:"bookmarkTitle"`
	BookmarkURL   string `json:"bookmarkUrl"`
}

// ListByReporter pages the bookmark reports one user filed, joined with the
// target bookmark rows so the desktop feedback view mirrors the file module.
func (r *BookmarkReportRepo) ListByReporter(userID int64, page, size int) (Page, error) {
	page, size = normalizePage(page, size)
	offset, err := pagination.Offset(page, size)
	if err != nil {
		return Page{}, err
	}
	const where = "WHERE rp.user_id = ?"
	args := []interface{}{userID}

	countRows, err := r.conn.Query(`SELECT count(*) AS count FROM ptmj_bookmark_report rp `+where, args...)
	if err != nil {
		return Page{}, err
	}
	total := ScanInt64(countRows[0]["count"])

	queryArgs := append(append([]interface{}{}, args...), size, offset)
	rows, err := r.conn.Query(`SELECT rp.report_id, rp.bookmark_id, rp.user_id, rp.reason, rp.result,
			rp.create_by, rp.create_time, rp.update_by, rp.update_time, rp.remark,
			b.title, b.url
		FROM ptmj_bookmark_report rp
		LEFT JOIN ptmj_bookmark b ON b.id = rp.bookmark_id
		`+where+`
		ORDER BY rp.report_id DESC
		LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return Page{}, err
	}
	items := make([]ReportedBookmark, 0, len(rows))
	for _, row := range rows {
		items = append(items, ReportedBookmark{
			BookmarkReport: scanBookmarkReport(row),
			BookmarkTitle:  ScanString(row["title"]),
			BookmarkURL:    ScanString(row["url"]),
		})
	}
	return Page{Items: items, Total: total, Page: page, PageSize: size}, nil
}

// ListByResult pages bookmark moderation queues: only 0/1/2 are valid.
func (r *BookmarkReportRepo) ListByResult(result string, page, size int) (Page, error) {
	page, size = normalizePage(page, size)
	if result != "0" && result != "1" && result != "2" {
		return Page{}, ErrInvalidReportResult
	}
	offset, err := pagination.Offset(page, size)
	if err != nil {
		return Page{}, err
	}
	where := "WHERE result = ?"
	args := []interface{}{result}
	countRows, err := r.conn.Query(`SELECT count(*) AS count FROM ptmj_bookmark_report `+where, args...)
	if err != nil {
		return Page{}, err
	}
	total := ScanInt64(countRows[0]["count"])
	queryArgs := append(append([]interface{}{}, args...), size, offset)
	rows, err := r.conn.Query(`SELECT report_id, bookmark_id, user_id, reason, result, create_by, create_time, update_by, update_time, remark
		FROM ptmj_bookmark_report `+where+` ORDER BY report_id DESC LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return Page{}, err
	}
	reports := make([]BookmarkReport, 0, len(rows))
	for _, row := range rows {
		reports = append(reports, scanBookmarkReport(row))
	}
	return Page{Items: reports, Total: total, Page: page, PageSize: size}, nil
}

func (r *BookmarkReportRepo) SetResult(reportID int64, result, updateBy, remark string) error {
	execResult, err := r.conn.Exec(`UPDATE ptmj_bookmark_report SET result = ?, update_by = ?, update_time = CURRENT_TIMESTAMP, remark = ?
		WHERE report_id = ? AND result = '0'`, result, updateBy, remark, reportID)
	if err != nil {
		return err
	}
	if affected, _ := execResult.RowsAffected(); affected == 0 {
		return ErrNotFound
	}
	return nil
}

// PendingCountByBookmark counts the reports still awaiting moderation on one
// bookmark; callers restore status=1 only when this reaches zero.
func (r *BookmarkReportRepo) PendingCountByBookmark(bookmarkID int64) (int64, error) {
	rows, err := r.conn.Query(`SELECT COUNT(*) AS count FROM ptmj_bookmark_report WHERE bookmark_id = ? AND result = '0'`, bookmarkID)
	if err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, nil
	}
	return ScanInt64(rows[0]["count"]), nil
}

var errReportNoID = errors.New("ptmj_report insert returned no id")
var ErrInvalidReportResult = errors.New("invalid report result; expected 0, 1 or 2")

func scanReport(row map[string]interface{}) Report {
	return Report{
		ReportID:   ScanInt64(row["report_id"]),
		FileID:     ScanInt64(row["file_id"]),
		UserID:     ScanInt64(row["user_id"]),
		Reason:     ScanString(row["reason"]),
		Result:     ScanString(row["result"]),
		CreateBy:   ScanString(row["create_by"]),
		CreateTime: ScanString(row["create_time"]),
		UpdateBy:   ScanString(row["update_by"]),
		UpdateTime: ScanString(row["update_time"]),
		Remark:     ScanString(row["remark"]),
	}
}

func scanBookmarkReport(row map[string]interface{}) BookmarkReport {
	return BookmarkReport{
		ReportID:   ScanInt64(row["report_id"]),
		BookmarkID: ScanInt64(row["bookmark_id"]),
		UserID:     ScanInt64(row["user_id"]),
		Reason:     ScanString(row["reason"]),
		Result:     ScanString(row["result"]),
		CreateBy:   ScanString(row["create_by"]),
		CreateTime: ScanString(row["create_time"]),
		UpdateBy:   ScanString(row["update_by"]),
		UpdateTime: ScanString(row["update_time"]),
		Remark:     ScanString(row["remark"]),
	}
}

// UpdateOwn edits reason/remark of one pending report filed by the user.
func (r *ReportRepo) UpdateOwn(reportID, userID int64, reason, remark string) error {
	result, err := r.conn.Exec(`UPDATE ptmj_report SET reason = ?, remark = ?, update_by = ?, update_time = CURRENT_TIMESTAMP
		WHERE report_id = ? AND user_id = ? AND result = '0'`, reason, remark, userID, reportID, userID)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteOwn removes one pending report filed by the user; settled reports stay
// as moderation history.
func (r *ReportRepo) DeleteOwn(reportID, userID int64) error {
	result, err := r.conn.Exec(`DELETE FROM ptmj_report WHERE report_id = ? AND user_id = ? AND result = '0'`, reportID, userID)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateOwn / DeleteOwn bookmark variants.
func (r *BookmarkReportRepo) UpdateOwn(reportID, userID int64, reason, remark string) error {
	result, err := r.conn.Exec(`UPDATE ptmj_bookmark_report SET reason = ?, remark = ?, update_by = ?, update_time = CURRENT_TIMESTAMP
		WHERE report_id = ? AND user_id = ? AND result = '0'`, reason, remark, userID, reportID, userID)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *BookmarkReportRepo) DeleteOwn(reportID, userID int64) error {
	result, err := r.conn.Exec(`DELETE FROM ptmj_bookmark_report WHERE report_id = ? AND user_id = ? AND result = '0'`, reportID, userID)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return ErrNotFound
	}
	return nil
}
