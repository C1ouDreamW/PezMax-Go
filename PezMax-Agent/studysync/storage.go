package studysync

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

func newRandomID(prefix string) (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(raw[:]), nil
}

func ensurePrivateDir(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	return os.Chmod(path, 0o700)
}

func syncDir(path string) error {
	if runtime.GOOS == "windows" {
		// Windows does not support fsync on directory handles.
		return nil
	}
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	if err := dir.Sync(); err != nil {
		return err
	}
	return nil
}

// writeAtomic writes through a same-directory temporary file, fsyncs it and
// atomically replaces the destination so a crash cannot leave a half JSON file.
func writeAtomic(dir, name string, data []byte, perm os.FileMode) error {
	if err := ensurePrivateDir(dir); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	target := filepath.Join(dir, name)
	if err := os.Rename(tmpName, target); err != nil {
		return err
	}
	cleanup = false
	if err := os.Chmod(target, perm); err != nil {
		return err
	}
	return syncDir(dir)
}

func writeJSONAtomic(dir, name string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeAtomic(dir, name, data, 0o600)
}

func (s *Server) userDir(userKey string) string {
	return filepath.Join(s.dataDir, "users", userKey)
}

func (s *Server) ensureUserDir(userKey string) error {
	if err := ensurePrivateDir(s.dataDir); err != nil {
		return err
	}
	if err := ensurePrivateDir(filepath.Join(s.dataDir, "users")); err != nil {
		return err
	}
	return ensurePrivateDir(s.userDir(userKey))
}

func (s *Server) ensureUserSubdir(userKey, name string) (string, error) {
	if err := s.ensureUserDir(userKey); err != nil {
		return "", err
	}
	dir := filepath.Join(s.userDir(userKey), name)
	if err := ensurePrivateDir(dir); err != nil {
		return "", err
	}
	return dir, nil
}

func nowTimestamp() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}

func defaultMemory() MemoryDocument {
	return MemoryDocument{
		Enabled:     true,
		Revision:    0,
		UpdatedAt:   "",
		Major:       "",
		Grade:       nil,
		Courses:     []Course{},
		Preferences: []Preference{},
	}
}

func (s *Server) readMemory(userKey string) (MemoryDocument, bool, string, error) {
	path := filepath.Join(s.userDir(userKey), "memory.json")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		doc := defaultMemory()
		return doc, false, renderMemoryMarkdown(doc), nil
	}
	if err != nil {
		return MemoryDocument{}, false, "", err
	}
	var doc MemoryDocument
	if err := json.Unmarshal(data, &doc); err != nil {
		return MemoryDocument{}, false, "", err
	}
	if doc.Revision < 0 {
		return MemoryDocument{}, false, "", errors.New("stored memory revision is invalid")
	}
	normalizeMemoryDoc(&doc)
	if doc.Format == "markdown" {
		mdPath := filepath.Join(s.userDir(userKey), "memory.md")
		data, err := os.ReadFile(mdPath)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return MemoryDocument{}, false, "", err
		}
		// memory.md is canonical for free-form memory; JSON holds metadata only.
		content := string(data)
		doc.Markdown = &content
		return doc, true, content, nil
	}
	markdown := renderMemoryMarkdown(doc)
	// memory.json is the source of truth. Repair a missing or stale Markdown
	// projection on every load so a crash between the two writes self-heals.
	mdPath := filepath.Join(s.userDir(userKey), "memory.md")
	if existing, err := os.ReadFile(mdPath); err != nil || string(existing) != markdown {
		dir := s.userDir(userKey)
		if err := s.ensureUserDir(userKey); err != nil {
			return MemoryDocument{}, false, "", err
		}
		if err := writeAtomic(dir, "memory.md", []byte(markdown), 0o600); err != nil {
			return MemoryDocument{}, false, "", err
		}
	}
	return doc, true, markdown, nil
}

func (s *Server) saveMemory(userKey string, doc MemoryDocument) error {
	normalizeMemoryDoc(&doc)
	dir := s.userDir(userKey)
	if err := s.ensureUserDir(userKey); err != nil {
		return err
	}
	if doc.Format == "markdown" {
		if doc.Markdown == nil {
			return errors.New("markdown memory content is missing")
		}
		content := *doc.Markdown
		meta := doc
		meta.Markdown = nil
		if err := writeJSONAtomic(dir, "memory.json", meta); err != nil {
			return err
		}
		return writeAtomic(dir, "memory.md", []byte(content), 0o600)
	}
	markdown := renderMemoryMarkdown(doc)
	if err := writeJSONAtomic(dir, "memory.json", doc); err != nil {
		return err
	}
	return writeAtomic(dir, "memory.md", []byte(markdown), 0o600)
}

func renderMemoryMarkdown(doc MemoryDocument) string {
	var b strings.Builder
	b.WriteString("# 学习记忆\n\n")
	if doc.Enabled {
		b.WriteString("- 状态：已启用\n")
	} else {
		b.WriteString("- 状态：已关闭\n")
	}
	b.WriteString(fmt.Sprintf("- 修订：%d\n", doc.Revision))
	if doc.UpdatedAt == "" {
		b.WriteString("- 更新时间：（未更新）\n")
	} else {
		b.WriteString(fmt.Sprintf("- 更新时间：%s\n", doc.UpdatedAt))
	}
	b.WriteString("\n## 专业\n")
	if doc.Major == "" {
		b.WriteString("（未设置）\n")
	} else {
		b.WriteString(doc.Major + "\n")
	}
	b.WriteString("\n## 年级\n")
	if doc.Grade == nil {
		b.WriteString("（未设置）\n")
	} else {
		b.WriteString(fmt.Sprintf("%s（截至 %s）\n", doc.Grade.Value, doc.Grade.AsOfTerm))
	}
	b.WriteString("\n## 课程\n")
	if len(doc.Courses) == 0 {
		b.WriteString("（暂无）\n")
	}
	for _, course := range doc.Courses {
		b.WriteString(fmt.Sprintf("### %s (%s)\n", course.Name, course.ID))
		b.WriteString(fmt.Sprintf("- 学期：%s\n", course.Term))
		b.WriteString(fmt.Sprintf("- 状态：%s\n", course.Status))
		if course.ExamAt != "" {
			b.WriteString(fmt.Sprintf("- 考试时间：%s\n", course.ExamAt))
		}
		if len(course.Attempts) == 0 {
			b.WriteString("- 尝试：（暂无）\n")
		} else {
			b.WriteString("- 尝试：\n")
			for _, attempt := range course.Attempts {
				b.WriteString(fmt.Sprintf("  - %s | %s | %s", attempt.ID, attempt.Kind, attempt.Status))
				if attempt.ExamAt != "" {
					b.WriteString(fmt.Sprintf(" | %s", attempt.ExamAt))
				}
				if attempt.Note != "" {
					b.WriteString(fmt.Sprintf(" | %s", attempt.Note))
				}
				b.WriteString("\n")
			}
		}
	}
	b.WriteString("\n## 偏好\n")
	if len(doc.Preferences) == 0 {
		b.WriteString("（暂无）\n")
	}
	for _, pref := range doc.Preferences {
		b.WriteString(fmt.Sprintf("- %s（%s）：%s", pref.ID, pref.Topic, pref.Value))
		if pref.Scope != "" {
			b.WriteString(fmt.Sprintf(" [范围：%s]", pref.Scope))
		}
		if pref.Source != "" {
			b.WriteString(fmt.Sprintf(" [来源：%s]", pref.Source))
		}
		b.WriteString("\n")
	}
	return b.String()
}

func (s *Server) sessionFilePath(userKey, sid string) string {
	return filepath.Join(s.userDir(userKey), "sessions", sid+".json")
}

func (s *Server) readSession(userKey, sid string) (Session, bool, error) {
	if !isValidSessionID(sid) {
		return Session{}, false, nil
	}
	data, err := os.ReadFile(s.sessionFilePath(userKey, sid))
	if errors.Is(err, os.ErrNotExist) {
		return Session{}, false, nil
	}
	if err != nil {
		return Session{}, false, err
	}
	var session Session
	if err := json.Unmarshal(data, &session); err != nil {
		return Session{}, false, err
	}
	if session.ID != sid || session.Version < 1 {
		return Session{}, false, errors.New("stored session is invalid")
	}
	normalizeSessionArrays(&session)
	return session, true, nil
}

func (s *Server) saveSession(userKey string, session *Session) error {
	normalizeSessionArrays(session)
	dir, err := s.ensureUserSubdir(userKey, "sessions")
	if err != nil {
		return err
	}
	return writeJSONAtomic(dir, session.ID+".json", session)
}

func (s *Server) listSessions(userKey string) ([]SessionSummary, error) {
	if err := s.ensureUserDir(userKey); err != nil {
		return nil, err
	}
	dir := filepath.Join(s.userDir(userKey), "sessions")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return []SessionSummary{}, nil
	}
	if err != nil {
		return nil, err
	}
	summaries := make([]SessionSummary, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".json") || strings.HasPrefix(name, ".") {
			continue
		}
		sid := strings.TrimSuffix(name, ".json")
		if !isValidSessionID(sid) {
			continue
		}
		session, ok, err := s.readSession(userKey, sid)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		var active *Turn
		if session.ActiveTurnID != "" {
			for i := range session.Turns {
				if session.Turns[i].ID == session.ActiveTurnID {
					copyTurn := session.Turns[i]
					active = &copyTurn
					break
				}
			}
		}
		summaries = append(summaries, SessionSummary{
			ID:           session.ID,
			Title:        session.Title,
			Version:      session.Version,
			CreatedAt:    session.CreatedAt,
			UpdatedAt:    session.UpdatedAt,
			ActiveTurnID: session.ActiveTurnID,
			ActiveTurn:   active,
			MessageCount: len(session.Messages),
			TurnCount:    len(session.Turns),
		})
	}
	order, err := s.readSessionOrder(userKey)
	if err != nil {
		return nil, err
	}
	rank := make(map[string]int, len(order))
	for i, sid := range order {
		rank[sid] = i
	}
	sort.Slice(summaries, func(i, j int) bool {
		ri, iOrdered := rank[summaries[i].ID]
		rj, jOrdered := rank[summaries[j].ID]
		if iOrdered && jOrdered {
			return ri < rj
		}
		if iOrdered != jOrdered {
			return iOrdered
		}
		if summaries[i].UpdatedAt == summaries[j].UpdatedAt {
			return summaries[i].ID < summaries[j].ID
		}
		return summaries[i].UpdatedAt > summaries[j].UpdatedAt
	})
	return summaries, nil
}

func (s *Server) readSessionOrder(userKey string) ([]string, error) {
	path := filepath.Join(s.userDir(userKey), "session-order.json")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	var file sessionOrderFile
	if err := json.Unmarshal(data, &file); err != nil || file.IDs == nil {
		return nil, errors.New("stored session order is invalid")
	}
	seen := make(map[string]struct{}, len(file.IDs))
	for _, sid := range file.IDs {
		if !isValidSessionID(sid) {
			return nil, errors.New("stored session order is invalid")
		}
		if _, duplicate := seen[sid]; duplicate {
			return nil, errors.New("stored session order has duplicates")
		}
		seen[sid] = struct{}{}
	}
	return file.IDs, nil
}

func (s *Server) writeSessionOrder(userKey string, ids []string) error {
	if ids == nil {
		ids = []string{}
	}
	if err := s.ensureUserDir(userKey); err != nil {
		return err
	}
	return writeJSONAtomic(s.userDir(userKey), "session-order.json", sessionOrderFile{IDs: ids})
}

func (s *Server) prependSessionOrder(userKey, sid string) error {
	ids, err := s.readSessionOrder(userKey)
	if err != nil {
		return err
	}
	next := make([]string, 0, len(ids)+1)
	next = append(next, sid)
	for _, existing := range ids {
		if existing != sid {
			next = append(next, existing)
		}
	}
	return s.writeSessionOrder(userKey, next)
}

func (s *Server) artifactSidecarPath(userKey, id string) string {
	return filepath.Join(s.userDir(userKey), "artifacts", id+".json")
}

func (s *Server) artifactBinPath(userKey, id string) string {
	return filepath.Join(s.userDir(userKey), "artifacts", id+".bin")
}

func (s *Server) readArtifactMeta(userKey, id string) (ArtifactMetadata, bool, error) {
	if !isValidArtifactID(id) {
		return ArtifactMetadata{}, false, nil
	}
	data, err := os.ReadFile(s.artifactSidecarPath(userKey, id))
	if errors.Is(err, os.ErrNotExist) {
		return ArtifactMetadata{}, false, nil
	}
	if err != nil {
		return ArtifactMetadata{}, false, err
	}
	var meta ArtifactMetadata
	if err := json.Unmarshal(data, &meta); err != nil {
		return ArtifactMetadata{}, false, err
	}
	if meta.ID != id || meta.Size < 0 || meta.CreatedAt == "" {
		return ArtifactMetadata{}, false, errors.New("stored artifact metadata is invalid")
	}
	return meta, true, nil
}

func (s *Server) artifactUsageBytes(userKey string) (int64, error) {
	dir := filepath.Join(s.userDir(userKey), "artifacts")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var total int64
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".json") || strings.HasPrefix(name, ".") {
			continue
		}
		id := strings.TrimSuffix(name, ".json")
		if !isValidArtifactID(id) {
			continue
		}
		meta, ok, err := s.readArtifactMeta(userKey, id)
		if err != nil {
			return 0, err
		}
		if !ok {
			continue
		}
		total += meta.Size
	}
	return total, nil
}
