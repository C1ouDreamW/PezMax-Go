package pagination

import (
	"errors"
	"testing"
)

func TestParseBounds(t *testing.T) {
	page, err := ParsePage("")
	if err != nil || page != DefaultPage {
		t.Fatalf("empty page = %d, %v", page, err)
	}
	if page, err = ParsePage("1000000"); err != nil || page != MaxPage {
		t.Fatalf("max page = %d, %v", page, err)
	}
	for _, raw := range []string{"0", "-1", "1000001", "9223372036854775807", "99999999999999999999", "abc"} {
		if _, err := ParsePage(raw); !errors.Is(err, ErrInvalidPage) {
			t.Fatalf("ParsePage(%q) err = %v, want ErrInvalidPage", raw, err)
		}
	}
	size, err := ParseSize("999", 20, MaxPageSize)
	if err != nil || size != MaxPageSize {
		t.Fatalf("oversized pageSize = %d, %v", size, err)
	}
	if size, err = ParseSize("", 20, MaxPageSize); err != nil || size != 20 {
		t.Fatalf("default pageSize = %d, %v", size, err)
	}
	for _, raw := range []string{"0", "-1", "abc", "99999999999999999999"} {
		if _, err := ParseSize(raw, 20, MaxPageSize); !errors.Is(err, ErrInvalidPageSize) {
			t.Fatalf("ParseSize(%q) err = %v, want ErrInvalidPageSize", raw, err)
		}
	}
}

func TestNormalizeAndOffset(t *testing.T) {
	page, size := NormalizePage(9223372036854775807, 999)
	if page != MaxPage || size != MaxPageSize {
		t.Fatalf("NormalizePage = %d,%d", page, size)
	}
	offset, err := Offset(page, size)
	if err != nil || offset != (MaxPage-1)*MaxPageSize {
		t.Fatalf("Offset = %d, %v", offset, err)
	}
	page, size = NormalizePageWithMaxSize(2, 1000, 1000)
	if page != 2 || size != 1000 {
		t.Fatalf("bookmark normalize = %d,%d", page, size)
	}
	if _, err := Offset(9223372036854775807, 100); !errors.Is(err, ErrInvalidPage) {
		t.Fatalf("Offset overflow err = %v, want ErrInvalidPage", err)
	}
}
