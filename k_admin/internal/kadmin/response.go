package kadmin

import (
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/GoAdminGroup/go-admin/internal/kadmin/transport/httpx"
	"github.com/gin-gonic/gin"
)

func success(c *gin.Context, data interface{}) {
	httpx.Success(c, data)
}

func fail(c *gin.Context, status int, message string) {
	httpx.Fail(c, status, message)
}

func cors() gin.HandlerFunc {
	return httpx.CORS()
}

// SecurityHeadersMiddleware applies the shared hardening headers to API,
// datum and static responses without altering JSON response bodies.
func SecurityHeadersMiddleware() gin.HandlerFunc {
	return httpx.SecurityHeaders()
}

// RegisterUploadsStatic serves files below root and returns 404 for directory
// requests (including /uploads/), so local storage never exposes a listing.
// Security headers are attached here as well so standalone route registration
// cannot omit them.
func RegisterUploadsStatic(r *gin.Engine, root string, middleware ...gin.HandlerFunc) {
	handlers := append([]gin.HandlerFunc{SecurityHeadersMiddleware()}, middleware...)
	group := r.Group("/uploads", handlers...)
	notFound := func(c *gin.Context) {
		c.AbortWithStatus(http.StatusNotFound)
	}
	group.GET("", notFound)
	group.HEAD("", notFound)
	serve := serveUploadsStatic(root)
	group.GET("/*filepath", serve)
	group.HEAD("/*filepath", serve)
}

func serveUploadsStatic(root string) gin.HandlerFunc {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		rootAbs = root
	}
	return func(c *gin.Context) {
		rel, ok := safeUploadsRelativePath(c.Param("filepath"))
		if !ok {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		target := filepath.Join(rootAbs, filepath.FromSlash(rel))
		if !pathWithinRoot(rootAbs, target) {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		// Resolve symlinks before opening so an uploaded link cannot escape the
		// uploads root and serve arbitrary local files.
		resolvedRoot, err := filepath.EvalSymlinks(rootAbs)
		if err != nil {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		resolvedTarget, err := filepath.EvalSymlinks(target)
		if err != nil || !pathWithinRoot(resolvedRoot, resolvedTarget) {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		info, err := os.Stat(resolvedTarget)
		if err != nil || info.IsDir() || !info.Mode().IsRegular() {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		file, err := os.Open(resolvedTarget)
		if err != nil {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		defer file.Close()
		http.ServeContent(c.Writer, c.Request, info.Name(), info.ModTime(), file)
	}
}

func safeUploadsRelativePath(filepathParam string) (string, bool) {
	rel := strings.TrimPrefix(filepathParam, "/")
	if rel == "" || strings.ContainsRune(rel, '\x00') || strings.Contains(rel, "\\") {
		return "", false
	}
	for _, segment := range strings.Split(rel, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return "", false
		}
	}
	cleaned := strings.TrimPrefix(path.Clean("/"+rel), "/")
	if cleaned == "" || cleaned == "." || cleaned != rel {
		return "", false
	}
	return rel, true
}

func pathWithinRoot(root, target string) bool {
	relative, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) && !filepath.IsAbs(relative)
}
