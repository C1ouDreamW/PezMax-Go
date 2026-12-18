// Package fileurl manages the canonical public form of ptmj_* object URLs.
//
// Write side (the contract): uploads MUST persist the URL produced by
// Builder.ObjectURL — publicBase/bucket/objectKey — so end-user machines can
// fetch files directly from MinIO. Internal MinIO addresses (minio:9000,
// 127.0.0.1, …) must never be written to PostgreSQL.
//
// Read side: rows imported from the legacy RuoYi database may still carry
// internal hosts or the minio:// scheme. Parse extracts the bucket/object
// pair from any stored form, host-agnostic, so server-side downloads and
// deletions keep working before the deferred one-off ETL fixes those rows.
// Bulk-fixing legacy URLs is that ETL's job, not a runtime rewrite concern.
package fileurl

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"strings"
)

// ErrUnsupportedURL reports a stored value that is neither an absolute
// http(s) URL nor a minio:// URL (relative legacy paths have no bucket to
// identify and cannot be parsed).
var ErrUnsupportedURL = errors.New("fileurl: unsupported object URL")

// Builder composes canonical public object URLs for the configured bucket.
type Builder struct {
	publicBase *url.URL
	bucket     string
}

// NewBuilder validates the public endpoint and returns a builder. The public
// base must be reachable from end-user machines (e.g. http://files.example.com:29000);
// any path portion is treated as a prefix and preserved.
func NewBuilder(bucket, publicBase string) (*Builder, error) {
	publicBase = strings.TrimSpace(publicBase)
	if publicBase == "" {
		return nil, fmt.Errorf("fileurl: public endpoint is required")
	}
	parsed, err := url.Parse(publicBase)
	if err != nil || parsed.Host == "" {
		return nil, fmt.Errorf("fileurl: invalid public endpoint %q", publicBase)
	}
	parsed.RawQuery = ""
	parsed.Fragment = ""
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	return &Builder{
		publicBase: parsed,
		bucket:     strings.Trim(strings.TrimSpace(bucket), "/"),
	}, nil
}

// FromEnv builds a builder from KADMIN_MINIO_BUCKET and
// KADMIN_MINIO_PUBLIC_BASE. It fails when KADMIN_MINIO_PUBLIC_BASE is unset,
// which is intentional: without it the write-side contract cannot be honored.
func FromEnv(getenv func(key, fallback string) string) (*Builder, error) {
	return NewBuilder(getenv("KADMIN_MINIO_BUCKET", "kadmin"), getenv("KADMIN_MINIO_PUBLIC_BASE", ""))
}

// Bucket returns the bucket URLs are composed against.
func (b *Builder) Bucket() string {
	return b.bucket
}

// ObjectURL renders the canonical public URL of an object key. The key is
// cleaned against traversal and percent-escaped per segment.
func (b *Builder) ObjectURL(objectKey string) (string, error) {
	key, err := cleanObjectKey(objectKey)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(b.publicBase.String(), "/") + "/" + b.bucket + "/" + escapePath(key), nil
}

// MustObjectURL is ObjectURL without the error for log/sample use; invalid
// keys render as an empty string.
func (b *Builder) MustObjectURL(objectKey string) string {
	value, _ := b.ObjectURL(objectKey)
	return value
}

// Describe renders a compact summary for startup logs.
func (b *Builder) Describe() string {
	return fmt.Sprintf("bucket=%s public=%s", b.bucket, b.publicBase.String())
}

// Parse splits a stored object URL into its bucket and object key without
// caring which host the URL points at. Accepted forms:
//
//	minio://bucket/object/key
//	https://any-host[:port]/bucket/object/key
//	http://local-host[:port][/api-prefix]/http(s)://minio-host[:port]/bucket/object/key
//	/dev-api/http(s)://minio-host[:port]/bucket/object/key
//
// The object key is returned percent-decoded and cleaned. Values that carry
// no bucket/key structure (relative paths, data:, empty) fail with
// ErrUnsupportedURL.
func Parse(rawURL string) (bucket string, objectKey string, err error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "", "", fmt.Errorf("%w: empty value", ErrUnsupportedURL)
	}
	if embedded, ok := ExtractEmbeddedObjectURL(rawURL); ok {
		return parseDirect(embedded)
	}
	return parseDirect(rawURL)
}

// ExtractEmbeddedObjectURL 识别历史「本地前缀/反向代理路径 + 完整 MinIO 对象地址」拼接形态
// （例如 "http://127.0.0.1:8080/prod-api/http://minio:9000/..." 或 "/dev-api/..."），提取内层真实对象 URL。
// 仅在原字节切片上按 ASCII 规则匹配协议头并校验外层确属历史代理前缀，既避免多字节 Unicode 转小写导致偏移错位，
// 也防止把正常对象键深层路径中的字符误判为历史拼接前缀。
func ExtractEmbeddedObjectURL(rawURL string) (string, bool) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", false
	}

	head := trimmed
	tail := ""
	if idx := strings.IndexAny(trimmed, "?#"); idx >= 0 {
		head = trimmed[:idx]
		tail = trimmed[idx:]
	}

	searchStart := 0
	for _, scheme := range []string{"http://", "https://", "minio://"} {
		if asciiHasPrefixFold(head, scheme) {
			searchStart = len(scheme)
			break
		}
	}

	if absIdx, ok := lastEmbeddedSchemeIndex(head, searchStart); ok && isLegacyConcatOuterPrefix(head[:absIdx]) {
		candidate := strings.TrimSpace(head[absIdx:])
		full := candidate + tail
		if _, _, err := parseDirect(full); err == nil {
			return full, true
		}
		if _, _, err := parseDirect(candidate); err == nil {
			return candidate, true
		}
	}

	// 兼容内层 URL 被百分号编码的历史拼接形态（如 http://host/http%3A%2F%2Fminio%3A9000%2Fptmj%2Fa.png）。
	if searchStart < len(head) && asciiContainsFold(head[searchStart:], "%3a%2f%2f") {
		if decoded, err := url.PathUnescape(head[searchStart:]); err == nil {
			if absIdx, ok := lastEmbeddedSchemeIndex(decoded, 0); ok && isLegacyDecodedPrefix(head[:searchStart]+decoded[:absIdx]) {
				candidate := strings.TrimSpace(decoded[absIdx:])
				if _, _, parseErr := parseDirect(candidate); parseErr == nil {
					return candidate, true
				}
			}
		}
	}
	return "", false
}

func lastEmbeddedSchemeIndex(text string, start int) (int, bool) {
	if start < 0 || start >= len(text) {
		return 0, false
	}
	sub := text[start:]
	best := -1
	for _, scheme := range []string{"http://", "https://", "minio://"} {
		if idx := asciiLastIndexFold(sub, scheme); idx > best {
			best = idx
		}
	}
	if best < 0 {
		return 0, false
	}
	return start + best, true
}

// isLegacyConcatOuterPrefix 校验内嵌协议头之前的外层前缀是否属于真实历史代理/主机拼接形态，
// 拒绝已包含 "/bucket/object/..." 多层业务路径的正常对象地址。
func isLegacyConcatOuterPrefix(prefix string) bool {
	trimmed := strings.TrimSpace(prefix)
	if trimmed == "" {
		return false
	}
	if strings.HasPrefix(trimmed, "/") {
		segs := splitPath(trimmed)
		return len(segs) <= 1 && isProxySegment(segs)
	}
	for _, scheme := range []string{"http://", "https://"} {
		if asciiHasPrefixFold(trimmed, scheme) {
			rest := trimmed[len(scheme):]
			slashIdx := strings.IndexByte(rest, '/')
			if slashIdx < 0 {
				return rest != ""
			}
			hostPart := rest[:slashIdx]
			if hostPart == "" {
				return false
			}
			segs := splitPath(rest[slashIdx:])
			return len(segs) <= 1 && isProxySegment(segs)
		}
	}
	return false
}

func isLegacyDecodedPrefix(prefix string) bool {
	return isLegacyConcatOuterPrefix(prefix)
}

func isProxySegment(segs []string) bool {
	if len(segs) == 0 {
		return true
	}
	seg := strings.ToLower(segs[0])
	switch seg {
	case "api", "dev-api", "prod-api", "stage-api", "vben-api":
		return true
	default:
		return strings.HasSuffix(seg, "-api")
	}
}

func asciiLower(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

func asciiHasPrefixFold(s, prefix string) bool {
	if len(s) < len(prefix) {
		return false
	}
	for i := 0; i < len(prefix); i++ {
		if asciiLower(s[i]) != asciiLower(prefix[i]) {
			return false
		}
	}
	return true
}

func asciiContainsFold(s, needle string) bool {
	return asciiLastIndexFold(s, needle) >= 0
}

func asciiLastIndexFold(s, needle string) int {
	if len(needle) == 0 || len(s) < len(needle) {
		return -1
	}
	for i := len(s) - len(needle); i >= 0; i-- {
		matched := true
		for j := 0; j < len(needle); j++ {
			if asciiLower(s[i+j]) != asciiLower(needle[j]) {
				matched = false
				break
			}
		}
		if matched {
			return i
		}
	}
	return -1
}

func parseDirect(rawURL string) (bucket string, objectKey string, err error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", "", fmt.Errorf("%w: %v", ErrUnsupportedURL, err)
	}

	var segments []string
	switch {
	case parsed.Scheme == "minio":
		if parsed.Host != "" {
			segments = append(segments, parsed.Host)
		}
		segments = append(segments, splitPath(parsed.Path)...)
	case parsed.Scheme == "http" || parsed.Scheme == "https":
		if parsed.Host == "" {
			return "", "", fmt.Errorf("%w: missing host in %q", ErrUnsupportedURL, rawURL)
		}
		segments = splitPath(parsed.Path)
	default:
		return "", "", fmt.Errorf("%w: scheme %q", ErrUnsupportedURL, parsed.Scheme)
	}
	if len(segments) < 2 {
		return "", "", fmt.Errorf("%w: no object key in %q", ErrUnsupportedURL, rawURL)
	}
	key, err := cleanObjectKey(strings.Join(segments[1:], "/"))
	if err != nil {
		return "", "", fmt.Errorf("%w: %v", ErrUnsupportedURL, err)
	}
	return segments[0], key, nil
}

func splitPath(path string) []string {
	trimmed := strings.Trim(path, "/")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "/")
}

// The two helpers below mirror platform/storage key handling without
// importing it, keeping this package dependency-free.

func cleanObjectKey(value string) (string, error) {
	value = strings.TrimSpace(strings.TrimPrefix(value, "/"))
	cleaned := path.Clean("/" + value)
	cleaned = strings.TrimPrefix(cleaned, "/")
	if cleaned == "." || cleaned == "" || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "\x00") {
		return "", errors.New("invalid object key")
	}
	return cleaned, nil
}

func escapePath(value string) string {
	segments := strings.Split(strings.Trim(value, "/"), "/")
	for i, segment := range segments {
		segments[i] = url.PathEscape(segment)
	}
	return strings.Join(segments, "/")
}
