package studysync

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// Catalog and package files are deploy-tool output. The cap keeps a
	// mistaken or malicious file from exhausting memory during a read-only
	// request; packages themselves are documented as at most 8 MiB.
	maxDLCCatalogBytes int64 = 8 << 20
	maxDLCPackageBytes int64 = 8 << 20
)

var (
	dlcPackageIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,48}$`)
	// Basic semver shape (major.minor.patch) without prerelease/build
	// suffixes; traversal and extension tricks never match.
	dlcVersionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

	errDLCFileMissing     = errors.New("dlc file missing")
	errDLCFileUnavailable = errors.New("dlc file unavailable")
)

// validDLCDirPath enforces the deployment contract for STUDY_SYNC_DLC_DIR:
// an absolute path with no whitespace or control characters. The directory
// itself does not need to exist for startup; reads report unavailable.
func validDLCDirPath(raw string) bool {
	if raw == "" || !utf8.ValidString(raw) || strings.ContainsAny(raw, "<>") || !filepath.IsAbs(raw) {
		return false
	}
	for _, r := range raw {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func isValidDLCPackageID(id string) bool {
	return dlcPackageIDPattern.MatchString(id)
}

func isValidDLCVersion(version string) bool {
	return len(version) <= 64 && dlcVersionPattern.MatchString(version)
}

func (s *Server) serveDLC(w http.ResponseWriter, r *http.Request, userKey string) {
	_ = userKey // DLC is global; authentication is still required.
	if s.dlcDir == "" {
		writeError(w, http.StatusServiceUnavailable, codeDLCUnavailable, nil)
		return
	}
	path := r.URL.Path
	switch path {
	case "/v1/dlc/catalog":
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed, nil)
			return
		}
		s.handleDLCCatalog(w)
		return
	}
	if strings.HasPrefix(path, "/v1/dlc/packages/") {
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed, nil)
			return
		}
		rest := strings.TrimPrefix(path, "/v1/dlc/packages/")
		parts := strings.Split(rest, "/")
		if len(parts) != 2 || !isValidDLCPackageID(parts[0]) || !isValidDLCVersion(parts[1]) {
			writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
			return
		}
		s.handleDLCPackage(w, parts[0], parts[1])
		return
	}
	writeError(w, http.StatusNotFound, codeNotFound, nil)
}

func (s *Server) handleDLCCatalog(w http.ResponseWriter) {
	data, err := readDLCFile(filepath.Join(s.dlcDir, "catalog.json"), maxDLCCatalogBytes)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, codeDLCUnavailable, nil)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) dlcPackagePath(id, version string) (string, bool) {
	root := filepath.Clean(s.dlcDir)
	candidate := filepath.Join(root, "packages", id, version+".html")
	rel, err := filepath.Rel(root, candidate)
	if err != nil || rel == "." || rel == ".." ||
		strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return candidate, true
}

func (s *Server) handleDLCPackage(w http.ResponseWriter, id, version string) {
	path, ok := s.dlcPackagePath(id, version)
	if !ok {
		writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
		return
	}
	data, err := readDLCFile(path, maxDLCPackageBytes)
	if errors.Is(err, errDLCFileMissing) {
		writeError(w, http.StatusNotFound, codeDLCNotFound, nil)
		return
	}
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, codeDLCUnavailable, nil)
		return
	}
	sum := sha256.Sum256(data)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Dlc-Sha256", hex.EncodeToString(sum[:]))
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// readDLCFile reads a regular file in one bounded pass. Errors are mapped by
// callers to fixed public codes; raw filesystem diagnostics never leave here.
func readDLCFile(path string, maxBytes int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errDLCFileMissing
		}
		return nil, errDLCFileUnavailable
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxBytes {
		return nil, errDLCFileUnavailable
	}
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil || int64(len(data)) > maxBytes {
		return nil, errDLCFileUnavailable
	}
	return data, nil
}
