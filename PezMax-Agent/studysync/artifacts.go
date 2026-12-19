package studysync

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

const maxMultipartParts = 8

// safeMediaType keeps only passive content types. Anything active (HTML, SVG,
// XML, JavaScript, unknown) is served as application/octet-stream with
// Content-Disposition: attachment and nosniff.
func safeMediaType(raw string) string {
	if raw == "" {
		return "application/octet-stream"
	}
	base, params, err := mime.ParseMediaType(raw)
	if err != nil {
		return "application/octet-stream"
	}
	base = strings.ToLower(base)
	switch base {
	case "image/png", "image/jpeg", "image/gif", "image/webp",
		"application/pdf", "application/zip",
		"audio/mpeg", "audio/ogg", "video/mp4", "video/webm":
		return base
	case "text/plain":
		if charset, ok := params["charset"]; ok && strings.EqualFold(charset, "utf-8") {
			return "text/plain; charset=utf-8"
		}
		return "text/plain; charset=utf-8"
	default:
		return "application/octet-stream"
	}
}

func sanitizeFilename(raw string) string {
	// Treat both slash styles as path separators regardless of host OS.
	if idx := strings.LastIndexAny(raw, "/\\"); idx >= 0 {
		raw = raw[idx+1:]
	}
	var b strings.Builder
	for _, r := range raw {
		if r < 0x20 || r == 0x7f || r == '"' || r == '\'' || r == '<' || r == '>' || r == '|' || r == '?' || r == '*' {
			continue
		}
		b.WriteRune(r)
	}
	name := strings.TrimSpace(b.String())
	if name == "" || name == "." || name == ".." || !utf8.ValidString(name) {
		return "file"
	}
	for len(name) > maxArtifactFilenameBytes {
		// Trim by runes so UTF-8 stays valid.
		runes := []rune(name)
		if len(runes) <= 1 {
			break
		}
		name = string(runes[:len(runes)-1])
	}
	if name == "" {
		return "file"
	}
	return name
}

func (s *Server) handleArtifactUpload(w http.ResponseWriter, r *http.Request, userKey string) {
	lock := s.lockFor(userKey)
	lock.Lock()
	defer lock.Unlock()

	if r.Body == nil {
		writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
		return
	}
	reader, err := r.MultipartReader()
	if err != nil {
		writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
		return
	}
	dir, err := s.ensureUserSubdir(userKey, "artifacts")
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}

	var (
		fileSeen   bool
		titleSet   bool
		title      string
		filename   string
		tmpFile    *os.File
		tmpPath    string
		hasher     = sha256.New()
		size       int64
		sniff      [512]byte
		sniffLen   int
		cleanupTmp = func() {
			if tmpPath != "" {
				_ = os.Remove(tmpPath)
				tmpPath = ""
			}
		}
	)
	defer cleanupTmp()

	for partCount := 0; ; partCount++ {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
			return
		}
		if partCount >= maxMultipartParts {
			_ = part.Close()
			writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
			return
		}
		name := part.FormName()
		switch name {
		case "file":
			if fileSeen {
				_ = part.Close()
				writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
				return
			}
			fileSeen = true
			filename = sanitizeFilename(part.FileName())
			tmpFile, err = os.CreateTemp(dir, ".upload-*")
			if err != nil {
				_ = part.Close()
				writeError(w, http.StatusInternalServerError, codeInternal, nil)
				return
			}
			tmpPath = tmpFile.Name()
			if err := tmpFile.Chmod(0o600); err != nil {
				_ = part.Close()
				_ = tmpFile.Close()
				writeError(w, http.StatusInternalServerError, codeInternal, nil)
				return
			}
			buf := make([]byte, 32*1024)
			for {
				n, readErr := part.Read(buf)
				if n > 0 {
					size += int64(n)
					if size > s.maxArtifactBytes {
						_ = part.Close()
						_ = tmpFile.Close()
						writeError(w, http.StatusRequestEntityTooLarge, codeArtifactTooLarge, nil)
						return
					}
					if sniffLen < len(sniff) {
						copied := copy(sniff[sniffLen:], buf[:n])
						sniffLen += copied
					}
					if _, err := hasher.Write(buf[:n]); err != nil {
						_ = part.Close()
						_ = tmpFile.Close()
						writeError(w, http.StatusInternalServerError, codeInternal, nil)
						return
					}
					if _, err := tmpFile.Write(buf[:n]); err != nil {
						_ = part.Close()
						_ = tmpFile.Close()
						writeError(w, http.StatusInternalServerError, codeInternal, nil)
						return
					}
				}
				if errors.Is(readErr, io.EOF) {
					break
				}
				if readErr != nil {
					_ = part.Close()
					_ = tmpFile.Close()
					writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
					return
				}
			}
			if err := tmpFile.Sync(); err != nil {
				_ = part.Close()
				_ = tmpFile.Close()
				writeError(w, http.StatusInternalServerError, codeInternal, nil)
				return
			}
			if err := tmpFile.Close(); err != nil {
				_ = part.Close()
				writeError(w, http.StatusInternalServerError, codeInternal, nil)
				return
			}
			_ = part.Close()
		case "title":
			if titleSet {
				_ = part.Close()
				writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
				return
			}
			titleSet = true
			limited := io.LimitReader(part, maxArtifactTitleBytes+2)
			data, err := io.ReadAll(limited)
			_ = part.Close()
			if err != nil || len(data) > maxArtifactTitleBytes {
				writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
				return
			}
			trimmed := strings.TrimSpace(string(data))
			if trimmed == "" || !validRequiredText(trimmed, maxArtifactTitleBytes) {
				writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
				return
			}
			title = trimmed
		default:
			_ = part.Close()
			// Any unknown form field (including provider/apiKey) is rejected
			// before anything is persisted.
			writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
			return
		}
	}
	if !fileSeen {
		writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
		return
	}
	if title == "" {
		title = filename
	}
	usage, err := s.artifactUsageBytes(userKey)
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	if usage+size > s.userStorageLimitBytes {
		writeError(w, http.StatusConflict, codeStorageLimit, nil)
		return
	}
	artifactID, err := newRandomID("art_")
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	meta := ArtifactMetadata{
		ID:        artifactID,
		Title:     title,
		Filename:  filename,
		MediaType: safeMediaType(http.DetectContentType(sniff[:sniffLen])),
		Size:      size,
		SHA256:    hex.EncodeToString(hasher.Sum(nil)),
		CreatedAt: nowTimestamp(),
	}
	binPath := filepath.Join(dir, artifactID+".bin")
	if err := os.Rename(tmpPath, binPath); err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	tmpPath = ""
	if err := os.Chmod(binPath, 0o600); err != nil {
		_ = os.Remove(binPath)
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	if err := syncDir(dir); err != nil {
		_ = os.Remove(binPath)
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	if err := writeJSONAtomic(dir, artifactID+".json", meta); err != nil {
		_ = os.Remove(binPath)
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	writeJSON(w, http.StatusCreated, meta)
}

func (s *Server) handleArtifactDownload(w http.ResponseWriter, r *http.Request, userKey, artifactID string) {
	if !isValidArtifactID(artifactID) {
		writeError(w, http.StatusNotFound, codeArtifactNotFound, nil)
		return
	}
	lock := s.lockFor(userKey)
	lock.Lock()
	defer lock.Unlock()
	meta, ok, err := s.readArtifactMeta(userKey, artifactID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, codeArtifactNotFound, nil)
		return
	}
	binPath := s.artifactBinPath(userKey, artifactID)
	file, err := os.Open(binPath)
	if errors.Is(err, os.ErrNotExist) {
		writeError(w, http.StatusNotFound, codeArtifactNotFound, nil)
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != meta.Size {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": sanitizeFilename(meta.Filename)})
	if disposition == "" {
		disposition = "attachment"
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'")
	w.Header().Set("Content-Type", safeMediaType(meta.MediaType))
	w.Header().Set("Content-Disposition", disposition)
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, file)
}
