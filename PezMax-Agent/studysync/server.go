package studysync

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant"
	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant/identity"
)

const (
	DefaultMaxArtifactBytes      int64 = 16 << 20
	DefaultUserStorageLimitBytes int64 = 64 << 20
)

// Options is deployment-owned configuration. Resolver is injected for tests;
// production wiring defaults to identity.PlatformResolver in cmd/studysyncd.
type Options struct {
	Enabled               bool
	DataDir               string
	DLCDir                string
	Resolver              assistant.IdentityResolver
	MaxArtifactBytes      int64
	UserStorageLimitBytes int64
}

type Server struct {
	enabled               bool
	dataDir               string
	dlcDir                string
	resolver              assistant.IdentityResolver
	maxArtifactBytes      int64
	userStorageLimitBytes int64
	locksMu               sync.Mutex
	locks                 map[string]*sync.Mutex
}

func NewServer(opts Options) (*Server, error) {
	if opts.DataDir != "" {
		if strings.ContainsAny(opts.DataDir, "\x00\r\n") || !filepath.IsAbs(opts.DataDir) {
			return nil, errors.New("studysync: data directory must be an absolute path")
		}
	}
	if opts.DLCDir != "" && !validDLCDirPath(opts.DLCDir) {
		return nil, errors.New("studysync: DLC directory must be an absolute path without whitespace or control characters")
	}
	if opts.MaxArtifactBytes < 0 || opts.UserStorageLimitBytes < 0 {
		return nil, errors.New("studysync: storage limits must not be negative")
	}
	maxArtifact := opts.MaxArtifactBytes
	if maxArtifact == 0 {
		maxArtifact = DefaultMaxArtifactBytes
	}
	userLimit := opts.UserStorageLimitBytes
	if userLimit == 0 {
		userLimit = DefaultUserStorageLimitBytes
	}
	dlcDir := ""
	if opts.DLCDir != "" {
		dlcDir = filepath.Clean(opts.DLCDir)
	}
	s := &Server{
		enabled:               opts.Enabled,
		dataDir:               filepath.Clean(opts.DataDir),
		dlcDir:                dlcDir,
		resolver:              opts.Resolver,
		maxArtifactBytes:      maxArtifact,
		userStorageLimitBytes: userLimit,
		locks:                 make(map[string]*sync.Mutex),
	}
	if !opts.Enabled {
		return s, nil
	}
	if opts.DataDir == "" {
		return nil, errors.New("studysync: data directory is required when enabled")
	}
	if opts.Resolver == nil {
		return nil, errors.New("studysync: identity resolver is required when enabled")
	}
	info, err := os.Stat(s.dataDir)
	if err == nil {
		if !info.IsDir() {
			return nil, errors.New("studysync: data directory is not a directory")
		}
	} else if errors.Is(err, os.ErrNotExist) {
		if err := ensurePrivateDir(s.dataDir); err != nil {
			return nil, errors.New("studysync: data directory cannot be created")
		}
	} else {
		return nil, errors.New("studysync: data directory is not accessible")
	}
	return s, nil
}

func (s *Server) lockFor(userKey string) *sync.Mutex {
	s.locksMu.Lock()
	defer s.locksMu.Unlock()
	lock, ok := s.locks[userKey]
	if !ok {
		lock = &sync.Mutex{}
		s.locks[userKey] = lock
	}
	return lock
}

// userKey hashes issuer+subject with a NUL separator and never retains the
// bearer token. Reissuing a token for the same platform subject maps to the
// same private directory.
func userKeyFor(ident assistant.Identity) (string, bool) {
	if ident.Issuer == "" || ident.Subject == "" ||
		strings.ContainsAny(ident.Issuer+ident.Subject, "\x00\r\n") ||
		len(ident.Issuer) > 2048 || len(ident.Subject) > 64 {
		return "", false
	}
	sum := sha256.Sum256([]byte(ident.Issuer + "\x00" + ident.Subject))
	return hex.EncodeToString(sum[:]), true
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.URL == nil {
		writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
		return
	}
	path := r.URL.Path
	switch path {
	case "/healthz":
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed, nil)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	case "/readyz":
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed, nil)
			return
		}
		s.handleReady(w)
		return
	}
	if path == "/v1/study" || strings.HasPrefix(path, "/v1/study/") {
		if !s.enabled {
			writeError(w, http.StatusServiceUnavailable, codeServiceDisabled, nil)
			return
		}
		userKey, ok := s.authenticate(w, r)
		if !ok {
			return
		}
		s.routeAPI(w, r, userKey)
		return
	}
	if path == "/v1/dlc" || strings.HasPrefix(path, "/v1/dlc/") {
		if !s.enabled {
			writeError(w, http.StatusServiceUnavailable, codeDLCUnavailable, nil)
			return
		}
		userKey, ok := s.authenticate(w, r)
		if !ok {
			return
		}
		s.serveDLC(w, r, userKey)
		return
	}
	writeError(w, http.StatusNotFound, codeNotFound, nil)
}

func (s *Server) handleReady(w http.ResponseWriter) {
	if !s.enabled {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "disabled"})
		return
	}
	if !s.dataDirWritable() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "not_ready"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

func (s *Server) dataDirWritable() bool {
	if s.dataDir == "" {
		return false
	}
	tmp, err := os.CreateTemp(s.dataDir, ".ready-*")
	if err != nil {
		return false
	}
	name := tmp.Name()
	_ = tmp.Chmod(0o600)
	if _, err := tmp.Write([]byte("ok")); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return false
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return false
	}
	if err := os.Remove(name); err != nil {
		return false
	}
	return true
}

func (s *Server) authenticate(w http.ResponseWriter, r *http.Request) (string, bool) {
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		writeError(w, http.StatusUnauthorized, codeAuthRequired, nil)
		return "", false
	}
	fields := strings.Fields(values[0])
	if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") {
		writeError(w, http.StatusUnauthorized, codeAuthRequired, nil)
		return "", false
	}
	token := fields[1]
	invalidToken := token == "" || len(token) > 8192
	if !invalidToken {
		for i := 0; i < len(token); i++ {
			if token[i] < 0x21 || token[i] > 0x7e {
				invalidToken = true
				break
			}
		}
	}
	if invalidToken {
		writeError(w, http.StatusUnauthorized, codeAuthRequired, nil)
		return "", false
	}
	if s.resolver == nil {
		writeError(w, http.StatusServiceUnavailable, codeAuthUnavailable, nil)
		return "", false
	}
	ident, err := s.resolver.Resolve(r.Context(), token)
	if err != nil {
		// Never echo the resolver error or token: upstream bodies and
		// diagnostics are untrusted and the bearer must not leak into logs or
		// responses.
		switch {
		case errors.Is(err, identity.ErrUnauthenticated), errors.Is(err, identity.ErrInvalidIdentity):
			writeError(w, http.StatusUnauthorized, codeAuthInvalid, nil)
		case errors.Is(err, identity.ErrUnavailable):
			writeError(w, http.StatusServiceUnavailable, codeAuthUnavailable, nil)
		default:
			writeError(w, http.StatusUnauthorized, codeAuthInvalid, nil)
		}
		return "", false
	}
	userKey, ok := userKeyFor(ident)
	if !ok {
		writeError(w, http.StatusUnauthorized, codeAuthInvalid, nil)
		return "", false
	}
	return userKey, true
}

func (s *Server) routeAPI(w http.ResponseWriter, r *http.Request, userKey string) {
	path := strings.TrimPrefix(r.URL.Path, "/")
	parts := strings.Split(path, "/")
	// All valid study routes start with v1/study.
	if len(parts) < 3 || parts[0] != "v1" || parts[1] != "study" {
		writeError(w, http.StatusNotFound, codeNotFound, nil)
		return
	}
	switch {
	case len(parts) == 3 && parts[2] == "memory":
		switch r.Method {
		case http.MethodGet:
			s.handleMemoryGet(w, r, userKey)
		case http.MethodPut:
			s.handleMemoryPut(w, r, userKey)
		default:
			writeError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed, nil)
		}
		return
	case len(parts) == 3 && parts[2] == "memory.md":
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed, nil)
			return
		}
		s.handleMemoryMarkdown(w, r, userKey)
		return
	case len(parts) == 4 && parts[2] == "memory" && parts[3] == "context":
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed, nil)
			return
		}
		s.handleMemoryContext(w, r, userKey)
		return
	case len(parts) == 4 && parts[2] == "memory" && parts[3] == "remember":
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed, nil)
			return
		}
		s.handleMemoryRemember(w, r, userKey)
		return
	case len(parts) == 4 && parts[2] == "memory" && parts[3] == "markdown":
		if r.Method != http.MethodPut {
			writeError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed, nil)
			return
		}
		s.handleMemoryMarkdownPut(w, r, userKey)
		return
	case len(parts) == 4 && parts[2] == "memory" && parts[3] == "enabled":
		if r.Method != http.MethodPut {
			writeError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed, nil)
			return
		}
		s.handleMemoryEnabled(w, r, userKey)
		return
	case len(parts) == 3 && parts[2] == "sessions":
		switch r.Method {
		case http.MethodGet:
			s.handleSessionList(w, r, userKey)
		case http.MethodPost:
			s.handleSessionCreate(w, r, userKey)
		default:
			writeError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed, nil)
		}
		return
	case len(parts) == 4 && parts[2] == "sessions":
		if parts[3] == "order" && r.Method == http.MethodPut {
			s.handleSessionOrder(w, r, userKey)
			return
		}
		switch r.Method {
		case http.MethodGet:
			s.handleSessionGet(w, r, userKey, parts[3])
		case http.MethodPatch:
			s.handleSessionRename(w, r, userKey, parts[3])
		case http.MethodDelete:
			s.handleSessionDelete(w, r, userKey, parts[3])
		default:
			writeError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed, nil)
		}
		return
	case len(parts) == 5 && parts[2] == "sessions" && parts[4] == "turns":
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed, nil)
			return
		}
		s.handleTurnCreate(w, r, userKey, parts[3])
		return
	case len(parts) == 5 && parts[2] == "sessions" && parts[4] == "takeover":
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed, nil)
			return
		}
		s.handleTakeover(w, r, userKey, parts[3])
		return
	case len(parts) == 7 && parts[2] == "sessions" && parts[4] == "turns":
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed, nil)
			return
		}
		switch parts[6] {
		case "start":
			s.handleTurnStart(w, r, userKey, parts[3], parts[5])
		case "finish":
			s.handleTurnFinish(w, r, userKey, parts[3], parts[5])
		case "stop":
			s.handleTurnStop(w, r, userKey, parts[3], parts[5])
		case "rewrite":
			s.handleTurnRewrite(w, r, userKey, parts[3], parts[5])
		default:
			writeError(w, http.StatusNotFound, codeNotFound, nil)
		}
		return
	case len(parts) == 3 && parts[2] == "artifacts":
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed, nil)
			return
		}
		s.handleArtifactUpload(w, r, userKey)
		return
	case len(parts) == 4 && parts[2] == "artifacts":
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed, nil)
			return
		}
		s.handleArtifactDownload(w, r, userKey, parts[3])
		return
	}
	writeError(w, http.StatusNotFound, codeNotFound, nil)
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r.Body == nil {
		writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
		return false
	}
	body := http.MaxBytesReader(w, r.Body, maxRequestBodyBytes+1)
	decoder := json.NewDecoder(body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
		return false
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
		return false
	}
	return true
}
