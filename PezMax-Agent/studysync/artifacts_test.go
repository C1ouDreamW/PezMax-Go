package studysync

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

type multipartPart struct {
	name     string
	filename string
	content  []byte
}

func multipartBytes(parts []multipartPart) ([]byte, string) {
	const boundary = "studysync-test-boundary-x"
	var buf bytes.Buffer
	for _, part := range parts {
		buf.WriteString("--" + boundary + "\r\n")
		if part.filename != "" {
			buf.WriteString(`Content-Disposition: form-data; name="` + part.name + `"; filename="` + part.filename + "\"\r\n")
			buf.WriteString("Content-Type: application/octet-stream\r\n\r\n")
		} else {
			buf.WriteString(`Content-Disposition: form-data; name="` + part.name + "\"\r\n\r\n")
		}
		buf.Write(part.content)
		buf.WriteString("\r\n")
	}
	buf.WriteString("--" + boundary + "--\r\n")
	return buf.Bytes(), boundary
}

func artifactEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dir, "artifacts"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatalf("read artifacts dir: %v", err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func TestArtifactUploadDownloadHeadersIsolation(t *testing.T) {
	env := newTestEnv(t)
	aliceDir := userDirForKey(t, env, issuerPlatform, "101")
	content := []byte("hello artifact 学习内容")
	status, raw, _ := env.uploadArtifact(tokenAlice, "dir/my notes.txt", "学习笔记", content)
	if status != http.StatusCreated {
		t.Fatalf("upload status=%d body=%s", status, raw)
	}
	meta := decodeInto[ArtifactMetadata](t, raw)
	sum := sha256.Sum256(content)
	wantSHA := hex.EncodeToString(sum[:])
	if !isValidArtifactID(meta.ID) || meta.Title != "学习笔记" || meta.Filename != "my notes.txt" ||
		meta.Size != int64(len(content)) || meta.SHA256 != wantSHA || meta.CreatedAt == "" ||
		!strings.HasPrefix(meta.MediaType, "text/plain") {
		t.Fatalf("unexpected artifact metadata: %+v", meta)
	}
	if strings.Contains(string(raw), env.dir) || strings.Contains(string(raw), tokenAlice) {
		t.Fatalf("upload response leaked path/token: %s", raw)
	}

	// Files live under opaque server IDs, no upload temp remains, sidecar matches.
	entries := artifactEntries(t, aliceDir)
	if len(entries) != 2 {
		t.Fatalf("expected bin+json, got %v", entries)
	}
	binBytes, err := os.ReadFile(filepath.Join(aliceDir, "artifacts", meta.ID+".bin"))
	if err != nil || !bytes.Equal(binBytes, content) {
		t.Fatalf("bin bytes mismatch err=%v bytes=%q", err, binBytes)
	}
	sidecarBytes, err := os.ReadFile(filepath.Join(aliceDir, "artifacts", meta.ID+".json"))
	if err != nil {
		t.Fatalf("read sidecar: %v", err)
	}
	sidecar := decodeInto[ArtifactMetadata](t, sidecarBytes)
	if sidecar != meta {
		t.Fatalf("sidecar mismatch: %+v vs %+v", sidecar, meta)
	}

	// Owner download returns exact bytes and safe headers.
	status, dlBytes, headers := env.downloadArtifact(tokenAlice, meta.ID)
	if status != http.StatusOK || !bytes.Equal(dlBytes, content) {
		t.Fatalf("download status=%d bytes=%q", status, dlBytes)
	}
	if headers.Get("Content-Disposition") == "" || !strings.HasPrefix(headers.Get("Content-Disposition"), "attachment") {
		t.Fatalf("unsafe Content-Disposition: %q", headers.Get("Content-Disposition"))
	}
	if headers.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff: %v", headers)
	}
	if headers.Get("Content-Length") != strconv.Itoa(len(content)) {
		t.Fatalf("Content-Length=%q want %d", headers.Get("Content-Length"), len(content))
	}
	if headers.Get("Content-Type") != meta.MediaType || !strings.HasPrefix(headers.Get("Content-Type"), "text/plain") {
		t.Fatalf("download content-type=%q", headers.Get("Content-Type"))
	}
	if headers.Get("Cache-Control") != "no-store" {
		t.Fatalf("download missing no-store")
	}

	// Rotated bearer for same subject downloads the same artifact.
	status, dlBytes, _ = env.downloadArtifact(tokenAlice2, meta.ID)
	if status != http.StatusOK || !bytes.Equal(dlBytes, content) {
		t.Fatalf("rotated download status=%d bytes=%q", status, dlBytes)
	}

	// Different user gets 404 with fixed error and no path/token.
	status, raw, _ = env.downloadArtifact(tokenBob, meta.ID)
	expectError(t, status, raw, http.StatusNotFound, codeArtifactNotFound)
	if strings.Contains(string(raw), env.dir) || strings.Contains(string(raw), tokenBob) {
		t.Fatalf("isolation error leaked: %s", raw)
	}
	// Malformed/nonexistent artifact IDs are 404 as well.
	for _, id := range []string{"bad", "art_", "art_" + strings.Repeat("0", 32)} {
		status, raw, _ = env.downloadArtifact(tokenAlice, id)
		expectError(t, status, raw, http.StatusNotFound, codeArtifactNotFound)
	}

	// Active content (HTML) is sanitized to application/octet-stream.
	html := []byte("<html><body><script>alert(1)</script></body></html>")
	status, raw, _ = env.uploadArtifact(tokenAlice, "evil.html", "", html)
	if status != http.StatusCreated {
		t.Fatalf("html upload status=%d body=%s", status, raw)
	}
	htmlMeta := decodeInto[ArtifactMetadata](t, raw)
	if htmlMeta.MediaType != "application/octet-stream" || htmlMeta.Title != "evil.html" {
		t.Fatalf("active html not sanitized: %+v", htmlMeta)
	}
	status, dlBytes, headers = env.downloadArtifact(tokenAlice, htmlMeta.ID)
	if status != http.StatusOK || !bytes.Equal(dlBytes, html) ||
		headers.Get("Content-Type") != "application/octet-stream" ||
		!strings.HasPrefix(headers.Get("Content-Disposition"), "attachment") ||
		headers.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("sanitized download headers=%v status=%d", headers, status)
	}

	// Display filename is cleaned of path traversal/control characters.
	status, raw, _ = env.uploadArtifact(tokenAlice, "../../evil.exe", "", []byte("bin"))
	if status != http.StatusCreated {
		t.Fatalf("evil filename upload status=%d body=%s", status, raw)
	}
	dirtyMeta := decodeInto[ArtifactMetadata](t, raw)
	if dirtyMeta.Filename != "evil.exe" || strings.ContainsAny(dirtyMeta.Filename, `/\`) ||
		dirtyMeta.Title != "evil.exe" {
		t.Fatalf("filename not sanitized: %+v", dirtyMeta)
	}

	// Bob has an independent quota/directory and can upload his own artifact.
	status, raw, _ = env.uploadArtifact(tokenBob, "bob.txt", "bob note", []byte("bob bytes"))
	if status != http.StatusCreated {
		t.Fatalf("bob upload status=%d body=%s", status, raw)
	}
}

func TestArtifactMultipartStrictValidation(t *testing.T) {
	env := newTestEnv(t)
	aliceDir := userDirForKey(t, env, issuerPlatform, "101")

	// Unknown form fields (provider/apiKey) and invalid shapes are rejected
	// before any artifact file is persisted.
	cases := []struct {
		name        string
		contentType string
		body        []byte
	}{
		{"missing file", "", func() []byte {
			b, bd := multipartBytes([]multipartPart{{name: "title", content: []byte("只有标题")}})
			return append([]byte("BOUNDARY:"+bd+":"), b...)
		}()},
		{"unknown field apiKey", "", func() []byte {
			b, bd := multipartBytes([]multipartPart{
				{name: "file", filename: "a.txt", content: []byte("x")},
				{name: "apiKey", content: []byte("sk-secret")},
			})
			return append([]byte("BOUNDARY:"+bd+":"), b...)
		}()},
		{"unknown field provider", "", func() []byte {
			b, bd := multipartBytes([]multipartPart{
				{name: "provider", content: []byte("openai")},
				{name: "file", filename: "a.txt", content: []byte("x")},
			})
			return append([]byte("BOUNDARY:"+bd+":"), b...)
		}()},
		{"duplicate file", "", func() []byte {
			b, bd := multipartBytes([]multipartPart{
				{name: "file", filename: "a.txt", content: []byte("a")},
				{name: "file", filename: "b.txt", content: []byte("b")},
			})
			return append([]byte("BOUNDARY:"+bd+":"), b...)
		}()},
		{"duplicate title", "", func() []byte {
			b, bd := multipartBytes([]multipartPart{
				{name: "file", filename: "a.txt", content: []byte("a")},
				{name: "title", content: []byte("t1")},
				{name: "title", content: []byte("t2")},
			})
			return append([]byte("BOUNDARY:"+bd+":"), b...)
		}()},
		{"empty title", "", func() []byte {
			b, bd := multipartBytes([]multipartPart{
				{name: "file", filename: "a.txt", content: []byte("a")},
				{name: "title", content: []byte("   ")},
			})
			return append([]byte("BOUNDARY:"+bd+":"), b...)
		}()},
		{"title too long", "", func() []byte {
			b, bd := multipartBytes([]multipartPart{
				{name: "file", filename: "a.txt", content: []byte("a")},
				{name: "title", content: []byte(strings.Repeat("标", 70))},
			})
			return append([]byte("BOUNDARY:"+bd+":"), b...)
		}()},
		{"too many parts", "", func() []byte {
			parts := make([]multipartPart, 0, 9)
			for i := 0; i < 9; i++ {
				parts = append(parts, multipartPart{name: "title", content: []byte(fmt.Sprintf("t%d", i))})
			}
			b, bd := multipartBytes(parts)
			return append([]byte("BOUNDARY:"+bd+":"), b...)
		}()},
		{"not multipart", "application/json", []byte(`{"file":"x"}`)},
		{"multipart no boundary", "multipart/form-data", []byte("garbage")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := tc.body
			contentType := tc.contentType
			if strings.HasPrefix(string(body), "BOUNDARY:") {
				parts := strings.SplitN(strings.TrimPrefix(string(body), "BOUNDARY:"), ":", 2)
				contentType = "multipart/form-data; boundary=" + parts[0]
				body = []byte(parts[1])
			}
			status, raw, _ := env.request(http.MethodPost, "/v1/study/artifacts", tokenAlice, body, contentType)
			expectError(t, status, raw, http.StatusBadRequest, codeInvalidInput)
			if strings.Contains(string(raw), "sk-secret") || strings.Contains(string(raw), env.dir) {
				t.Fatalf("validation error leaked input/path: %s", raw)
			}
		})
	}
	if entries := artifactEntries(t, aliceDir); len(entries) != 0 {
		t.Fatalf("rejected multipart requests persisted artifacts/temps: %v", entries)
	}
	// No raw rejected field text was written anywhere.
	if matches, _ := filepathGlob(filepath.Join(aliceDir, "*")); len(matches) > 0 {
		for _, p := range matches {
			data, _ := os.ReadFile(p)
			if strings.Contains(string(data), "sk-secret") || strings.Contains(string(data), "provider") {
				t.Fatalf("rejected field persisted in %s", p)
			}
		}
	}
}

func filepathGlob(pattern string) ([]string, error) {
	return filepath.Glob(pattern)
}

func TestArtifactSizeLimitQuotaAndDefaults(t *testing.T) {
	if DefaultMaxArtifactBytes != 16<<20 || DefaultUserStorageLimitBytes != 64<<20 {
		t.Fatalf("default limits changed: max=%d user=%d", DefaultMaxArtifactBytes, DefaultUserStorageLimitBytes)
	}
	defaultServer, err := NewServer(Options{Enabled: true, DataDir: t.TempDir(), Resolver: newFakeResolver()})
	if err != nil {
		t.Fatalf("NewServer default: %v", err)
	}
	if defaultServer.maxArtifactBytes != 16<<20 || defaultServer.userStorageLimitBytes != 64<<20 {
		t.Fatalf("server default limits max=%d user=%d", defaultServer.maxArtifactBytes, defaultServer.userStorageLimitBytes)
	}

	env := newTestEnvWithOptions(t, envOptions{maxArtifactBytes: 1024, userLimitBytes: 2048})
	aliceDir := userDirForKey(t, env, issuerPlatform, "101")

	// 1025 bytes > per-file 1024 limit => 413 and no artifact persisted.
	status, raw, _ := env.uploadArtifact(tokenAlice, "too-big.bin", "", bytes.Repeat([]byte("a"), 1025))
	expectError(t, status, raw, http.StatusRequestEntityTooLarge, codeArtifactTooLarge)
	if entries := artifactEntries(t, aliceDir); len(entries) != 0 {
		t.Fatalf("oversized upload persisted entries: %v", entries)
	}
	if strings.Contains(string(raw), env.dir) {
		t.Fatalf("413 leaked path: %s", raw)
	}

	// Two files of exactly 1024 fill the 2048 per-user quota.
	for i := 0; i < 2; i++ {
		status, raw, _ = env.uploadArtifact(tokenAlice, fmt.Sprintf("ok%d.bin", i), "", bytes.Repeat([]byte("b"), 1024))
		if status != http.StatusCreated {
			t.Fatalf("upload %d status=%d body=%s", i, status, raw)
		}
	}
	if entries := artifactEntries(t, aliceDir); len(entries) != 4 {
		t.Fatalf("expected 2 artifacts (4 files), got %v", entries)
	}
	// One more byte exceeds quota => 409 STORAGE_LIMIT and no new files.
	status, raw, _ = env.uploadArtifact(tokenAlice, "over.bin", "", []byte("c"))
	expectError(t, status, raw, http.StatusConflict, codeStorageLimit)
	entries := artifactEntries(t, aliceDir)
	if len(entries) != 4 {
		t.Fatalf("quota rejection persisted files: %v", entries)
	}
	for _, name := range entries {
		if strings.HasPrefix(name, ".") || strings.HasPrefix(name, ".upload") {
			t.Fatalf("temp upload left behind: %s", name)
		}
	}
	// Quota is per user: bob can still upload.
	status, raw, _ = env.uploadArtifact(tokenBob, "bob.bin", "", bytes.Repeat([]byte("d"), 1024))
	if status != http.StatusCreated {
		t.Fatalf("bob upload under his own quota status=%d body=%s", status, raw)
	}
}

func TestArtifactAttachmentsOnCompletedMessage(t *testing.T) {
	env := newTestEnv(t)
	aliceDir := userDirForKey(t, env, issuerPlatform, "101")
	status, raw, _ := env.uploadArtifact(tokenAlice, "a.txt", "附件一", []byte("ATTACHMENT_RAW_BYTES_MARKER_ONE"))
	if status != http.StatusCreated {
		t.Fatalf("upload a status=%d body=%s", status, raw)
	}
	artA := decodeInto[ArtifactMetadata](t, raw)
	status, raw, _ = env.uploadArtifact(tokenAlice, "b.bin", "附件二", []byte{0, 1, 2, 3, 250})
	if status != http.StatusCreated {
		t.Fatalf("upload b status=%d body=%s", status, raw)
	}
	artB := decodeInto[ArtifactMetadata](t, raw)

	session := env.createSession(tokenAlice, "附件会话")
	sid := session.ID
	_, turn, _ := env.createTurn(tokenAlice, sid, "req-attach-001", validDeviceA(), "发附件")
	status, _ = env.startTurn(tokenAlice, sid, turn.Turn.ID, validDeviceA(), turn.Turn.Generation)
	if status != http.StatusOK {
		t.Fatalf("start status=%d", status)
	}
	status, raw = env.finishTurn(tokenAlice, sid, turn.Turn.ID, validDeviceA(), turn.Turn.Generation, "completed", map[string]any{
		"text": "回答附带产物", "attachments": []string{artA.ID, artB.ID},
	})
	if status != http.StatusOK {
		t.Fatalf("finish with attachments status=%d body=%s", status, raw)
	}
	status, raw, _ = env.jsonRequest(http.MethodGet, "/v1/study/sessions/"+sid, tokenAlice2, nil)
	if status != http.StatusOK {
		t.Fatalf("GET session with attachments status=%d body=%s", status, raw)
	}
	if strings.Contains(string(raw), "ATTACHMENT_RAW_BYTES_MARKER_ONE") || strings.Contains(string(raw), aliceDir) {
		t.Fatalf("session JSON embedded raw attachment/path: %s", raw)
	}
	got := decodeInto[Session](t, raw)
	if len(got.Messages) != 2 || len(got.Messages[1].Attachments) != 2 {
		t.Fatalf("attachment metadata missing: %+v", got.Messages)
	}
	if got.Messages[1].Attachments[0] != artA || got.Messages[1].Attachments[1] != artB {
		t.Fatalf("saved attachment metadata mismatch: %+v", got.Messages[1].Attachments)
	}
	if got.Messages[1].Sources == nil || len(got.Messages[1].Sources) != 0 {
		t.Fatalf("assistant sources not []: %+v", got.Messages[1].Sources)
	}
	// Other device of same user sees metadata and can download both.
	for _, art := range []ArtifactMetadata{artA, artB} {
		status, dl, _ := env.downloadArtifact(tokenAlice2, art.ID)
		if status != http.StatusOK || int64(len(dl)) != art.Size {
			t.Fatalf("download attached artifact %s status=%d len=%d", art.ID, status, len(dl))
		}
	}

	// Invalid attachment references are rejected without writing assistant message.
	bobSession := env.createSession(tokenBob, "bob 附件会话")
	_, bobTurn, _ := env.createTurn(tokenBob, bobSession.ID, "req-attach-bob", validDeviceB(), "bob 问题")
	status, _ = env.startTurn(tokenBob, bobSession.ID, bobTurn.Turn.ID, validDeviceB(), bobTurn.Turn.Generation)
	if status != http.StatusOK {
		t.Fatalf("bob start status=%d", status)
	}
	beforeBob := env.getSession(tokenBob, bobSession.ID)
	status, raw = env.finishTurn(tokenBob, bobSession.ID, bobTurn.Turn.ID, validDeviceB(), bobTurn.Turn.Generation, "completed", map[string]any{
		"text": "越权附件", "attachments": []string{artA.ID},
	})
	expectError(t, status, raw, http.StatusBadRequest, codeInvalidInput)
	if strings.Contains(string(raw), aliceDir) || strings.Contains(string(raw), artA.SHA256) {
		t.Fatalf("cross-user attachment error leaked metadata: %s", raw)
	}
	afterBob := env.getSession(tokenBob, bobSession.ID)
	if afterBob.Version != beforeBob.Version || len(afterBob.Messages) != len(beforeBob.Messages) ||
		afterBob.Turns[0].AssistantMessageID != "" {
		t.Fatalf("invalid attachment finish wrote message: %+v", afterBob)
	}

	// Duplicate ID, malformed ID, nonexistent ID and unknown fields are 400.
	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{"duplicate id", map[string]any{"text": "x", "attachments": []string{artA.ID, artA.ID}}},
		{"malformed id", map[string]any{"text": "x", "attachments": []string{"bad-id"}}},
		{"nonexistent id", map[string]any{"text": "x", "attachments": []string{"art_" + strings.Repeat("0", 32)}}},
		{"unknown field", map[string]any{"text": "x", "attachments": []string{}, "provider": "openai"}},
		{"unknown apiKey", map[string]any{"text": "x", "attachments": []string{}, "apiKey": "sk-secret"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, raw := env.finishTurn(tokenBob, bobSession.ID, bobTurn.Turn.ID, validDeviceB(), bobTurn.Turn.Generation, "completed", tc.body)
			expectError(t, status, raw, http.StatusBadRequest, codeInvalidInput)
		})
	}
	afterInvalid := env.getSession(tokenBob, bobSession.ID)
	if afterInvalid.Version != beforeBob.Version || len(afterInvalid.Messages) != len(beforeBob.Messages) {
		t.Fatalf("invalid attachment payload changed session: %+v", afterInvalid)
	}
}
