package assistant

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

const MaxTurnTextRunes = 2000

type requestRecord struct {
	RequestID       string
	InputDigest     string
	Generation      int64
	AcceptedVersion int64
	State           string
}

func inputDigest(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func stableSourceID(prefix, requestID string, generation int64, suffix string) string {
	sum := sha256.Sum256([]byte(requestID))
	base := prefix + ":" + hex.EncodeToString(sum[:8]) + ":" + fmt.Sprintf("%d", generation)
	if suffix != "" {
		base += ":" + suffix
	}
	return base
}

func validateTurnText(raw string) (string, error) {
	text := strings.TrimSpace(raw)
	if text == "" || !utf8.ValidString(text) || hasControlCharactersExceptNewline(text) || runeCount(text) > MaxTurnTextRunes {
		return "", fmt.Errorf("%w: turn text must be 1..%d characters", ErrInvalidInput, MaxTurnTextRunes)
	}
	return text, nil
}

func hasControlCharactersExceptNewline(value string) bool {
	for _, r := range value {
		if r == '\n' || r == '\r' || r == '\t' {
			continue
		}
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func titleFromQuestion(text string) string {
	normalized := strings.Join(strings.Fields(text), " ")
	runes := []rune(normalized)
	if len(runes) <= 40 {
		return string(runes)
	}
	return string(runes[:40]) + "…"
}

func (s *Store) findRequestLocked(ownerID int64, conversationID, requestID string) (requestRecord, bool, error) {
	rows, err := s.conn.Query(`SELECT request_id, input_digest, generation, accepted_version, state
		FROM ptmj_assistant_request
		WHERE conversation_id = ? AND request_id = ? AND user_id = ?`,
		conversationID, requestID, ownerID)
	if err != nil {
		return requestRecord{}, false, fmt.Errorf("read assistant request: %w", err)
	}
	if len(rows) == 0 {
		return requestRecord{}, false, nil
	}
	row := rows[0]
	return requestRecord{
		RequestID:       scanString(row, "request_id"),
		InputDigest:     scanString(row, "input_digest"),
		Generation:      scanInt64(row, "generation"),
		AcceptedVersion: scanInt64(row, "accepted_version"),
		State:           scanString(row, "state"),
	}, true, nil
}

func (s *Store) cleanupRequestLocked(ownerID int64, conversationID, requestID string, generation int64) {
	_, _ = s.conn.Exec(`DELETE FROM ptmj_assistant_request
		WHERE conversation_id = ? AND request_id = ? AND user_id = ? AND generation = ?`,
		conversationID, requestID, ownerID, generation)
}

func (s *Store) updateRequestStateLocked(ownerID int64, conversationID, requestID string, generation int64, expectedState, newState string) (int64, error) {
	result, err := s.conn.Exec(`UPDATE ptmj_assistant_request
		SET state = ?, updated_at = CURRENT_TIMESTAMP
		WHERE conversation_id = ? AND request_id = ? AND user_id = ?
			AND generation = ? AND state = ?`,
		newState, conversationID, requestID, ownerID, generation, expectedState)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func eventFromPayload(seq int64, kind, sourceEventID, payloadJSON, createdAt string) (PublicEvent, error) {
	payload := map[string]any{}
	if err := json.Unmarshal([]byte(payloadJSON), &payload); err != nil {
		return PublicEvent{}, err
	}
	return PublicEvent{
		Seq:           seq,
		Kind:          kind,
		Payload:       payload,
		SourceEventID: sourceEventID,
		CreatedAt:     createdAt,
	}, nil
}

// BeginTurn atomically checks owner/baseVersion/no active writer, registers
// the requestId+input digest, and allocates an increasing generation. A
// same-requestId replay with identical input never acquires a new lease.
func (s *Store) BeginTurn(ownerID int64, conversationID string, request TurnRequest) (TurnAccepted, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return runStoreTransaction(s, func(bound *Store) (TurnAccepted, error) {
		return bound.beginTurnLocked(ownerID, conversationID, request)
	})
}

func (s *Store) beginTurnLocked(ownerID int64, conversationID string, request TurnRequest) (TurnAccepted, error) {
	if ownerID <= 0 {
		return TurnAccepted{}, fmt.Errorf("%w: owner is required", ErrInvalidInput)
	}
	if err := validateOpaqueID(request.RequestID, MaxRequestIDBytes, "request id"); err != nil {
		return TurnAccepted{}, err
	}
	text, err := validateTurnText(request.Text)
	if err != nil {
		return TurnAccepted{}, err
	}
	digest := inputDigest(text)

	conv, err := s.loadConversationForUpdate(ownerID, conversationID)
	if err != nil {
		return TurnAccepted{}, err
	}
	existing, found, err := s.findRequestLocked(ownerID, conversationID, request.RequestID)
	if err != nil {
		return TurnAccepted{}, err
	}
	if found {
		if existing.InputDigest != digest {
			return TurnAccepted{}, ErrRequestReused
		}
		return TurnAccepted{
			RequestID:  request.RequestID,
			Generation: existing.Generation,
			Version:    existing.AcceptedVersion,
			State:      TurnStateAccepted,
			Replayed:   true,
		}, nil
	}
	if conv.State == ConversationStateArchived {
		return TurnAccepted{}, ErrArchived
	}
	if conv.State == ConversationStateRunning || conv.ActiveRequestID != "" || conv.ActiveGeneration != 0 {
		return TurnAccepted{}, ErrBusy
	}
	if request.BaseVersion != conv.Version {
		return TurnAccepted{}, ErrStale
	}

	newGeneration := conv.Generation + 1
	newVersion := conv.Version + 1
	firstSeq := conv.LastSeq + 1
	secondSeq := conv.LastSeq + 2
	newTitle := conv.Title
	if conv.LastSeq == 0 && (newTitle == "" || newTitle == DefaultConversationTitle) {
		newTitle = titleFromQuestion(text)
		if _, titleErr := validateTitle(newTitle); titleErr != nil {
			return TurnAccepted{}, titleErr
		}
	}
	if err := validateOpaqueID(conv.ID, 64, "conversation id"); err != nil {
		return TurnAccepted{}, err
	}

	messagePayloadJSON, err := ProjectPublicEvent(EventKindMessage, map[string]any{
		"role": "user",
		"text": text,
	})
	if err != nil {
		return TurnAccepted{}, err
	}
	turnPayloadJSON, err := ProjectPublicEvent(EventKindTurn, map[string]any{
		"requestId":  request.RequestID,
		"generation": newGeneration,
		"state":      TurnStateAccepted,
	})
	if err != nil {
		return TurnAccepted{}, err
	}
	messageSourceID := stableSourceID("message", request.RequestID, newGeneration, "")
	acceptedSourceID := stableSourceID("turn", request.RequestID, newGeneration, TurnStateAccepted)

	if _, err := s.conn.Exec(`INSERT INTO ptmj_assistant_request
		(conversation_id, request_id, user_id, input_digest, generation, accepted_version, state, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, 'accepted', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`,
		conversationID, request.RequestID, ownerID, digest, newGeneration, newVersion); err != nil {
		if isDuplicateError(err) {
			existing, found, readErr := s.findRequestLocked(ownerID, conversationID, request.RequestID)
			if readErr != nil {
				return TurnAccepted{}, readErr
			}
			if found && existing.InputDigest == digest {
				return TurnAccepted{
					RequestID:  request.RequestID,
					Generation: existing.Generation,
					Version:    existing.AcceptedVersion,
					State:      TurnStateAccepted,
					Replayed:   true,
				}, nil
			}
			return TurnAccepted{}, ErrRequestReused
		}
		return TurnAccepted{}, fmt.Errorf("register assistant request: %w", err)
	}
	insertedSeqs := make([]int64, 0, 2)
	cleanupAll := func() {
		for _, seq := range insertedSeqs {
			s.deleteEventLocked(conversationID, seq)
		}
		s.cleanupRequestLocked(ownerID, conversationID, request.RequestID, newGeneration)
	}
	if _, err := s.conn.Exec(`INSERT INTO ptmj_assistant_event
		(conversation_id, seq, source_event_id, kind, payload, generation, created_at)
		VALUES (?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)`,
		conversationID, firstSeq, messageSourceID, EventKindMessage, messagePayloadJSON, newGeneration); err != nil {
		cleanupAll()
		return TurnAccepted{}, fmt.Errorf("insert turn message event: %w", err)
	}
	insertedSeqs = append(insertedSeqs, firstSeq)
	if _, err := s.conn.Exec(`INSERT INTO ptmj_assistant_event
		(conversation_id, seq, source_event_id, kind, payload, generation, created_at)
		VALUES (?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)`,
		conversationID, secondSeq, acceptedSourceID, EventKindTurn, turnPayloadJSON, newGeneration); err != nil {
		cleanupAll()
		return TurnAccepted{}, fmt.Errorf("insert turn accepted event: %w", err)
	}
	insertedSeqs = append(insertedSeqs, secondSeq)

	result, updateErr := s.conn.Exec(`UPDATE ptmj_assistant_conversation
		SET state = 'running', version = ?, generation = ?, last_seq = ?,
			active_request_id = ?, active_generation = ?, title = ?, updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND user_id = ? AND state = 'idle'
			AND version = ? AND active_request_id IS NULL AND active_generation IS NULL`,
		newVersion, newGeneration, secondSeq, request.RequestID, newGeneration, newTitle,
		conversationID, ownerID, conv.Version)
	if updateErr != nil {
		cleanupAll()
		return TurnAccepted{}, fmt.Errorf("acquire assistant write lease: %w", updateErr)
	}
	affected, affectedErr := result.RowsAffected()
	if affectedErr != nil {
		cleanupAll()
		return TurnAccepted{}, fmt.Errorf("assistant lease rows affected: %w", affectedErr)
	}
	if affected == 0 {
		cleanupAll()
		return TurnAccepted{}, ErrStale
	}

	now := s.nowString()
	messageEvent, err := eventFromPayload(firstSeq, EventKindMessage, messageSourceID, messagePayloadJSON, now)
	if err != nil {
		// State is already committed; only a malformed projection could reach
		// this point, and ProjectPublicEvent already guaranteed valid JSON.
		return TurnAccepted{}, err
	}
	acceptedEvent, err := eventFromPayload(secondSeq, EventKindTurn, acceptedSourceID, turnPayloadJSON, now)
	if err != nil {
		return TurnAccepted{}, err
	}
	return TurnAccepted{
		RequestID:  request.RequestID,
		Generation: newGeneration,
		Version:    newVersion,
		State:      TurnStateAccepted,
		Replayed:   false,
		Events:     []PublicEvent{messageEvent, acceptedEvent},
	}, nil
}

func (s *Store) finishOrStop(ownerID int64, conversationID, requestID string, generation int64, outcome string) (PublicEvent, error) {
	return runStoreTransaction(s, func(bound *Store) (PublicEvent, error) {
		return bound.finishOrStopLocked(ownerID, conversationID, requestID, generation, outcome)
	})
}

func (s *Store) finishOrStopLocked(ownerID int64, conversationID, requestID string, generation int64, outcome string) (PublicEvent, error) {
	if ownerID <= 0 {
		return PublicEvent{}, fmt.Errorf("%w: owner is required", ErrInvalidInput)
	}
	if err := validateOpaqueID(requestID, MaxRequestIDBytes, "request id"); err != nil {
		return PublicEvent{}, err
	}
	if generation <= 0 {
		return PublicEvent{}, fmt.Errorf("%w: generation is required", ErrInvalidInput)
	}
	conv, err := s.loadConversationForUpdate(ownerID, conversationID)
	if err != nil {
		return PublicEvent{}, err
	}
	if conv.State == ConversationStateArchived {
		return PublicEvent{}, ErrArchived
	}
	if conv.State != ConversationStateRunning || conv.ActiveRequestID == "" {
		return PublicEvent{}, ErrNoActiveTurn
	}
	if conv.ActiveRequestID != requestID || conv.ActiveGeneration != generation || conv.Generation != generation {
		return PublicEvent{}, ErrStale
	}
	request, found, err := s.findRequestLocked(ownerID, conversationID, requestID)
	if err != nil {
		return PublicEvent{}, err
	}
	if !found || request.Generation != generation || request.State != TurnStateAccepted {
		return PublicEvent{}, ErrStale
	}

	newVersion := conv.Version + 1
	newSeq := conv.LastSeq + 1
	payloadJSON, err := ProjectPublicEvent(EventKindTurn, map[string]any{
		"requestId":  requestID,
		"generation": generation,
		"state":      outcome,
	})
	if err != nil {
		return PublicEvent{}, err
	}
	sourceID := stableSourceID("turn", requestID, generation, outcome)
	if _, err := s.conn.Exec(`INSERT INTO ptmj_assistant_event
		(conversation_id, seq, source_event_id, kind, payload, generation, created_at)
		VALUES (?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)`,
		conversationID, newSeq, sourceID, EventKindTurn, payloadJSON, generation); err != nil {
		return PublicEvent{}, fmt.Errorf("insert assistant turn outcome event: %w", err)
	}
	affected, err := s.updateRequestStateLocked(ownerID, conversationID, requestID, generation, TurnStateAccepted, outcome)
	if err != nil {
		s.deleteEventLocked(conversationID, newSeq)
		return PublicEvent{}, fmt.Errorf("update assistant request state: %w", err)
	}
	if affected == 0 {
		s.deleteEventLocked(conversationID, newSeq)
		return PublicEvent{}, ErrStale
	}
	result, updateErr := s.conn.Exec(`UPDATE ptmj_assistant_conversation
		SET state = 'idle', version = ?, last_seq = ?,
			active_request_id = NULL, active_generation = NULL, updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND user_id = ? AND state = 'running'
			AND active_request_id = ? AND active_generation = ? AND last_seq = ?`,
		newVersion, newSeq, conversationID, ownerID, requestID, generation, conv.LastSeq)
	if updateErr != nil {
		s.deleteEventLocked(conversationID, newSeq)
		_, _ = s.updateRequestStateLocked(ownerID, conversationID, requestID, generation, outcome, TurnStateAccepted)
		return PublicEvent{}, fmt.Errorf("release assistant write lease: %w", updateErr)
	}
	affected, err = result.RowsAffected()
	if err != nil {
		s.deleteEventLocked(conversationID, newSeq)
		_, _ = s.updateRequestStateLocked(ownerID, conversationID, requestID, generation, outcome, TurnStateAccepted)
		return PublicEvent{}, fmt.Errorf("assistant release rows affected: %w", err)
	}
	if affected == 0 {
		s.deleteEventLocked(conversationID, newSeq)
		_, _ = s.updateRequestStateLocked(ownerID, conversationID, requestID, generation, outcome, TurnStateAccepted)
		return PublicEvent{}, ErrStale
	}
	event, err := eventFromPayload(newSeq, EventKindTurn, sourceID, payloadJSON, s.nowString())
	if err != nil {
		return PublicEvent{}, err
	}
	return event, nil
}

// FinishTurn validates the matching requestId+generation and releases the
// writer lease, recording completed/failed as one public turn event.
func (s *Store) FinishTurn(ownerID int64, conversationID, requestID string, generation int64, outcome string) (PublicEvent, error) {
	if outcome != TurnStateCompleted && outcome != TurnStateFailed {
		return PublicEvent{}, fmt.Errorf("%w: turn outcome must be completed or failed", ErrInvalidInput)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.finishOrStop(ownerID, conversationID, requestID, generation, outcome)
}

// Stop only stops the matching current requestId+generation. A later
// generation keeps its lease even if an old stop request is replayed.
func (s *Store) Stop(ownerID int64, conversationID, requestID string, generation int64) (PublicEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.finishOrStop(ownerID, conversationID, requestID, generation, TurnStateStopped)
}
