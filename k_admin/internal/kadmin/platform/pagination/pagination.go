// Package pagination centralizes list pagination bounds and checked offset
// arithmetic. A huge page used to overflow (page-1)*pageSize into a negative
// SQL OFFSET, which PostgreSQL rejects ("OFFSET must not be negative").
package pagination

import (
	"errors"
	"strconv"
	"strings"
)

const (
	// MaxPage bounds any list page so offset multiplication stays safe even
	// with the largest allowed page size (1e6 * 1000 = 1e9).
	MaxPage = 1_000_000
	// MaxPageSize is the standard per-page cap shared by admin and datum lists.
	MaxPageSize = 100
	// DefaultPage is used when the page query parameter is absent.
	DefaultPage = 1
	// DefaultPageSize is used when the pageSize query parameter is absent.
	DefaultPageSize = 20
)

var (
	ErrInvalidPage     = errors.New("page 参数不合法")
	ErrInvalidPageSize = errors.New("pageSize 参数不合法")
)

// ParsePage validates a raw page query value. Missing defaults to 1; values
// that are malformed, non-positive, or above MaxPage are rejected.
func ParsePage(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultPage, nil
	}
	parsed, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || parsed < 1 || parsed > MaxPage {
		return 0, ErrInvalidPage
	}
	return int(parsed), nil
}

// ParseSize validates a raw pageSize query value. Missing uses defaultSize;
// values above maxSize are clamped to preserve the existing pageSize cap
// semantics. Malformed or non-positive values are rejected.
func ParseSize(raw string, defaultSize, maxSize int) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		if defaultSize < 1 {
			defaultSize = DefaultPageSize
		}
		return defaultSize, nil
	}
	parsed, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || parsed < 1 {
		return 0, ErrInvalidPageSize
	}
	if maxSize < 1 {
		maxSize = MaxPageSize
	}
	if parsed > int64(maxSize) {
		return maxSize, nil
	}
	return int(parsed), nil
}

// Parse validates both query values at once for handlers that return a 400 on
// invalid pagination.
func Parse(pageRaw, sizeRaw string, defaultSize, maxSize int) (int, int, error) {
	page, err := ParsePage(pageRaw)
	if err != nil {
		return 0, 0, err
	}
	size, err := ParseSize(sizeRaw, defaultSize, maxSize)
	if err != nil {
		return 0, 0, err
	}
	return page, size, nil
}

// NormalizePage clamps repository-facing page/size to the shared bounds.
func NormalizePage(page, size int) (int, int) {
	return NormalizePageWithMaxSize(page, size, MaxPageSize)
}

// NormalizePageWithMaxSize clamps to the same page bound while allowing a
// caller-specific pageSize cap (e.g. bookmarks' desktop 1000-row view).
func NormalizePageWithMaxSize(page, size, maxSize int) (int, int) {
	if page < 1 {
		page = DefaultPage
	}
	if page > MaxPage {
		page = MaxPage
	}
	if size < 1 {
		size = DefaultPageSize
	}
	if maxSize < 1 {
		maxSize = MaxPageSize
	}
	if size > maxSize {
		size = maxSize
	}
	return page, size
}

// Offset computes (page-1)*pageSize with an overflow check, returning
// ErrInvalidPage instead of a negative OFFSET.
func Offset(page, pageSize int) (int, error) {
	if page < 1 || page > MaxPage || pageSize < 1 {
		return 0, ErrInvalidPage
	}
	factor := page - 1
	maxInt := int(^uint(0) >> 1)
	if factor > maxInt/pageSize {
		return 0, ErrInvalidPage
	}
	offset := factor * pageSize
	if offset < 0 {
		return 0, ErrInvalidPage
	}
	return offset, nil
}
