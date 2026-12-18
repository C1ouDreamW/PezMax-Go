package kadmin

import (
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

const datumMultipartMemory = 8 << 20
const datumMultipartOverhead = 1 << 20

// 预览内容只对当前会话有效，禁止公共长缓存；CSP + nosniff 双重阻断把
// 文本/电子书字节当作 HTML 解释执行。
const datumPreviewCSP = "default-src 'none'; base-uri 'none'; form-action 'none'; sandbox"

func setDatumPreviewHeaders(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", datumPreviewCSP)
}

// datumReservedObjectRoots are object-key roots owned by other namespaces.
// datum file uploads compose their key from the user-supplied subject, so a
// subject like "avatars" would publish pending datum uploads through the
// anonymous /api/uploads proxy prefix whitelist.
var datumReservedObjectRoots = map[string]bool{
	"avatars": true, "bookmarks": true, "ebook": true,
}

func validDatumObjectSegment(value string) bool {
	if value == "" || value == "." || value == ".." {
		return false
	}
	return !strings.ContainsAny(value, "/\\\x00")
}

func validDatumObjectRoot(value string) bool {
	return validDatumObjectSegment(value) && !datumReservedObjectRoots[strings.ToLower(value)]
}

// safeDatumUploadContentType maps a validated extension to the only content
// type we are willing to persist. Client-supplied multipart Content-Type is
// ignored: previously it was stored as object metadata and replayed inline.
func safeDatumUploadContentType(ext string) (string, bool) {
	switch ext {
	case "pdf":
		return "application/pdf", true
	case "epub":
		return "application/epub+zip", true
	case "mobi", "azw3":
		return "application/x-mobipocket-ebook", true
	case "jpg", "jpeg":
		return "image/jpeg", true
	case "png":
		return "image/png", true
	case "webp":
		return "image/webp", true
	case "txt", "md":
		return "text/plain; charset=utf-8", true
	default:
		return "", false
	}
}

func datumMultipartFile(c *gin.Context, maxFileBytes int64, missingMessage string) (*multipart.FileHeader, bool) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxFileBytes+datumMultipartOverhead)
	if err := c.Request.ParseMultipartForm(datumMultipartMemory); err != nil {
		var sizeErr *http.MaxBytesError
		if errors.As(err, &sizeErr) {
			fail(c, http.StatusRequestEntityTooLarge, "上传请求过大")
		} else {
			fail(c, http.StatusBadRequest, missingMessage)
		}
		return nil, false
	}
	file, err := c.FormFile("file")
	if err != nil {
		fail(c, http.StatusBadRequest, missingMessage)
		return nil, false
	}
	return file, true
}

func cleanupDatumMultipart(c *gin.Context) {
	if c.Request.MultipartForm != nil {
		_ = c.Request.MultipartForm.RemoveAll()
	}
}

func validDatumUTF8(reader io.Reader) (bool, error) {
	buffer := make([]byte, (64<<10)+3)
	carry := 0
	for {
		n, err := reader.Read(buffer[carry : carry+(64<<10)])
		size := carry + n
		matched := false
		for tail := 0; tail <= 3 && tail <= size; tail++ {
			if utf8.Valid(buffer[:size-tail]) && (tail == 0 || !utf8.FullRune(buffer[size-tail:size])) {
				copy(buffer[:tail], buffer[size-tail:size])
				carry = tail
				matched = true
				break
			}
		}
		if !matched {
			return false, nil
		}
		if err == io.EOF {
			return carry == 0, nil
		}
		if err != nil {
			return false, err
		}
	}
}
