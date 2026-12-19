package datum

import (
	"strings"
	"testing"

	"github.com/GoAdminGroup/go-admin/internal/kadmin/platform/pagination"
)

func capturePaginationArgs(conn *scriptedConn) *[]interface{} {
	var listArgs []interface{}
	conn.on(func(query string, _ []interface{}) bool {
		return strings.Contains(strings.ToLower(query), "select count")
	}, func(_ string, _ []interface{}) ([]map[string]interface{}, error) {
		return []map[string]interface{}{{"count": int64(1)}}, nil
	})
	conn.on(func(query string, _ []interface{}) bool {
		return strings.Contains(query, "LIMIT ? OFFSET ?")
	}, func(_ string, args []interface{}) ([]map[string]interface{}, error) {
		listArgs = append([]interface{}{}, args...)
		return nil, nil
	})
	return &listArgs
}

func toDatumArgInt(value interface{}) int {
	switch typed := value.(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	default:
		return 0
	}
}

func requireSafePaginationArgs(t *testing.T, args []interface{}, wantSize, wantOffset int) {
	t.Helper()
	if len(args) < 2 {
		t.Fatalf("pagination args = %#v, want size/offset", args)
	}
	size := toDatumArgInt(args[len(args)-2])
	offset := toDatumArgInt(args[len(args)-1])
	if size != wantSize || offset != wantOffset {
		t.Fatalf("limit/offset = %d/%d, want %d/%d (args=%#v)", size, offset, wantSize, wantOffset, args)
	}
	if offset < 0 {
		t.Fatalf("negative offset in args %#v", args)
	}
}

func TestDatumRepositoriesClampExtremePage(t *testing.T) {
	extreme := int(^uint(0) >> 1)
	safeOffset := (pagination.MaxPage - 1) * 100

	t.Run("file", func(t *testing.T) {
		conn := newScriptedConn()
		args := capturePaginationArgs(conn)
		page, err := NewFileRepo(conn).List(FileFilter{OnlyApproved: true, Page: extreme, PageSize: 100})
		if err != nil {
			t.Fatal(err)
		}
		if page.Page != pagination.MaxPage || page.PageSize != 100 {
			t.Fatalf("page = %d/%d", page.Page, page.PageSize)
		}
		requireSafePaginationArgs(t, *args, 100, safeOffset)
	})

	t.Run("ebook", func(t *testing.T) {
		conn := newScriptedConn()
		args := capturePaginationArgs(conn)
		page, err := NewEbookRepo(conn).List(EbookFilter{OnlyApproved: true, Page: extreme, PageSize: 100})
		if err != nil {
			t.Fatal(err)
		}
		if page.Page != pagination.MaxPage || page.PageSize != 100 {
			t.Fatalf("page = %d/%d", page.Page, page.PageSize)
		}
		requireSafePaginationArgs(t, *args, 100, safeOffset)
	})

	t.Run("bookmark keeps 1000 page size cap", func(t *testing.T) {
		conn := newScriptedConn()
		args := capturePaginationArgs(conn)
		page, err := NewBookmarkRepo(conn).List(BookmarkFilter{OnlyApproved: true, Page: extreme, PageSize: 1000})
		if err != nil {
			t.Fatal(err)
		}
		if page.Page != pagination.MaxPage || page.PageSize != 1000 {
			t.Fatalf("page = %d/%d", page.Page, page.PageSize)
		}
		requireSafePaginationArgs(t, *args, 1000, (pagination.MaxPage-1)*1000)
	})

	t.Run("reports", func(t *testing.T) {
		conn := newScriptedConn()
		args := capturePaginationArgs(conn)
		page, err := NewReportRepo(conn).ListByResult("0", extreme, 100)
		if err != nil {
			t.Fatal(err)
		}
		if page.Page != pagination.MaxPage {
			t.Fatalf("page = %d", page.Page)
		}
		requireSafePaginationArgs(t, *args, 100, safeOffset)

		conn = newScriptedConn()
		args = capturePaginationArgs(conn)
		page, err = NewBookmarkReportRepo(conn).ListByReporter(7, extreme, 100)
		if err != nil {
			t.Fatal(err)
		}
		if page.Page != pagination.MaxPage {
			t.Fatalf("page = %d", page.Page)
		}
		requireSafePaginationArgs(t, *args, 100, safeOffset)
	})

	t.Run("activity and notifications", func(t *testing.T) {
		conn := newScriptedConn()
		args := capturePaginationArgs(conn)
		page, err := NewDownloadRepo(conn).ListByUser(7, extreme, 100)
		if err != nil {
			t.Fatal(err)
		}
		if page.Page != pagination.MaxPage {
			t.Fatalf("download page = %d", page.Page)
		}
		requireSafePaginationArgs(t, *args, 100, safeOffset)

		conn = newScriptedConn()
		args = capturePaginationArgs(conn)
		page, err = NewNotificationRepo(conn).AdminList(extreme, 100)
		if err != nil {
			t.Fatal(err)
		}
		if page.Page != pagination.MaxPage {
			t.Fatalf("notification page = %d", page.Page)
		}
		requireSafePaginationArgs(t, *args, 100, safeOffset)

		if page, size := normalizePage(extreme, 100); page != pagination.MaxPage || size != 100 {
			t.Fatalf("normalizePage = %d/%d", page, size)
		}
	})
}
