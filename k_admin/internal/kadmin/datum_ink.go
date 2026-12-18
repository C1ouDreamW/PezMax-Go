package kadmin

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/GoAdminGroup/go-admin/internal/kadmin/modules/datum"
	"github.com/gin-gonic/gin"
)

// Desktop handwriting (ink) module: an account-private transparent layer
// drawn over documents. Every route requires a desktop session and only ever
// touches rows of the session user; the user id never comes from the request.
// Page content is the client's ink document (JSON). The server checks size
// and outer shape but never converts or renders it; see
// PezMax-Desktop/src/renderer/utils/ink/ink-model.mjs for the format.

const (
	// 单页笔迹上限 2MB：一页常见几十 KB，上限防止异常客户端把库撑大。
	datumInkPageMaxBytes = 2 << 20
	// 请求体上限 = 内容上限 + 外层字段余量。
	datumInkRequestMaxBytes = datumInkPageMaxBytes + 64<<10
	datumInkMaxPageNo       = 10000
	datumInkDocumentReaders = 4
	datumInkFormatVersion   = 1
	datumInkTitleMaxRunes   = 255
)

// 本地文件以内容 SHA-256 作跨设备身份：本地路径与标签 ID 都不稳定。
var datumInkLocalKeyPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
var datumInkFileVersionKeyPattern = regexp.MustCompile(`^([1-9][0-9]{0,18}):([0-9a-f]{64})$`)
var datumInkDocumentReadSlots = make(chan struct{}, datumInkDocumentReaders)

// ---------------------------------------------------------------------------
// routes
// ---------------------------------------------------------------------------

func (s *Store) registerDatumInkRoutes(datumGroup *gin.RouterGroup) {
	ink := datumGroup.Group("/ink", s.requireDatumAuth())
	ink.GET("/list", s.datumInkList)
	ink.GET("/index", s.datumInkIndex)
	ink.GET("/page", s.datumInkPage)
	ink.GET("/document", s.datumInkDocument)
	ink.DELETE("/document", s.datumInkDeleteDocument)
	ink.PUT("/page", s.datumInkSavePage)
}

// ---------------------------------------------------------------------------
// validation helpers
// ---------------------------------------------------------------------------

// normalizeDatumInkDoc validates document identity. New platform notes use
// fileID:PDF-SHA256; legacy file IDs stay readable. Local notes use content SHA-256.
func normalizeDatumInkDoc(kind, key string) (string, string, string) {
	kind = strings.TrimSpace(kind)
	key = strings.TrimSpace(key)
	switch kind {
	case "file":
		key = strings.ToLower(key)
		if match := datumInkFileVersionKeyPattern.FindStringSubmatch(key); match != nil {
			if _, err := strconv.ParseInt(match[1], 10, 64); err != nil {
				return "", "", "文件 ID 无效"
			}
			return kind, match[1] + ":" + match[2], ""
		}
		id, err := strconv.ParseInt(key, 10, 64)
		if err != nil || id <= 0 {
			return "", "", "文件 ID 无效"
		}
		return kind, strconv.FormatInt(id, 10), ""
	case "local":
		key = strings.ToLower(key)
		if !datumInkLocalKeyPattern.MatchString(key) {
			return "", "", "本地文档标识无效"
		}
		return kind, key, ""
	default:
		return "", "", "暂不支持该文档类型的笔记"
	}
}

// validateDatumInkContent checks only the version of the page document and its
// stored byte size. The stroke format and other engine fields stay opaque to
// the server; stroke_count is best-effort list metadata, not a validation gate.
func validateDatumInkContent(raw json.RawMessage) (int64, int, string) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return 0, http.StatusBadRequest, "笔记内容格式无效"
	}
	if len(trimmed) > datumInkPageMaxBytes {
		return 0, http.StatusUnprocessableEntity, "单页笔记过大：不能超过 2MB"
	}
	var shape struct {
		V       *int            `json:"v"`
		Strokes json.RawMessage `json:"strokes"`
	}
	if err := json.Unmarshal(trimmed, &shape); err != nil {
		return 0, http.StatusBadRequest, "笔记内容格式无效"
	}
	if shape.V == nil || *shape.V != datumInkFormatVersion {
		return 0, http.StatusBadRequest, "笔记格式版本不受支持，请升级客户端"
	}
	var strokes []json.RawMessage
	if len(shape.Strokes) > 0 && json.Unmarshal(shape.Strokes, &strokes) == nil {
		return int64(len(strokes)), 0, ""
	}
	return 0, 0, ""
}

func truncateDatumInkTitle(title string) string {
	title = strings.TrimSpace(title)
	if runes := []rune(title); len(runes) > datumInkTitleMaxRunes {
		return string(runes[:datumInkTitleMaxRunes])
	}
	return title
}

func datumInkPagePayload(page datum.InkPage) (gin.H, string) {
	content := json.RawMessage(page.Content)
	if _, _, message := validateDatumInkContent(content); message != "" {
		return nil, "库内笔记内容校验失败"
	}
	return gin.H{
		"pageNo":      page.PageNo,
		"revision":    page.Revision,
		"size":        page.ContentSize,
		"content":     content,
		"strokeCount": page.StrokeCount,
		"updateTime":  page.UpdateTime,
	}, ""
}

// ---------------------------------------------------------------------------
// handlers
// ---------------------------------------------------------------------------

// datumInkList implements GET /datum/ink/list: the session user's annotated
// documents, newest first, in the RuoYi rows/total shape.
func (s *Store) datumInkList(c *gin.Context) {
	userID, _ := datumUserIDFrom(c)
	page, size := datumPageParams(c)
	result, err := datum.NewInkRepo(s.conn).ListDocuments(userID, page, size)
	if err != nil {
		log.Printf("datum ink list failed: %v", err)
		fail(c, http.StatusInternalServerError, "笔记列表查询失败")
		return
	}
	documents, _ := result.Items.([]datum.InkDocument)
	rows := make([]gin.H, 0, len(documents))
	for _, document := range documents {
		rows = append(rows, gin.H{
			"docKind":     document.DocKind,
			"docKey":      document.DocKey,
			"docTitle":    document.DocTitle,
			"pageCount":   document.PageCount,
			"strokeCount": document.StrokeCount,
			"updateTime":  document.UpdateTime,
		})
	}
	respondDatumRows(c, result, rows)
}

// datumInkIndex implements GET /datum/ink/index: page metadata only, never
// page content. It lets a client decide which pages to fetch lazily.
func (s *Store) datumInkIndex(c *gin.Context) {
	userID, _ := datumUserIDFrom(c)
	kind, key, message := normalizeDatumInkDoc(c.Query("docKind"), c.Query("docKey"))
	if message != "" {
		fail(c, http.StatusBadRequest, message)
		return
	}
	index, err := datum.NewInkRepo(s.conn).ListPageIndex(userID, kind, key)
	if err != nil {
		log.Printf("datum ink index failed: %v", err)
		fail(c, http.StatusInternalServerError, "笔记索引读取失败")
		return
	}
	pages := make([]gin.H, 0, len(index.Pages))
	for _, page := range index.Pages {
		pages = append(pages, gin.H{
			"pageNo":      page.PageNo,
			"revision":    page.Revision,
			"size":        page.ContentSize,
			"strokeCount": page.StrokeCount,
			"updateTime":  page.UpdateTime,
		})
	}
	success(c, gin.H{
		"docKind":    kind,
		"docKey":     key,
		"pageCount":  len(index.Pages),
		"totalBytes": index.TotalBytes,
		"pages":      pages,
	})
}

// datumInkPageETag includes both revision and content: the response metadata
// changes with revision, and a content change always changes the hash.
func datumInkPageETag(page datum.InkPage) string {
	digest := sha256.Sum256([]byte(page.Content))
	return fmt.Sprintf("\"%d-%x\"", page.Revision, digest)
}

func datumInkETagMatches(header, etag string) bool {
	for _, candidate := range strings.Split(header, ",") {
		candidate = strings.TrimSpace(candidate)
		if candidate == "*" || strings.TrimPrefix(candidate, "W/") == etag {
			return true
		}
	}
	return false
}

// datumInkPage implements GET /datum/ink/page: one page's versioned JSON
// content. ETag/If-None-Match supports conditional reads; an explicit revision
// query is honoured only when it is the current revision (older revisions are
// overwritten in place and answer 410).
func (s *Store) datumInkPage(c *gin.Context) {
	userID, _ := datumUserIDFrom(c)
	kind, key, message := normalizeDatumInkDoc(c.Query("docKind"), c.Query("docKey"))
	if message != "" {
		fail(c, http.StatusBadRequest, message)
		return
	}
	rawPage := c.Query("pageNo")
	if rawPage == "" {
		rawPage = c.Query("page")
	}
	pageNo, err := strconv.ParseInt(strings.TrimSpace(rawPage), 10, 64)
	if err != nil || pageNo < 1 || pageNo > datumInkMaxPageNo {
		fail(c, http.StatusBadRequest, "页码无效")
		return
	}
	page, found, err := datum.NewInkRepo(s.conn).FindPage(userID, kind, key, pageNo)
	if err != nil {
		log.Printf("datum ink page read failed: %v", err)
		fail(c, http.StatusInternalServerError, "笔记读取失败")
		return
	}
	if !found {
		fail(c, http.StatusNotFound, "批注页不存在")
		return
	}
	etag := datumInkPageETag(page)
	c.Header("ETag", etag)
	c.Header("Cache-Control", "private, no-store")
	if rawRevision := strings.TrimSpace(c.Query("revision")); rawRevision != "" {
		revision, err := strconv.ParseInt(rawRevision, 10, 64)
		if err != nil || revision <= 0 {
			fail(c, http.StatusBadRequest, "版本号无效")
			return
		}
		if revision != page.Revision {
			fail(c, http.StatusGone, "该批注版本已不可用，请读取最新版本")
			return
		}
	}
	if datumInkETagMatches(c.GetHeader("If-None-Match"), etag) {
		c.Status(http.StatusNotModified)
		return
	}
	payload, message := datumInkPagePayload(page)
	if message != "" {
		log.Printf("datum ink stored page failed validation: page=%d", page.PageNo)
		fail(c, http.StatusInternalServerError, "笔记内容异常，已停止读取以保护原数据")
		return
	}
	success(c, payload)
}

// datumInkDocument implements GET /datum/ink/document?docKind=&docKey=: every
// stored page of one document, including pages cleared to zero strokes (their
// revision is still needed for the next conditional save).
func (s *Store) datumInkDocument(c *gin.Context) {
	userID, _ := datumUserIDFrom(c)
	kind, key, message := normalizeDatumInkDoc(c.Query("docKind"), c.Query("docKey"))
	if message != "" {
		fail(c, http.StatusBadRequest, message)
		return
	}
	// 总大小与内容读取共享有限并发；队满快速失败，不在 Gin 中无限排队。
	select {
	case datumInkDocumentReadSlots <- struct{}{}:
		defer func() { <-datumInkDocumentReadSlots }()
	default:
		fail(c, http.StatusServiceUnavailable, "正在读取其他笔记，请稍后重试")
		return
	}
	pages, err := datum.NewInkRepo(s.conn).ListPages(userID, kind, key)
	if err != nil {
		if errors.Is(err, datum.ErrInkDocumentTooLarge) {
			fail(c, http.StatusUnprocessableEntity, "整份文档的笔记总量超过 16MB，请按页读取")
			return
		}
		log.Printf("datum ink document read failed: %v", err)
		fail(c, http.StatusInternalServerError, "笔记读取失败")
		return
	}
	payload := make([]gin.H, 0, len(pages))
	for _, page := range pages {
		entry, message := datumInkPagePayload(page)
		if message != "" {
			log.Printf("datum ink stored page failed validation: page=%d", page.PageNo)
			fail(c, http.StatusInternalServerError, "笔记内容异常，已停止读取以保护原数据")
			return
		}
		payload = append(payload, entry)
	}
	success(c, gin.H{"docKind": kind, "docKey": key, "pages": payload})
}

type datumInkSaveRequest struct {
	DocKind      string          `json:"docKind"`
	DocKey       string          `json:"docKey"`
	DocTitle     string          `json:"docTitle"`
	PageNo       int64           `json:"pageNo"`
	BaseRevision int64           `json:"baseRevision"`
	Content      json.RawMessage `json:"content" swaggertype:"object"`
}

// datumInkSavePage implements PUT /datum/ink/page. The write only lands when
// baseRevision equals the stored revision (0 for a new page); otherwise it
// answers 409 carrying the current page so the client can merge and retry.
func (s *Store) datumInkSavePage(c *gin.Context) {
	userID, _ := datumUserIDFrom(c)
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, datumInkRequestMaxBytes))
	if err != nil {
		fail(c, http.StatusUnprocessableEntity, "单页笔记过大：不能超过 2MB")
		return
	}
	var req datumInkSaveRequest
	if err := json.Unmarshal(body, &req); err != nil {
		fail(c, http.StatusBadRequest, "请求格式无效")
		return
	}
	kind, key, message := normalizeDatumInkDoc(req.DocKind, req.DocKey)
	if message != "" {
		fail(c, http.StatusBadRequest, message)
		return
	}
	if req.PageNo < 1 || req.PageNo > datumInkMaxPageNo {
		fail(c, http.StatusBadRequest, "页码无效")
		return
	}
	if req.BaseRevision < 0 {
		fail(c, http.StatusBadRequest, "版本号无效")
		return
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, req.Content); err != nil {
		fail(c, http.StatusBadRequest, "笔记内容格式无效")
		return
	}
	strokeCount, status, message := validateDatumInkContent(compact.Bytes())
	if message != "" {
		fail(c, status, message)
		return
	}
	repo := datum.NewInkRepo(s.conn)
	saved, ok, err := repo.SavePage(datum.InkPageWrite{
		UserID: userID, DocKind: kind, DocKey: key, DocTitle: truncateDatumInkTitle(req.DocTitle),
		PageNo: req.PageNo, BaseRevision: req.BaseRevision,
		Content: compact.String(), StrokeCount: strokeCount,
	})
	if err != nil {
		if errors.Is(err, datum.ErrInkDocumentTooLarge) {
			fail(c, http.StatusUnprocessableEntity, "整份文档的笔记总量不能超过 16MB")
			return
		}
		log.Printf("datum ink save failed: %v", err)
		fail(c, http.StatusInternalServerError, "笔记保存失败")
		return
	}
	if !ok {
		s.respondDatumInkConflict(c, repo, userID, kind, key, req.PageNo)
		return
	}
	success(c, gin.H{
		"pageNo":      saved.PageNo,
		"revision":    saved.Revision,
		"strokeCount": saved.StrokeCount,
		"updateTime":  saved.UpdateTime,
	})
}

// respondDatumInkConflict answers 409 with the current server page (or a
// revision-0 empty page when another device deleted the document meanwhile).
func (s *Store) respondDatumInkConflict(c *gin.Context, repo *datum.InkRepo, userID int64, kind, key string, pageNo int64) {
	current, found, err := repo.FindPage(userID, kind, key, pageNo)
	if err != nil {
		log.Printf("datum ink conflict read failed: %v", err)
		fail(c, http.StatusInternalServerError, "笔记保存失败")
		return
	}
	data := gin.H{"pageNo": pageNo, "revision": int64(0), "content": nil, "strokeCount": int64(0), "updateTime": ""}
	if found {
		var message string
		data, message = datumInkPagePayload(current)
		if message != "" {
			fail(c, http.StatusInternalServerError, "笔记内容异常，已停止自动合并以保护原数据")
			return
		}
	}
	message := "笔记已在其他设备更新"
	c.JSON(http.StatusConflict, gin.H{"code": http.StatusConflict, "message": message, "msg": message, "data": data})
}

// datumInkDeleteDocument implements DELETE /datum/ink/document?docKind=&docKey=.
// Deleting a document without notes is not an error (idempotent).
func (s *Store) datumInkDeleteDocument(c *gin.Context) {
	userID, _ := datumUserIDFrom(c)
	kind, key, message := normalizeDatumInkDoc(c.Query("docKind"), c.Query("docKey"))
	if message != "" {
		fail(c, http.StatusBadRequest, message)
		return
	}
	deleted, err := datum.NewInkRepo(s.conn).DeleteDocument(userID, kind, key)
	if err != nil {
		log.Printf("datum ink delete failed: %v", err)
		fail(c, http.StatusInternalServerError, "笔记删除失败")
		return
	}
	success(c, gin.H{"deletedPages": deleted})
}
