package studysync

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

func findTurnIndex(session *Session, tid string) int {
	for i := range session.Turns {
		if session.Turns[i].ID == tid {
			return i
		}
	}
	return -1
}

func findTurnByRequestID(session *Session, requestID string) int {
	for i := range session.Turns {
		if session.Turns[i].RequestID == requestID {
			return i
		}
	}
	return -1
}

func turnUserText(session *Session, turn *Turn) string {
	for i := range session.Messages {
		if session.Messages[i].ID == turn.UserMessageID {
			return session.Messages[i].Text
		}
	}
	return ""
}

func nextGeneration(session *Session) int64 {
	var max int64
	for i := range session.Turns {
		if session.Turns[i].Generation > max {
			max = session.Turns[i].Generation
		}
	}
	return max + 1
}

func activeTurnIndex(session *Session) int {
	if session.ActiveTurnID == "" {
		return -1
	}
	return findTurnIndex(session, session.ActiveTurnID)
}

// activateNextQueued marks the earliest queued turn as the sole ready turn and
// assigns the next monotonic generation. Queue order is preserved by turn
// creation order, never by map iteration.
func activateNextQueued(session *Session) {
	session.ActiveTurnID = ""
	for i := range session.Turns {
		if session.Turns[i].State == "queued" {
			session.Turns[i].State = "ready"
			session.Turns[i].Generation = nextGeneration(session)
			session.ActiveTurnID = session.Turns[i].ID
			return
		}
	}
}

func appendUserMessage(session *Session, turnID, text, createdAt string) (Message, error) {
	msgID, err := newRandomID("msg_")
	if err != nil {
		return Message{}, err
	}
	msg := Message{
		ID:          msgID,
		Seq:         int64(len(session.Messages) + 1),
		Role:        "user",
		Text:        text,
		TurnID:      turnID,
		CreatedAt:   createdAt,
		Sources:     []Source{},
		Attachments: []ArtifactMetadata{},
	}
	session.Messages = append(session.Messages, msg)
	return msg, nil
}

// Session titles are derived once from the first user request. Keep this
// deterministic and rune-safe so every synced device sees the same summary.
func sessionTitleFromText(text string) string {
	cleaned := strings.Join(strings.Fields(strings.ReplaceAll(text, "\r\n", "\n")), " ")
	cleaned = strings.TrimLeft(cleaned, "#>-*`~ ")
	cleaned = strings.TrimRight(cleaned, " \t:：,，.。!！?？-")
	runes := []rune(cleaned)
	if len(runes) == 0 {
		return "新的学习会话"
	}
	if len(runes) <= 28 {
		return cleaned
	}
	return strings.TrimSpace(string(runes[:27])) + "…"
}

func copyTurn(turn Turn) Turn {
	copied := turn
	if turn.StartedAt != nil {
		v := *turn.StartedAt
		copied.StartedAt = &v
	}
	if turn.FinishedAt != nil {
		v := *turn.FinishedAt
		copied.FinishedAt = &v
	}
	return copied
}

func (s *Server) handleSessionCreate(w http.ResponseWriter, r *http.Request, userKey string) {
	var in sessionCreateInput
	if !decodeJSON(w, r, &in) {
		return
	}
	title := "新会话"
	if in.Title != nil {
		trimmed := strings.TrimSpace(*in.Title)
		if trimmed == "" || !validBoundedText(trimmed, maxSessionTitleBytes) {
			writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
			return
		}
		title = trimmed
	}
	lock := s.lockFor(userKey)
	lock.Lock()
	defer lock.Unlock()
	sid, err := newRandomID("ses_")
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	now := nowTimestamp()
	session := Session{
		ID:           sid,
		Title:        title,
		Version:      1,
		CreatedAt:    now,
		UpdatedAt:    now,
		ActiveTurnID: "",
		Messages:     []Message{},
		Turns:        []Turn{},
	}
	if err := s.saveSession(userKey, &session); err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	if err := s.prependSessionOrder(userKey, sid); err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	writeJSON(w, http.StatusCreated, session)
}

// PATCH /v1/study/sessions/{sid} renames a session without changing its
// conversation or device ownership. Titles remain free-form bounded text.
func (s *Server) handleSessionRename(w http.ResponseWriter, r *http.Request, userKey, sid string) {
	var in sessionRenameInput
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.Title == nil || !validRequiredText(strings.TrimSpace(*in.Title), maxSessionTitleBytes) {
		writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
		return
	}
	if !isValidSessionID(sid) {
		writeError(w, http.StatusNotFound, codeNotFound, nil)
		return
	}
	lock := s.lockFor(userKey)
	lock.Lock()
	defer lock.Unlock()
	session, ok, err := s.readSession(userKey, sid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, codeNotFound, nil)
		return
	}
	session.Title = strings.TrimSpace(*in.Title)
	session.Version++
	session.UpdatedAt = nowTimestamp()
	if err := s.saveSession(userKey, &session); err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	writeJSON(w, http.StatusOK, session)
}

// DELETE /v1/study/sessions/{sid} permanently removes a terminal session and
// its slot in the user's manual order. Active turns must be stopped first.
func (s *Server) handleSessionDelete(w http.ResponseWriter, r *http.Request, userKey, sid string) {
	if !isValidSessionID(sid) {
		writeError(w, http.StatusNotFound, codeNotFound, nil)
		return
	}
	lock := s.lockFor(userKey)
	lock.Lock()
	defer lock.Unlock()
	session, ok, err := s.readSession(userKey, sid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, codeNotFound, nil)
		return
	}
	if session.ActiveTurnID != "" {
		writeError(w, http.StatusConflict, codeTurnStale, nil)
		return
	}
	path := filepath.Join(s.userDir(userKey), "sessions", sid+".json")
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	if order, err := s.readSessionOrder(userKey); err == nil {
		next := make([]string, 0, len(order))
		for _, existing := range order {
			if existing != sid {
				next = append(next, existing)
			}
		}
		if err := s.writeSessionOrder(userKey, next); err != nil {
			writeError(w, http.StatusInternalServerError, codeInternal, nil)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": sid, "deleted": true})
}

// PUT /v1/study/sessions/order replaces the user's manual session ordering.
// Clients must send every existing session exactly once, so a stale drag can
// never hide another device's session.
func (s *Server) handleSessionOrder(w http.ResponseWriter, r *http.Request, userKey string) {
	var in sessionOrderInput
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.IDs == nil || len(in.IDs) > maxSessionsPerUser {
		writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
		return
	}
	lock := s.lockFor(userKey)
	lock.Lock()
	defer lock.Unlock()
	summaries, err := s.listSessions(userKey)
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	if len(in.IDs) != len(summaries) {
		writeError(w, http.StatusConflict, codeRevisionConflict, nil)
		return
	}
	seen := make(map[string]struct{}, len(in.IDs))
	current := make(map[string]struct{}, len(summaries))
	for _, item := range summaries {
		current[item.ID] = struct{}{}
	}
	for _, sid := range in.IDs {
		if !isValidSessionID(sid) {
			writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
			return
		}
		if _, duplicate := seen[sid]; duplicate {
			writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
			return
		}
		if _, exists := current[sid]; !exists {
			writeError(w, http.StatusConflict, codeRevisionConflict, nil)
			return
		}
		seen[sid] = struct{}{}
	}
	if err := s.writeSessionOrder(userKey, in.IDs); err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	writeJSON(w, http.StatusOK, sessionOrderFile{IDs: in.IDs})
}

func (s *Server) handleSessionList(w http.ResponseWriter, r *http.Request, userKey string) {
	lock := s.lockFor(userKey)
	lock.Lock()
	defer lock.Unlock()
	sessions, err := s.listSessions(userKey)
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	if sessions == nil {
		sessions = []SessionSummary{}
	}
	writeJSON(w, http.StatusOK, sessionListResponse{Sessions: sessions})
}

func (s *Server) handleSessionGet(w http.ResponseWriter, r *http.Request, userKey, sid string) {
	if !isValidSessionID(sid) {
		writeError(w, http.StatusNotFound, codeNotFound, nil)
		return
	}
	lock := s.lockFor(userKey)
	lock.Lock()
	defer lock.Unlock()
	session, ok, err := s.readSession(userKey, sid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, codeNotFound, nil)
		return
	}
	writeJSON(w, http.StatusOK, session)
}

func (s *Server) handleTurnCreate(w http.ResponseWriter, r *http.Request, userKey, sid string) {
	var in turnCreateInput
	if !decodeJSON(w, r, &in) {
		return
	}
	if !validRequestOrDeviceID(in.RequestID) || !validRequestOrDeviceID(in.DeviceID) ||
		!validRequiredText(in.Text, maxTurnTextBytes) {
		writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
		return
	}
	if !isValidSessionID(sid) {
		writeError(w, http.StatusNotFound, codeNotFound, nil)
		return
	}
	lock := s.lockFor(userKey)
	lock.Lock()
	defer lock.Unlock()
	session, ok, err := s.readSession(userKey, sid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, codeNotFound, nil)
		return
	}
	if idx := findTurnByRequestID(&session, in.RequestID); idx >= 0 {
		existing := &session.Turns[idx]
		if existing.OriginDeviceID == in.DeviceID && turnUserText(&session, existing) == in.Text {
			writeJSON(w, http.StatusAccepted, turnAcceptedResponse{
				Turn: copyTurn(*existing), Replayed: true, Version: session.Version,
			})
			return
		}
		writeError(w, http.StatusConflict, codeRequestReused, nil)
		return
	}
	tid, err := newRandomID("turn_")
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	now := nowTimestamp()
	message, err := appendUserMessage(&session, tid, in.Text, now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	turn := Turn{
		ID:                 tid,
		RequestID:          in.RequestID,
		OriginDeviceID:     in.DeviceID,
		State:              "queued",
		Generation:         0,
		UserMessageID:      message.ID,
		AssistantMessageID: "",
		CreatedAt:          now,
		StartedAt:          nil,
		FinishedAt:         nil,
	}
	if activeTurnIndex(&session) < 0 {
		turn.State = "ready"
		turn.Generation = nextGeneration(&session)
		session.ActiveTurnID = tid
	}
	session.Turns = append(session.Turns, turn)
	if len(session.Messages) == 1 && (session.Title == "新会话" || session.Title == "新的学习会话" || strings.TrimSpace(session.Title) == "") {
		session.Title = sessionTitleFromText(in.Text)
	}
	session.Version++
	session.UpdatedAt = now
	if err := s.saveSession(userKey, &session); err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	writeJSON(w, http.StatusAccepted, turnAcceptedResponse{
		Turn: copyTurn(turn), Replayed: false, Version: session.Version,
	})
}

// POST /v1/study/sessions/{sid}/turns/{tid}/rewrite replaces the latest
// terminal turn with a fresh ready turn. Text is optional: omitted means
// regenerate the assistant answer for the same request; provided text edits
// the user's request before resending. Earlier turns are immutable and the
// replacement is persisted for every synced device under a new requestId.
func (s *Server) handleTurnRewrite(w http.ResponseWriter, r *http.Request, userKey, sid, tid string) {
	var in turnRewriteInput
	if !decodeJSON(w, r, &in) {
		return
	}
	if !validRequestOrDeviceID(in.RequestID) || !validRequestOrDeviceID(in.DeviceID) ||
		(in.Text != nil && !validRequiredText(*in.Text, maxTurnTextBytes)) {
		writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
		return
	}
	if !isValidSessionID(sid) || !isValidTurnID(tid) {
		writeError(w, http.StatusNotFound, codeNotFound, nil)
		return
	}
	lock := s.lockFor(userKey)
	lock.Lock()
	defer lock.Unlock()
	session, ok, err := s.readSession(userKey, sid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, codeNotFound, nil)
		return
	}
	idx := findTurnIndex(&session, tid)
	if idx < 0 {
		writeError(w, http.StatusNotFound, codeNotFound, nil)
		return
	}
	previous := &session.Turns[idx]
	newText := turnUserText(&session, previous)
	if in.Text != nil {
		newText = *in.Text
	}
	if replayIdx := findTurnByRequestID(&session, in.RequestID); replayIdx >= 0 {
		existing := &session.Turns[replayIdx]
		if existing.OriginDeviceID == in.DeviceID && turnUserText(&session, existing) == newText {
			writeJSON(w, http.StatusAccepted, turnAcceptedResponse{Turn: copyTurn(*existing), Replayed: true, Version: session.Version})
			return
		}
		writeError(w, http.StatusConflict, codeRequestReused, nil)
		return
	}
	if idx != len(session.Turns)-1 || session.ActiveTurnID != "" ||
		(previous.State != "completed" && previous.State != "failed" && previous.State != "stopped") {
		writeError(w, http.StatusConflict, codeTurnStale, nil)
		return
	}
	newTID, err := newRandomID("turn_")
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	now := nowTimestamp()
	messages := make([]Message, 0, len(session.Messages))
	for _, message := range session.Messages {
		if message.TurnID != tid {
			messages = append(messages, message)
		}
	}
	session.Messages = messages
	session.Turns = append(session.Turns[:idx], session.Turns[idx+1:]...)
	userMessage, err := appendUserMessage(&session, newTID, newText, now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	next := Turn{
		ID:                 newTID,
		RequestID:          in.RequestID,
		OriginDeviceID:     in.DeviceID,
		State:              "ready",
		Generation:         nextGeneration(&session),
		UserMessageID:      userMessage.ID,
		AssistantMessageID: "",
		CreatedAt:          now,
		StartedAt:          nil,
		FinishedAt:         nil,
	}
	session.Turns = append(session.Turns, next)
	session.ActiveTurnID = newTID
	if len(session.Turns) == 1 {
		session.Title = sessionTitleFromText(newText)
	}
	session.Version++
	session.UpdatedAt = now
	if err := s.saveSession(userKey, &session); err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	writeJSON(w, http.StatusAccepted, turnAcceptedResponse{Turn: copyTurn(next), Replayed: false, Version: session.Version})
}

func (s *Server) handleTurnStart(w http.ResponseWriter, r *http.Request, userKey, sid, tid string) {
	var in turnStartInput
	if !decodeJSON(w, r, &in) {
		return
	}
	if !validRequestOrDeviceID(in.DeviceID) || in.Generation == nil || *in.Generation <= 0 {
		writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
		return
	}
	if !isValidSessionID(sid) || !isValidTurnID(tid) {
		writeError(w, http.StatusNotFound, codeNotFound, nil)
		return
	}
	lock := s.lockFor(userKey)
	lock.Lock()
	defer lock.Unlock()
	session, ok, err := s.readSession(userKey, sid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, codeNotFound, nil)
		return
	}
	idx := findTurnIndex(&session, tid)
	if idx < 0 {
		writeError(w, http.StatusNotFound, codeNotFound, nil)
		return
	}
	turn := &session.Turns[idx]
	if turn.OriginDeviceID != in.DeviceID {
		writeError(w, http.StatusForbidden, codeTurnOwner, nil)
		return
	}
	if session.ActiveTurnID != tid || turn.Generation != *in.Generation {
		writeError(w, http.StatusConflict, codeTurnStale, nil)
		return
	}
	switch turn.State {
	case "running":
		// Retrying start for the same active generation is idempotent and must
		// not bump the session version.
		writeJSON(w, http.StatusOK, turnResponse{Turn: copyTurn(*turn), Version: session.Version})
		return
	case "ready":
		startedAt := nowTimestamp()
		turn.State = "running"
		turn.StartedAt = &startedAt
		session.Version++
		session.UpdatedAt = startedAt
		if err := s.saveSession(userKey, &session); err != nil {
			writeError(w, http.StatusInternalServerError, codeInternal, nil)
			return
		}
		writeJSON(w, http.StatusOK, turnResponse{Turn: copyTurn(*turn), Version: session.Version})
		return
	default:
		writeError(w, http.StatusConflict, codeTurnStale, nil)
		return
	}
}

func (s *Server) handleTurnFinish(w http.ResponseWriter, r *http.Request, userKey, sid, tid string) {
	var in turnFinishInput
	if !decodeJSON(w, r, &in) {
		return
	}
	if !validRequestOrDeviceID(in.DeviceID) || in.Generation == nil || *in.Generation <= 0 {
		writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
		return
	}
	switch in.State {
	case "completed":
		if in.Text == nil || !validRequiredText(*in.Text, maxTurnTextBytes) {
			writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
			return
		}
	case "failed", "stopped":
		if in.Text != nil && !validBoundedText(*in.Text, maxTurnTextBytes) {
			writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
			return
		}
	default:
		writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
		return
	}
	sources, ok := validateSources(in.Sources)
	if !ok {
		writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
		return
	}
	attachmentIDs, ok := validateAttachmentIDs(in.Attachments)
	if !ok {
		writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
		return
	}
	if !isValidSessionID(sid) || !isValidTurnID(tid) {
		writeError(w, http.StatusNotFound, codeNotFound, nil)
		return
	}
	lock := s.lockFor(userKey)
	lock.Lock()
	defer lock.Unlock()
	session, ok, err := s.readSession(userKey, sid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, codeNotFound, nil)
		return
	}
	idx := findTurnIndex(&session, tid)
	if idx < 0 {
		writeError(w, http.StatusNotFound, codeNotFound, nil)
		return
	}
	turn := &session.Turns[idx]
	if turn.OriginDeviceID != in.DeviceID {
		writeError(w, http.StatusForbidden, codeTurnOwner, nil)
		return
	}
	if session.ActiveTurnID != tid || turn.State != "running" || turn.Generation != *in.Generation {
		// A superseded or ended turn can never write an assistant message,
		// even if the old device delivers its finish late.
		writeError(w, http.StatusConflict, codeTurnStale, nil)
		return
	}
	finishTime := nowTimestamp()
	if in.State == "completed" {
		metas := make([]ArtifactMetadata, 0, len(attachmentIDs))
		for _, artifactID := range attachmentIDs {
			meta, found, err := s.readArtifactMeta(userKey, artifactID)
			if err != nil {
				writeError(w, http.StatusInternalServerError, codeInternal, nil)
				return
			}
			if !found {
				writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
				return
			}
			if _, err := os.Stat(s.artifactBinPath(userKey, artifactID)); err != nil {
				if errors.Is(err, os.ErrNotExist) {
					writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
					return
				}
				writeError(w, http.StatusInternalServerError, codeInternal, nil)
				return
			}
			metas = append(metas, meta)
		}
		msgID, err := newRandomID("msg_")
		if err != nil {
			writeError(w, http.StatusInternalServerError, codeInternal, nil)
			return
		}
		assistantMsg := Message{
			ID:          msgID,
			Seq:         int64(len(session.Messages) + 1),
			Role:        "assistant",
			Text:        *in.Text,
			TurnID:      tid,
			CreatedAt:   finishTime,
			Sources:     sources,
			Attachments: metas,
		}
		session.Messages = append(session.Messages, assistantMsg)
		turn.State = "completed"
		turn.AssistantMessageID = msgID
		turn.FinishedAt = &finishTime
	} else {
		turn.State = in.State
		turn.FinishedAt = &finishTime
	}
	activateNextQueued(&session)
	session.Version++
	session.UpdatedAt = finishTime
	if err := s.saveSession(userKey, &session); err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	writeJSON(w, http.StatusOK, turnResponse{Turn: copyTurn(*turn), Version: session.Version})
}

func (s *Server) handleTurnStop(w http.ResponseWriter, r *http.Request, userKey, sid, tid string) {
	var in turnStopInput
	if !decodeJSON(w, r, &in) {
		return
	}
	if !validRequestOrDeviceID(in.DeviceID) || in.Generation == nil || *in.Generation <= 0 {
		writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
		return
	}
	if !isValidSessionID(sid) || !isValidTurnID(tid) {
		writeError(w, http.StatusNotFound, codeNotFound, nil)
		return
	}
	lock := s.lockFor(userKey)
	lock.Lock()
	defer lock.Unlock()
	session, ok, err := s.readSession(userKey, sid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, codeNotFound, nil)
		return
	}
	idx := findTurnIndex(&session, tid)
	if idx < 0 {
		writeError(w, http.StatusNotFound, codeNotFound, nil)
		return
	}
	turn := &session.Turns[idx]
	if session.ActiveTurnID != tid || turn.Generation != *in.Generation ||
		(turn.State != "ready" && turn.State != "running") {
		// Any device of the user may stop only the current generation; stale
		// generation requests cannot affect the newer active turn.
		writeError(w, http.StatusConflict, codeTurnStale, nil)
		return
	}
	stopTime := nowTimestamp()
	turn.State = "stopped"
	turn.FinishedAt = &stopTime
	activateNextQueued(&session)
	session.Version++
	session.UpdatedAt = stopTime
	if err := s.saveSession(userKey, &session); err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	writeJSON(w, http.StatusOK, turnResponse{Turn: copyTurn(*turn), Version: session.Version})
}

func (s *Server) handleTakeover(w http.ResponseWriter, r *http.Request, userKey, sid string) {
	var in takeoverInput
	if !decodeJSON(w, r, &in) {
		return
	}
	if !validRequestOrDeviceID(in.RequestID) || !validRequestOrDeviceID(in.DeviceID) ||
		!validRequiredText(in.Text, maxTurnTextBytes) {
		writeError(w, http.StatusBadRequest, codeInvalidInput, nil)
		return
	}
	if !isValidSessionID(sid) {
		writeError(w, http.StatusNotFound, codeNotFound, nil)
		return
	}
	lock := s.lockFor(userKey)
	lock.Lock()
	defer lock.Unlock()
	session, ok, err := s.readSession(userKey, sid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, codeNotFound, nil)
		return
	}
	if idx := findTurnByRequestID(&session, in.RequestID); idx >= 0 {
		existing := &session.Turns[idx]
		if existing.OriginDeviceID == in.DeviceID && turnUserText(&session, existing) == in.Text {
			writeJSON(w, http.StatusAccepted, turnAcceptedResponse{
				Turn: copyTurn(*existing), Replayed: true, Version: session.Version,
			})
			return
		}
		writeError(w, http.StatusConflict, codeRequestReused, nil)
		return
	}
	activeIdx := activeTurnIndex(&session)
	if activeIdx < 0 {
		writeError(w, http.StatusConflict, codeNoActiveTurn, nil)
		return
	}
	now := nowTimestamp()
	old := &session.Turns[activeIdx]
	old.State = "superseded"
	old.FinishedAt = &now
	tid, err := newRandomID("turn_")
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	message, err := appendUserMessage(&session, tid, in.Text, now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	// Compute the generation after marking the old turn so the takeover turn
	// is strictly newer than the superseded generation.
	turn := Turn{
		ID:                 tid,
		RequestID:          in.RequestID,
		OriginDeviceID:     in.DeviceID,
		State:              "ready",
		Generation:         nextGeneration(&session),
		UserMessageID:      message.ID,
		AssistantMessageID: "",
		CreatedAt:          now,
		StartedAt:          nil,
		FinishedAt:         nil,
	}
	session.Turns = append(session.Turns, turn)
	session.ActiveTurnID = tid
	session.Version++
	session.UpdatedAt = now
	if err := s.saveSession(userKey, &session); err != nil {
		writeError(w, http.StatusInternalServerError, codeInternal, nil)
		return
	}
	writeJSON(w, http.StatusAccepted, turnAcceptedResponse{
		Turn: copyTurn(turn), Replayed: false, Version: session.Version,
	})
}
