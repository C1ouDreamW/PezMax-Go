package files

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/GoAdminGroup/go-admin/internal/kadmin/platform/storage"
	"github.com/GoAdminGroup/go-admin/internal/kadmin/transport/httpx"
	"github.com/GoAdminGroup/go-admin/modules/db"
	"github.com/gin-gonic/gin"
)

const (
	UploadPermission     = "system:file:upload"
	ReadPermission       = "system:file:read"
	DeletePermission     = "system:file:delete"
	UserAvatarPermission = "system:user:avatar"
)

type Dependencies struct {
	Connection        db.Connection
	RequireAuth       gin.HandlerFunc
	RequireAdmin      gin.HandlerFunc
	RequirePermission func(...string) gin.HandlerFunc
}

type handler struct {
	conn db.Connection
}

func Register(api *gin.RouterGroup, dependencies Dependencies) {
	h := &handler{conn: dependencies.Connection}
	managed := api.Group("/files", dependencies.RequireAuth)
	managed.POST("", dependencies.RequirePermission(UploadPermission), h.uploadManagedFile)
	managed.GET("/:id", dependencies.RequirePermission(ReadPermission), h.getManagedFileMetadata)
	managed.GET("/:id/content", dependencies.RequirePermission(ReadPermission), h.serveManagedFileContent)
	managed.DELETE("/:id", dependencies.RequirePermission(DeletePermission), h.deleteManagedFile)

	api.GET("/uploads/*path", h.serveUploadedFile)
	users := api.Group("/users", dependencies.RequireAuth)
	users.POST("/avatar", dependencies.RequirePermission(UserAvatarPermission), h.uploadUserAvatar)
}

func (h *handler) uploadManagedFile(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxRequestSize)
	file, err := c.FormFile("file")
	if c.Request.MultipartForm != nil {
		defer c.Request.MultipartForm.RemoveAll()
	}
	if err != nil {
		if requestTooLarge(err) {
			httpx.Fail(c, http.StatusRequestEntityTooLarge, "file is too large")
			return
		}
		httpx.Fail(c, http.StatusBadRequest, "file is required")
		return
	}
	upload, err := validateManagedFile(file, c.PostForm("purpose"))
	if err != nil {
		var requestErr *fileRequestError
		if errors.As(err, &requestErr) {
			httpx.Fail(c, requestErr.Status, requestErr.Message)
			return
		}
		httpx.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	userID, ok := currentUserID(c)
	if !ok {
		httpx.Fail(c, http.StatusUnauthorized, "invalid token")
		return
	}
	service := newManagedFileService(loadFileStorageSettings(), newDatabaseFileRepository(h.conn))
	record, err := service.createManagedFile(c.Request.Context(), upload, userID)
	if err != nil {
		failManagedFileService(c, err)
		return
	}
	httpx.Success(c, fileResponse(record))
}

func (h *handler) getManagedFileMetadata(c *gin.Context) {
	id, ok := managedFileID(c)
	if !ok {
		return
	}
	record, err := newManagedFileService(loadFileStorageSettings(), newDatabaseFileRepository(h.conn)).getManagedFile(id)
	if err != nil {
		failManagedFileService(c, err)
		return
	}
	httpx.Success(c, fileResponse(record))
}

func (h *handler) serveManagedFileContent(c *gin.Context) {
	id, ok := managedFileID(c)
	if !ok {
		return
	}
	body, info, record, err := newManagedFileService(loadFileStorageSettings(), newDatabaseFileRepository(h.conn)).openManagedFile(c.Request.Context(), id)
	if err != nil {
		failManagedFileService(c, err)
		return
	}
	defer body.Close()
	contentType := record.ContentType
	if contentType == "" {
		contentType = info.ContentType
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	c.Header("X-Content-Type-Options", "nosniff")
	if !strings.HasPrefix(contentType, "image/") {
		c.Header("Content-Disposition", contentDispositionAttachment(record.OriginalName))
	}
	// 对象键为 UUID 命名、写入后不变：私有长缓存安全；SHA256 强 ETag 同时
	// 支撑 If-Range 断点续传。命中浏览器缓存的重复访问不再消耗上行带宽。
	c.Header("Cache-Control", "private, max-age=31536000, immutable")
	c.Header("Content-Type", contentType)
	if etag := managedFileETag(record); etag != "" {
		c.Header("ETag", etag)
	}
	if seeker, ok := body.(io.ReadSeeker); ok {
		http.ServeContent(c.Writer, c.Request, record.OriginalName, record.UpdatedAt, seeker)
		return
	}
	size := record.Size
	if info.Size > 0 {
		size = info.Size
	}
	c.DataFromReader(http.StatusOK, size, contentType, body, map[string]string{})
}

// managedFileETag 用内容摘要构造强 ETag；摘要缺失时退化为“ID+尺寸”的弱
// 一致性标识（记录不可变，仅作 If-Range 协商用）。
func managedFileETag(record fileRecord) string {
	if record.SHA256 != "" {
		return `"` + record.SHA256 + `"`
	}
	if record.ID > 0 {
		return `"file-` + strconv.FormatInt(record.ID, 10) + `-` + strconv.FormatInt(record.Size, 10) + `"`
	}
	return ""
}

func (h *handler) deleteManagedFile(c *gin.Context) {
	id, ok := managedFileID(c)
	if !ok {
		return
	}
	err := newManagedFileService(loadFileStorageSettings(), newDatabaseFileRepository(h.conn)).deleteManagedFile(c.Request.Context(), id)
	if err != nil {
		failManagedFileService(c, err)
		return
	}
	httpx.Success(c, true)
}

func managedFileID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		httpx.Fail(c, http.StatusBadRequest, "invalid file id")
		return 0, false
	}
	return id, true
}

func currentUserID(c *gin.Context) (int64, bool) {
	value, ok := c.Get("vben_user_id")
	if !ok {
		return 0, false
	}
	userID, ok := value.(int64)
	return userID, ok && userID > 0
}

func failManagedFileService(c *gin.Context, err error) {
	switch {
	case errors.Is(err, errFileNotFound), errors.Is(err, errFileContentNotFound):
		httpx.Fail(c, http.StatusNotFound, "file not found")
	case errors.Is(err, errFileStorageUnavailable):
		httpx.Fail(c, http.StatusServiceUnavailable, "file storage unavailable")
	default:
		httpx.Fail(c, http.StatusInternalServerError, "file metadata unavailable")
	}
}

func requestTooLarge(err error) bool {
	return err != nil && (strings.Contains(strings.ToLower(err.Error()), "request body too large") || strings.Contains(strings.ToLower(err.Error()), "message too large"))
}

func managedFileContentURL(id int64) string {
	return "/api/files/" + strconv.FormatInt(id, 10) + "/content"
}

func contentDispositionAttachment(filename string) string {
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": filename})
	if disposition == "" {
		return "attachment"
	}
	return disposition
}

func (h *handler) uploadUserAvatar(c *gin.Context) {
	file, err := c.FormFile("file")
	if err != nil {
		httpx.Fail(c, http.StatusBadRequest, "avatar file is required")
		return
	}
	avatar, err := validateAvatar(file)
	if err != nil {
		httpx.Fail(c, http.StatusBadRequest, err.Error())
		return
	}

	storageName, err := newFileServiceFromEnv().put(
		c.Request.Context(),
		avatar.ObjectKey,
		avatar.Body,
		avatar.ContentType,
	)
	if err != nil {
		httpx.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.Success(c, uploadedFileResponse{
		URL:     apiUploadURL(avatar.ObjectKey),
		Storage: storageName,
		Name:    avatar.Name,
	})
}

var newUploadFileService = newFileServiceFromEnv

func cleanPublicUploadPath(param string) (string, error) {
	value := strings.TrimPrefix(param, "/")
	if value == "" || strings.ContainsAny(value, "\\\x00") || strings.TrimSpace(value) != value {
		return "", storage.ErrInvalidObjectKey
	}
	for _, segment := range strings.Split(value, "/") {
		// Windows treats trailing dots/spaces as aliases for "." / ".."; reject
		// those forms and control characters before any filesystem lookup.
		if segment == "" || segment == "." || segment == ".." ||
			strings.TrimRight(segment, ". ") != segment ||
			strings.ContainsAny(segment, "\\\x00") ||
			strings.IndexFunc(segment, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
			return "", storage.ErrInvalidObjectKey
		}
	}
	cleaned, err := storage.CleanObjectKey(value)
	if err != nil || cleaned != value {
		return "", storage.ErrInvalidObjectKey
	}
	return cleaned, nil
}

func setPublicUploadHeaders(c *gin.Context, contentType string) {
	// UUID/随机命名对象写入后不变，公开图片可长缓存；但类型固定在安全图片
	// 白名单，绝不回放对象元数据里攻击者声明的 text/html。
	c.Header("Cache-Control", "public, max-age=31536000, immutable")
	c.Header("Content-Type", contentType)
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", publicUploadCSP)
}

func (h *handler) serveUploadedFile(c *gin.Context) {
	objectKey, err := cleanPublicUploadPath(c.Param("path"))
	if err != nil {
		httpx.Fail(c, http.StatusBadRequest, "invalid file path")
		return
	}
	if !isPublicUploadObjectKey(objectKey) {
		httpx.Fail(c, http.StatusNotFound, "file not found")
		return
	}
	contentType, ok := publicUploadImageContentType(objectKey)
	if !ok {
		httpx.Fail(c, http.StatusNotFound, "file not found")
		return
	}

	service := newUploadFileService()
	if localPath, ok := service.localPath(objectKey); ok {
		setPublicUploadHeaders(c, contentType)
		c.File(localPath)
		return
	}

	body, _, err := service.openRemote(c.Request.Context(), objectKey)
	if err == nil {
		defer body.Close()
		setPublicUploadHeaders(c, contentType)
		if seeker, ok := body.(io.ReadSeeker); ok {
			http.ServeContent(c.Writer, c.Request, path.Base(objectKey), time.Time{}, seeker)
			return
		}
		c.DataFromReader(http.StatusOK, -1, contentType, body, map[string]string{})
		return
	}

	httpx.Fail(c, http.StatusNotFound, "file not found")
}

func apiUploadURL(objectKey string) string {
	return "/api/uploads/" + storage.EscapePath(objectKey)
}
