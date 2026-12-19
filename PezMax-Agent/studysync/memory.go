package studysync

import (
	"io"
	"net/http"
)

func (s *Server) handleMemoryGet(w http.ResponseWriter, r *http.Request, userKey string) {
	lock := s.lockFor(userKey)
	lock.Lock()
	defer lock.Unlock()
	doc, _, _, err := s.readMemory(userKey)
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	writeJSON(w, http.StatusOK, doc)
}

func (s *Server) handleMemoryContext(w http.ResponseWriter, r *http.Request, userKey string) {
	lock := s.lockFor(userKey)
	lock.Lock()
	defer lock.Unlock()
	doc, _, markdown, err := s.readMemory(userKey)
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	if !doc.Enabled {
		// Hibernated contexts carry only the switch and revision: no major,
		// courses, preferences or Markdown content may reach the Agent.
		writeJSON(w, http.StatusOK, memoryContextDisabled{Enabled: false, Revision: doc.Revision})
		return
	}
	writeJSON(w, http.StatusOK, memoryContextEnabled{
		Enabled:  true,
		Revision: doc.Revision,
		Memory:   doc,
		Markdown: markdown,
	})
}

func (s *Server) handleMemoryMarkdown(w http.ResponseWriter, r *http.Request, userKey string) {
	lock := s.lockFor(userKey)
	lock.Lock()
	defer lock.Unlock()
	_, _, markdown, err := s.readMemory(userKey)
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, markdown)
}

func (s *Server) handleMemoryPut(w http.ResponseWriter, r *http.Request, userKey string) {
	var in memoryInput
	if !decodeJSON(w, r, &in) {
		return
	}
	ok, courses, prefs := normalizeMemoryInput(&in)
	if !ok {
		writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
		return
	}
	lock := s.lockFor(userKey)
	lock.Lock()
	defer lock.Unlock()
	current, _, _, err := s.readMemory(userKey)
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	if *in.BaseRevision != current.Revision {
		currentRevision := current.Revision
		writeError(w, http.StatusConflict, codeRevisionConflict, &currentRevision)
		return
	}
	next := current
	next.Revision = current.Revision + 1
	next.UpdatedAt = nowTimestamp()
	next.Major = in.Major
	next.Grade = in.Grade
	next.Courses = courses
	next.Preferences = prefs
	next.Format = ""
	next.Markdown = nil
	if err := s.saveMemory(userKey, next); err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	writeJSON(w, http.StatusOK, next)
}

func (s *Server) handleMemoryRemember(w http.ResponseWriter, r *http.Request, userKey string) {
	var in memoryInput
	if !decodeJSON(w, r, &in) {
		return
	}
	ok, courses, prefs := normalizeMemoryInput(&in)
	if !ok {
		writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
		return
	}
	lock := s.lockFor(userKey)
	lock.Lock()
	defer lock.Unlock()
	current, _, _, err := s.readMemory(userKey)
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	if !current.Enabled {
		// Hibernated memory rejects automatic Agent writes without touching
		// the files at all; manual user edits remain available via PUT.
		writeError(w, http.StatusConflict, codeMemoryHibernated, nil)
		return
	}
	if *in.BaseRevision != current.Revision {
		currentRevision := current.Revision
		writeError(w, http.StatusConflict, codeRevisionConflict, &currentRevision)
		return
	}
	next := current
	next.Revision = current.Revision + 1
	next.UpdatedAt = nowTimestamp()
	next.Major = in.Major
	next.Grade = in.Grade
	next.Courses = courses
	next.Preferences = prefs
	next.Format = ""
	next.Markdown = nil
	if err := s.saveMemory(userKey, next); err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	writeJSON(w, http.StatusOK, next)
}

// PUT /v1/study/memory/markdown stores arbitrary free-form Markdown as the
// authoritative memory content. It preserves the enabled switch and uses the
// same optimistic revision check as structured memory.
func (s *Server) handleMemoryMarkdownPut(w http.ResponseWriter, r *http.Request, userKey string) {
	var in memoryMarkdownInput
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.BaseRevision == nil || *in.BaseRevision < 0 || in.Markdown == nil ||
		!validBoundedText(*in.Markdown, maxMemoryMarkdownBytes) {
		writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
		return
	}
	lock := s.lockFor(userKey)
	lock.Lock()
	defer lock.Unlock()
	current, _, _, err := s.readMemory(userKey)
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	if *in.BaseRevision != current.Revision {
		currentRevision := current.Revision
		writeError(w, http.StatusConflict, codeRevisionConflict, &currentRevision)
		return
	}
	next := current
	next.Revision = current.Revision + 1
	next.UpdatedAt = nowTimestamp()
	next.Format = "markdown"
	next.Markdown = in.Markdown
	next.Major = ""
	next.Grade = nil
	next.Courses = []Course{}
	next.Preferences = []Preference{}
	if err := s.saveMemory(userKey, next); err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	writeJSON(w, http.StatusOK, next)
}

func (s *Server) handleMemoryEnabled(w http.ResponseWriter, r *http.Request, userKey string) {
	var in enabledInput
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.Enabled == nil || in.BaseRevision == nil || *in.BaseRevision < 0 {
		writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
		return
	}
	lock := s.lockFor(userKey)
	lock.Lock()
	defer lock.Unlock()
	current, _, _, err := s.readMemory(userKey)
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	if *in.BaseRevision != current.Revision {
		currentRevision := current.Revision
		writeError(w, http.StatusConflict, codeRevisionConflict, &currentRevision)
		return
	}
	next := current
	next.Enabled = *in.Enabled
	next.Revision = current.Revision + 1
	next.UpdatedAt = nowTimestamp()
	if err := s.saveMemory(userKey, next); err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	writeJSON(w, http.StatusOK, next)
}
