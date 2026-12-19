package datum

import (
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/GoAdminGroup/go-admin/modules/db"
	_ "github.com/lib/pq"
	_ "github.com/mattn/go-sqlite3"
)

// schemaSQLConnection adapts database/sql to the db.Connection interface the
// repositories use, so SQLite/PostgreSQL regressions can exercise real SQL.
type schemaSQLConnection struct {
	db.Connection
	database *sql.DB
}

func (c *schemaSQLConnection) Exec(query string, args ...interface{}) (sql.Result, error) {
	return c.database.Exec(query, args...)
}

func (c *schemaSQLConnection) Query(query string, args ...interface{}) ([]map[string]interface{}, error) {
	rows, err := c.database.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	result := []map[string]interface{}{}
	for rows.Next() {
		values, targets := make([]interface{}, len(columns)), make([]interface{}, len(columns))
		for index := range values {
			targets[index] = &values[index]
		}
		if err := rows.Scan(targets...); err != nil {
			return nil, err
		}
		row := make(map[string]interface{}, len(columns))
		for index, column := range columns {
			row[column] = values[index]
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

func (c *schemaSQLConnection) BeginTx() *sql.Tx {
	tx, err := c.database.Begin()
	if err != nil {
		return nil
	}
	return tx
}

func (c *schemaSQLConnection) QueryWithTx(tx *sql.Tx, query string, args ...interface{}) ([]map[string]interface{}, error) {
	rows, err := tx.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	result := []map[string]interface{}{}
	for rows.Next() {
		values, targets := make([]interface{}, len(columns)), make([]interface{}, len(columns))
		for index := range values {
			targets[index] = &values[index]
		}
		if err := rows.Scan(targets...); err != nil {
			return nil, err
		}
		row := make(map[string]interface{}, len(columns))
		for index, column := range columns {
			row[column] = values[index]
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

func (c *schemaSQLConnection) ExecWithTx(tx *sql.Tx, query string, args ...interface{}) (sql.Result, error) {
	return tx.Exec(query, args...)
}

// 双键表上 A、B 各自收藏同一书签后，取消 A 只删 A 的关联；
// 重复取消与未关联删除按 ErrNotFound 处理。
func TestBookmarkFavoritesSQLitePreservesOtherUsers(t *testing.T) {
	database, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	database.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = database.Close() })
	if _, err := database.Exec(`CREATE TABLE ptmj_bookmark_favorite (
		bookmark_id INTEGER NOT NULL, user_id INTEGER NOT NULL, PRIMARY KEY (bookmark_id, user_id))`); err != nil {
		t.Fatal(err)
	}
	repo := NewBookmarkFavoriteRepo(&schemaSQLConnection{database: database})
	for _, userID := range []int64{7, 8} {
		if err := repo.Add(100, userID); err != nil {
			t.Fatalf("user %d cannot favorite the same bookmark: %v", userID, err)
		}
	}
	if err := repo.Remove(100, 7); err != nil {
		t.Fatal(err)
	}
	if exists, err := repo.Exists(100, 8); err != nil || !exists {
		t.Fatalf("removing user 7 affected user 8: exists=%v, err=%v", exists, err)
	}
	if exists, err := repo.Exists(100, 7); err != nil || exists {
		t.Fatalf("user 7 favorite still exists: exists=%v, err=%v", exists, err)
	}
	if err := repo.Remove(100, 7); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing favorite error=%v", err)
	}
}

// migrationPostgres dials the opt-in isolated migration database; the name
// prefix is a hard guard against pointing this at real business data.
func migrationPostgres(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("KADMIN_TEST_MIGRATION_DSN")
	if dsn == "" {
		t.Skip("set KADMIN_TEST_MIGRATION_DSN to a disposable pezmax_system_migration_* database")
	}
	database, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	database.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = database.Close() })
	var databaseName string
	if err := database.QueryRow("SELECT current_database()").Scan(&databaseName); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(databaseName, "pezmax_system_migration_") {
		t.Fatal("migration regression requires an isolated pezmax_system_migration_* database")
	}
	if _, err := database.Exec("DROP TABLE IF EXISTS public.ptmj_bookmark_favorite"); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`CREATE TABLE public.ptmj_bookmark_favorite (
		bookmark_id INT NOT NULL PRIMARY KEY, user_id INT)`); err != nil {
		t.Fatal(err)
	}
	return database
}

func bookmarkPrimaryKey(t *testing.T, database *sql.DB) string {
	t.Helper()
	var definition string
	if err := database.QueryRow(`SELECT pg_get_constraintdef(oid) FROM pg_constraint
		WHERE conrelid = 'public.ptmj_bookmark_favorite'::regclass AND contype = 'p'`).Scan(&definition); err != nil {
		t.Fatal(err)
	}
	return definition
}

// 旧单列主键迁移：保留数据、支持第二用户收藏同一书签、重复启动幂等。
func TestBookmarkFavoritePostgresMigrationPreservesDataAndIsIdempotent(t *testing.T) {
	database := migrationPostgres(t)
	if _, err := database.Exec("INSERT INTO public.ptmj_bookmark_favorite VALUES (100, 7)"); err != nil {
		t.Fatal(err)
	}
	connection := &schemaSQLConnection{database: database}
	for pass := 0; pass < 2; pass++ {
		if err := EnsureSchema(connection); err != nil {
			t.Fatalf("startup %d: %v", pass+1, err)
		}
	}
	if key := bookmarkPrimaryKey(t, database); key != "PRIMARY KEY (bookmark_id, user_id)" {
		t.Fatalf("migrated key = %s", key)
	}
	if _, err := database.Exec("INSERT INTO public.ptmj_bookmark_favorite VALUES (100, 8)"); err != nil {
		t.Fatalf("second user cannot save the same bookmark: %v", err)
	}
	if err := EnsureSchema(connection); err != nil {
		t.Fatalf("repeated startup: %v", err)
	}
	var rows int
	if err := database.QueryRow("SELECT count(*) FROM public.ptmj_bookmark_favorite WHERE bookmark_id = 100 AND user_id IN (7, 8)").Scan(&rows); err != nil || rows != 2 {
		t.Fatalf("migration did not preserve both associations: rows=%d, err=%v", rows, err)
	}
}

// NULL 属主明确失败：原主键与数据原样保留，不猜测属主。
func TestBookmarkFavoritePostgresMigrationRefusesNullOwnersWithoutDataLoss(t *testing.T) {
	database := migrationPostgres(t)
	if _, err := database.Exec("INSERT INTO public.ptmj_bookmark_favorite VALUES (100, 7), (101, NULL)"); err != nil {
		t.Fatal(err)
	}
	err := EnsureSchema(&schemaSQLConnection{database: database})
	if err == nil || !strings.Contains(err.Error(), "NULL user_id") {
		t.Fatalf("ownerless migration error = %v", err)
	}
	if key := bookmarkPrimaryKey(t, database); key != "PRIMARY KEY (bookmark_id)" {
		t.Fatalf("failed migration changed original key: %s", key)
	}
	var rows, nulls int
	if err := database.QueryRow("SELECT count(*), count(*) FILTER (WHERE user_id IS NULL) FROM public.ptmj_bookmark_favorite").Scan(&rows, &nulls); err != nil || rows != 2 || nulls != 1 {
		t.Fatalf("failed migration changed legacy rows: rows=%d, nulls=%d, err=%v", rows, nulls, err)
	}
}

// 已存在的合法逆序联合主键被接受且不被改动。
func TestBookmarkFavoritePostgresMigrationAcceptsReverseCompositeKeyOrder(t *testing.T) {
	database := migrationPostgres(t)
	if _, err := database.Exec(`ALTER TABLE public.ptmj_bookmark_favorite DROP CONSTRAINT ptmj_bookmark_favorite_pkey;
		ALTER TABLE public.ptmj_bookmark_favorite ADD PRIMARY KEY (user_id, bookmark_id);
		INSERT INTO public.ptmj_bookmark_favorite VALUES (100, 7)`); err != nil {
		t.Fatal(err)
	}
	if err := EnsureSchema(&schemaSQLConnection{database: database}); err != nil {
		t.Fatalf("valid reverse-order composite key rejected: %v", err)
	}
	if key := bookmarkPrimaryKey(t, database); key != "PRIMARY KEY (user_id, bookmark_id)" {
		t.Fatalf("valid existing composite key was changed: %s", key)
	}
	if _, err := database.Exec("INSERT INTO public.ptmj_bookmark_favorite VALUES (100, 8)"); err != nil {
		t.Fatalf("second user favorite failed: %v", err)
	}
}

// Go 启动迁移与权威 bootstrap SQL 的收藏主键迁移逻辑必须保持一致。
func TestBookmarkFavoriteMigrationMatchesBootstrapSQL(t *testing.T) {
	bootstrap, err := os.ReadFile("../../../../sql/ptmj_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	normalized := strings.ReplaceAll(string(bootstrap), "\r\n", "\n")
	for name, statement := range map[string]string{
		"bookmark favorite":         bookmarkFavoriteKeyMigration,
		"pending file report":       reportPendingKeyMigration,
		"pending file report index": reportPendingUniqueIndex,
		"bookmark report key":       bookmarkReportKeyMigration,
		"bookmark report index":     bookmarkReportPendingUniqueIndex,
		"file download dedupe":      fileDownloadKeyMigration,
		"file download index":       fileDownloadUniqueIndex,
	} {
		if !strings.Contains(normalized, statement) {
			t.Fatalf("startup and bootstrap SQL %s migration differ", name)
		}
	}
}

// 待审报告唯一性只约束 result='0'：pending 重复被局部唯一索引拒绝，
// 结案后保留历史并允许新的 pending；SetResult/DeleteOwn 只处理 pending。
func TestReportRepoPendingOnlyLifecycleSQLite(t *testing.T) {
	database, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	database.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = database.Close() })
	if _, err := database.Exec(`CREATE TABLE ptmj_report (
		report_id INTEGER PRIMARY KEY AUTOINCREMENT,
		file_id INTEGER NOT NULL, user_id INTEGER NOT NULL,
		reason TEXT NOT NULL, result TEXT DEFAULT '0',
		create_by TEXT, create_time TEXT, update_by TEXT, update_time TEXT, remark TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`CREATE UNIQUE INDEX uk_report_pending_file_user
		ON ptmj_report (file_id, user_id) WHERE result = '0'`); err != nil {
		t.Fatal(err)
	}
	repo := NewReportRepo(&schemaSQLConnection{database: database})
	// SQLite bundled here lacks RETURNING, so seed rows directly while still
	// exercising the real pending-only index and repository predicates.
	if _, err := database.Exec(`INSERT INTO ptmj_report (report_id, file_id, user_id, reason, result, remark)
		VALUES (1, 1001, 7, 'first', '0', 'r1')`); err != nil {
		t.Fatalf("insert first pending: %v", err)
	}
	if _, err := database.Exec(`INSERT INTO ptmj_report (report_id, file_id, user_id, reason, result)
		VALUES (2, 1001, 7, 'duplicate', '0')`); err == nil {
		t.Fatal("second pending report should hit the partial unique index")
	}
	if err := repo.SetResult(1, "1", "admin:1", "confirmed"); err != nil {
		t.Fatal(err)
	}
	if err := repo.SetResult(1, "2", "admin:1", "re-judge"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("closed report re-audit err = %v, want ErrNotFound", err)
	}
	if err := repo.DeleteOwn(1, 7); !errors.Is(err, ErrNotFound) {
		t.Fatalf("closed report delete err = %v, want ErrNotFound", err)
	}
	if _, err := database.Exec(`INSERT INTO ptmj_report (report_id, file_id, user_id, reason, result)
		VALUES (3, 1001, 7, 'new after close', '0')`); err != nil {
		t.Fatalf("new pending after closed history failed: %v", err)
	}
	pending, found, err := repo.FindByFileAndReporter(1001, 7)
	if err != nil || !found || pending.ReportID != 3 {
		t.Fatalf("FindByFileAndReporter = (%+v, %v, %v), want pending id 3", pending, found, err)
	}
	if err := repo.DeleteOwn(3, 7); err != nil {
		t.Fatalf("delete own pending: %v", err)
	}
	_, found, err = repo.FindByFileAndReporter(1001, 7)
	if err != nil || found {
		t.Fatalf("pending report still visible after delete: found=%v err=%v", found, err)
	}
}

func TestBookmarkReportRepoPendingOnlyLifecycleSQLite(t *testing.T) {
	database, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	database.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = database.Close() })
	if _, err := database.Exec(`CREATE TABLE ptmj_bookmark_report (
		report_id INTEGER PRIMARY KEY AUTOINCREMENT,
		bookmark_id INTEGER NOT NULL, user_id INTEGER NOT NULL,
		reason TEXT NOT NULL, result TEXT NOT NULL DEFAULT '0',
		create_by TEXT, create_time TEXT, update_by TEXT, update_time TEXT, remark TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`CREATE UNIQUE INDEX uk_bookmark_report_pending_bookmark_user
		ON ptmj_bookmark_report (bookmark_id, user_id) WHERE result = '0'`); err != nil {
		t.Fatal(err)
	}
	repo := NewBookmarkReportRepo(&schemaSQLConnection{database: database})
	if _, err := database.Exec(`INSERT INTO ptmj_bookmark_report (report_id, bookmark_id, user_id, reason, result)
		VALUES (1, 55, 7, 'broken', '0')`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO ptmj_bookmark_report (report_id, bookmark_id, user_id, reason, result)
		VALUES (2, 55, 7, 'duplicate', '0')`); err == nil {
		t.Fatal("second pending bookmark report should hit the partial unique index")
	}
	count, err := repo.PendingCountByBookmark(55)
	if err != nil || count != 1 {
		t.Fatalf("PendingCountByBookmark = (%d, %v)", count, err)
	}
	if err := repo.SetResult(1, "2", "admin:1", "not guilty"); err != nil {
		t.Fatal(err)
	}
	if err := repo.SetResult(1, "1", "admin:1", "again"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("closed bookmark report re-audit err = %v, want ErrNotFound", err)
	}
	if err := repo.DeleteOwn(1, 7); !errors.Is(err, ErrNotFound) {
		t.Fatalf("closed bookmark report delete err = %v, want ErrNotFound", err)
	}
	count, err = repo.PendingCountByBookmark(55)
	if err != nil || count != 0 {
		t.Fatalf("PendingCountByBookmark after close = (%d, %v)", count, err)
	}
	if _, err := database.Exec(`INSERT INTO ptmj_bookmark_report (report_id, bookmark_id, user_id, reason, result)
		VALUES (3, 55, 7, 'new after close', '0')`); err != nil {
		t.Fatalf("new pending bookmark report after closed history failed: %v", err)
	}
	pending, found, err := repo.FindByReporterAndBookmark(55, 7)
	if err != nil || !found || pending.ReportID != 3 {
		t.Fatalf("FindByReporterAndBookmark = (%+v, %v, %v), want 3", pending, found, err)
	}
	if err := repo.DeleteOwn(3, 7); err != nil {
		t.Fatal(err)
	}
}

// 下载记录 (file_id,user_id) 唯一 + upsert；历史重复行按文件分组时
// total、rows 与 CountByUser 必须同为去重后的文件数。
func TestDownloadRepoUniqueAndGroupingSQLite(t *testing.T) {
	open := func(index bool) *sql.DB {
		database, err := sql.Open("sqlite3", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		database.SetMaxOpenConns(1)
		t.Cleanup(func() { _ = database.Close() })
		if _, err := database.Exec(`CREATE TABLE ptmj_file_download (
			download_id INTEGER PRIMARY KEY AUTOINCREMENT,
			file_id INTEGER NOT NULL, user_id INTEGER NOT NULL,
			creat_by TEXT, creat_time TEXT, update_by TEXT, update_time TEXT, remark TEXT)`); err != nil {
			t.Fatal(err)
		}
		if index {
			if _, err := database.Exec(`CREATE UNIQUE INDEX uk_file_download_file_user
				ON ptmj_file_download (file_id, user_id)`); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := database.Exec(`CREATE TABLE ptmj_file (
			file_id INTEGER NOT NULL, user_id INTEGER NOT NULL, file_name TEXT, file_url TEXT,
			file_size INTEGER, file_format TEXT, file_year INTEGER, file_type INTEGER,
			file_school TEXT, file_subject TEXT, reviewer TEXT, file_status INTEGER DEFAULT 1,
			del_flag INTEGER DEFAULT 0, create_by TEXT, create_time TEXT, update_by TEXT,
			update_time TEXT, remark TEXT, PRIMARY KEY (file_id, user_id))`); err != nil {
			t.Fatal(err)
		}
		if _, err := database.Exec(`INSERT INTO ptmj_file
			(file_id, user_id, file_name, file_url, file_subject, create_time)
			VALUES (1001, 7, '试卷A.pdf', 'http://x/ptmj/a.pdf', 'math', '2026-01-01 00:00:00')`); err != nil {
			t.Fatal(err)
		}
		return database
	}

	uniqueDB := open(true)
	repo := NewDownloadRepo(&schemaSQLConnection{database: uniqueDB})
	if err := repo.Create(1001, 7); err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(1001, 7); err != nil {
		t.Fatalf("repeated download upsert: %v", err)
	}
	var rows int
	if err := uniqueDB.QueryRow("SELECT count(*) FROM ptmj_file_download WHERE file_id = 1001 AND user_id = 7").Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("rows after repeated create = %d, err = %v", rows, err)
	}
	if total, err := repo.CountByUser(7); err != nil || total != 1 {
		t.Fatalf("CountByUser = (%d, %v)", total, err)
	}
	if err := repo.Delete(1001, 7); err != nil {
		t.Fatal(err)
	}
	if err := repo.Delete(1001, 7); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete err = %v, want ErrNotFound", err)
	}

	legacyDB := open(false)
	if _, err := legacyDB.Exec(`INSERT INTO ptmj_file_download
		(download_id, file_id, user_id, creat_time, remark) VALUES
		(20, 1001, 7, '2026-01-01 00:00:00', 'old note'),
		(21, 1001, 7, '2026-02-01 00:00:00', 'newer note')`); err != nil {
		t.Fatal(err)
	}
	legacyRepo := NewDownloadRepo(&schemaSQLConnection{database: legacyDB})
	total, err := legacyRepo.CountByUser(7)
	if err != nil || total != 1 {
		t.Fatalf("legacy CountByUser = (%d, %v)", total, err)
	}
	page, err := legacyRepo.ListByUser(7, 1, 20)
	if err != nil {
		t.Fatal(err)
	}
	items := page.Items.([]DownloadedFile)
	if page.Total != 1 || len(items) != 1 || items[0].FirstDownloadTime != "2026-01-01 00:00:00" {
		t.Fatalf("legacy ListByUser = total %d items %+v", page.Total, items)
	}
}

// Opt-in PG test: legacy duplicate rows are converged (history kept, one
// pending/one download), old bookmark-report unique constraint is dropped and
// partial/unique indexes enforce the new invariants idempotently.
func TestPendingAndDownloadPostgresMigrations(t *testing.T) {
	database := migrationPostgres(t)
	for _, statement := range []string{
		"DROP TABLE IF EXISTS public.ptmj_report",
		"DROP TABLE IF EXISTS public.ptmj_bookmark_report",
		"DROP TABLE IF EXISTS public.ptmj_file_download",
		`CREATE TABLE public.ptmj_report (
			report_id bigint GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
			file_id bigint NOT NULL, user_id bigint NOT NULL, reason varchar(500) NOT NULL,
			result char(1) DEFAULT '0', create_by varchar(64), create_time timestamp,
			update_by varchar(64), update_time timestamp, remark varchar(255))`,
		`INSERT INTO public.ptmj_report (report_id, file_id, user_id, reason, result, remark) VALUES
			(1, 1001, 7, 'first', '0', 'old note'),
			(2, 1001, 7, 'second', '0', 'new note'),
			(3, 1001, 7, 'closed', '1', 'kept')`,
		`CREATE TABLE public.ptmj_bookmark_report (
			report_id bigint GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
			bookmark_id bigint NOT NULL, user_id bigint NOT NULL, reason varchar(500) NOT NULL,
			result char(1) NOT NULL DEFAULT '0', create_by varchar(64),
			create_time timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
			update_by varchar(64), update_time timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
			remark varchar(500),
			CONSTRAINT uk_user_bookmark UNIQUE (user_id, bookmark_id))`,
		`INSERT INTO public.ptmj_bookmark_report (bookmark_id, user_id, reason, result) VALUES (55, 7, 'history', '2')`,
		`CREATE TABLE public.ptmj_file_download (
			download_id bigint GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
			file_id bigint NOT NULL, user_id bigint NOT NULL, creat_by varchar(64),
			creat_time timestamp, update_by varchar(64), update_time timestamp, remark varchar(500))`,
		`INSERT INTO public.ptmj_file_download (download_id, file_id, user_id, creat_time, remark, update_by) VALUES
			(10, 1001, 7, '2026-01-01 00:00:00', 'earliest remark', 'u1'),
			(11, 1001, 7, '2026-02-01 00:00:00', NULL, 'u2'),
			(12, 1002, 7, '2026-02-01 00:00:00', 'other file', 'u1')`,
	} {
		if _, err := database.Exec(statement); err != nil {
			t.Fatalf("legacy setup %q: %v", statement, err)
		}
	}
	connection := &schemaSQLConnection{database: database}
	for pass := 0; pass < 2; pass++ {
		if err := EnsureSchema(connection); err != nil {
			t.Fatalf("startup %d: %v", pass+1, err)
		}
	}

	var pending, total int
	if err := database.QueryRow(`SELECT count(*) FILTER (WHERE result = '0'), count(*)
		FROM public.ptmj_report WHERE file_id = 1001 AND user_id = 7`).Scan(&pending, &total); err != nil || pending != 1 || total != 3 {
		t.Fatalf("report convergence pending=%d total=%d err=%v", pending, total, err)
	}
	var convergedResult, convergedBy, convergedRemark string
	if err := database.QueryRow(`SELECT result, update_by, remark FROM public.ptmj_report WHERE report_id = 1`).
		Scan(&convergedResult, &convergedBy, &convergedRemark); err != nil ||
		convergedResult != "2" || convergedBy != "system:dedupe" || !strings.Contains(convergedRemark, "old note") {
		t.Fatalf("converged report = (%q, %q, %q) err=%v", convergedResult, convergedBy, convergedRemark, err)
	}
	if _, err := database.Exec(`INSERT INTO public.ptmj_report (file_id, user_id, reason, result) VALUES (1001, 7, 'dup', '0')`); err == nil {
		t.Fatal("partial unique index allowed duplicate pending report")
	}
	if _, err := database.Exec(`UPDATE public.ptmj_report SET result = '1' WHERE report_id = 2`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO public.ptmj_report (file_id, user_id, reason, result) VALUES (1001, 7, 'fresh', '0')`); err != nil {
		t.Fatalf("new pending after closed history rejected: %v", err)
	}

	var oldConstraint int
	if err := database.QueryRow(`SELECT count(*) FROM pg_constraint WHERE conrelid = 'public.ptmj_bookmark_report'::regclass AND conname = 'uk_user_bookmark'`).Scan(&oldConstraint); err != nil || oldConstraint != 0 {
		t.Fatalf("old bookmark report unique constraint remains: %d err=%v", oldConstraint, err)
	}
	if _, err := database.Exec(`INSERT INTO public.ptmj_bookmark_report (bookmark_id, user_id, reason, result) VALUES (55, 7, 'fresh', '0')`); err != nil {
		t.Fatalf("bookmark report after closed history rejected: %v", err)
	}
	if _, err := database.Exec(`INSERT INTO public.ptmj_bookmark_report (bookmark_id, user_id, reason, result) VALUES (55, 7, 'dup', '0')`); err == nil {
		t.Fatal("partial unique index allowed duplicate pending bookmark report")
	}

	var keptID int64
	var keptTime, keptRemark, keptBy string
	if err := database.QueryRow(`SELECT download_id, to_char(creat_time, 'YYYY-MM-DD HH24:MI:SS'), remark, update_by
		FROM public.ptmj_file_download WHERE file_id = 1001 AND user_id = 7`).Scan(&keptID, &keptTime, &keptRemark, &keptBy); err != nil ||
		keptID != 10 || keptTime != "2026-01-01 00:00:00" || keptRemark != "earliest remark" || keptBy != "u2" {
		t.Fatalf("converged download = (%d, %q, %q, %q) err=%v", keptID, keptTime, keptRemark, keptBy, err)
	}
	var otherRows int
	if err := database.QueryRow(`SELECT count(*) FROM public.ptmj_file_download WHERE file_id = 1002 AND user_id = 7`).Scan(&otherRows); err != nil || otherRows != 1 {
		t.Fatalf("unrelated download rows changed: %d err=%v", otherRows, err)
	}
	if _, err := database.Exec(`INSERT INTO public.ptmj_file_download (file_id, user_id) VALUES (1001, 7)`); err == nil {
		t.Fatal("unique download index allowed duplicate file/user row")
	}
}
