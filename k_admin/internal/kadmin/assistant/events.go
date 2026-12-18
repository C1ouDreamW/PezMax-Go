package assistant

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"unicode/utf8"
)

const (
	DefaultEventLimit = 50
	MaxEventLimit     = 100
	MaxMessageRunes   = 20000
	MaxLabelRunes     = 120
)

var (
	allowedProgressCodes  = map[string]struct{}{"searching": {}, "reading": {}, "summarizing": {}}
	allowedProgressStates = map[string]struct{}{"running": {}, "done": {}, "failed": {}}
	allowedMessageRoles   = map[string]struct{}{"user": {}, "assistant": {}}
	allowedTurnStates     = map[string]struct{}{"accepted": {}, "completed": {}, "failed": {}, "stopped": {}}
)

func hasExactKeys(payload map[string]any, expected ...string) bool {
	if len(payload) != len(expected) {
		return false
	}
	for _, key := range expected {
		if _, ok := payload[key]; !ok {
			return false
		}
	}
	return true
}

// ProjectPublicEvent applies the strict per-kind whitelist. Extra fields,
// including reasoning/thinking/raw tool arguments, are rejected rather than
// copied into storage.
func ProjectPublicEvent(kind string, payload map[string]any) (string, error) {
	switch kind {
	case EventKindMessage:
		if !hasExactKeys(payload, "role", "text") {
			return "", fmt.Errorf("%w: message payload keys are not whitelisted", ErrInvalidEvent)
		}
		role, ok := payloadValueString(payload["role"])
		if !ok {
			return "", fmt.Errorf("%w: message role must be a string", ErrInvalidEvent)
		}
		if _, allowed := allowedMessageRoles[role]; !allowed {
			return "", fmt.Errorf("%w: message role is not whitelisted", ErrInvalidEvent)
		}
		text, ok := payloadValueString(payload["text"])
		if !ok || strings.TrimSpace(text) == "" || !utf8.ValidString(text) || runeCount(text) > MaxMessageRunes {
			return "", fmt.Errorf("%w: message text is invalid", ErrInvalidEvent)
		}
		return encodeJSON(map[string]any{"role": role, "text": text})
	case EventKindProgress:
		if !hasExactKeys(payload, "code", "label", "state") {
			return "", fmt.Errorf("%w: progress payload keys are not whitelisted", ErrInvalidEvent)
		}
		code, ok := payloadValueString(payload["code"])
		if !ok {
			return "", fmt.Errorf("%w: progress code must be a string", ErrInvalidEvent)
		}
		if _, allowed := allowedProgressCodes[code]; !allowed {
			return "", fmt.Errorf("%w: progress code is not whitelisted", ErrInvalidEvent)
		}
		label, ok := payloadValueString(payload["label"])
		if !ok || !utf8.ValidString(label) || hasControlCharacters(label) || runeCount(label) > MaxLabelRunes {
			return "", fmt.Errorf("%w: progress label is invalid", ErrInvalidEvent)
		}
		state, ok := payloadValueString(payload["state"])
		if !ok {
			return "", fmt.Errorf("%w: progress state must be a string", ErrInvalidEvent)
		}
		if _, allowed := allowedProgressStates[state]; !allowed {
			return "", fmt.Errorf("%w: progress state is not whitelisted", ErrInvalidEvent)
		}
		return encodeJSON(map[string]any{"code": code, "label": label, "state": state})
	case EventKindTurn:
		if !hasExactKeys(payload, "requestId", "generation", "state") {
			return "", fmt.Errorf("%w: turn payload keys are not whitelisted", ErrInvalidEvent)
		}
		requestID, ok := payloadValueString(payload["requestId"])
		if !ok || requestID == "" || len(requestID) > MaxRequestIDBytes || hasControlCharacters(requestID) {
			return "", fmt.Errorf("%w: turn requestId is invalid", ErrInvalidEvent)
		}
		generation, ok := payloadValueInt64(payload["generation"])
		if !ok || generation <= 0 {
			return "", fmt.Errorf("%w: turn generation is invalid", ErrInvalidEvent)
		}
		state, ok := payloadValueString(payload["state"])
		if !ok {
			return "", fmt.Errorf("%w: turn state must be a string", ErrInvalidEvent)
		}
		if _, allowed := allowedTurnStates[state]; !allowed {
			return "", fmt.Errorf("%w: turn state is not whitelisted", ErrInvalidEvent)
		}
		return encodeJSON(map[string]any{"requestId": requestID, "generation": generation, "state": state})
	default:
		return "", fmt.Errorf("%w: event kind is not whitelisted", ErrInvalidEvent)
	}
}

func payloadValueString(value any) (string, bool) {
	typed, ok := value.(string)
	return typed, ok
}

func payloadValueInt64(value any) (int64, bool) {
	switch typed := value.(type) {
	case int:
		return int64(typed), true
	case int8:
		return int64(typed), true
	case int16:
		return int64(typed), true
	case int32:
		return int64(typed), true
	case int64:
		return typed, true
	case uint:
		if uint64(typed) > (1<<63 - 1) {
			return 0, false
		}
		return int64(typed), true
	case uint64:
		if typed > (1<<63 - 1) {
			return 0, false
		}
		return int64(typed), true
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) || typed != math.Trunc(typed) || typed < 1 || typed > 1<<62 {
			return 0, false
		}
		return int64(typed), true
	case json.Number:
		parsed, err := typed.Int64()
		return parsed, err == nil
	default:
		return 0, false
	}
}

func isDuplicateError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "duplicate") || strings.Contains(message, "unique constraint") || strings.Contains(message, "unique violation")
}

func (s *Store) findEventLocked(conversationID, sourceEventID string) (PublicEvent, bool, error) {
	rows, err := s.conn.Query(`SELECT seq, kind, payload, source_event_id, created_at
		FROM ptmj_assistant_event
		WHERE conversation_id = ? AND source_event_id = ?`,
		conversationID, sourceEventID)
	if err != nil {
		return PublicEvent{}, false, fmt.Errorf("read assistant event by source: %w", err)
	}
	if len(rows) == 0 {
		return PublicEvent{}, false, nil
	}
	event, err := scanPublicEvent(rows[0])
	if err != nil {
		return PublicEvent{}, false, err
	}
	return event, true, nil
}

func scanPublicEvent(row map[string]any) (PublicEvent, error) {
	payloadJSON := scanString(row, "payload")
	payload := map[string]any{}
	if payloadJSON != "" {
		if err := json.Unmarshal([]byte(payloadJSON), &payload); err != nil {
			return PublicEvent{}, fmt.Errorf("decode assistant event payload: %w", err)
		}
	}
	return PublicEvent{
		Seq:           scanInt64(row, "seq"),
		Kind:          scanString(row, "kind"),
		Payload:       payload,
		SourceEventID: scanString(row, "source_event_id"),
		CreatedAt:     scanString(row, "created_at"),
	}, nil
}

func (s *Store) deleteEventLocked(conversationID string, seq int64) {
	_, _ = s.conn.Exec(`DELETE FROM ptmj_assistant_event WHERE conversation_id = ? AND seq = ?`,
		conversationID, seq)
}

// Publish appends one whitelisted public event for the current generation.
// Duplicate (conversation, sourceEventId) pairs are idempotent and do not bump
// sequence, version, or generation.
func (s *Store) Publish(ownerID int64, conversationID, requestID string, generation int64, input EventInput) (PublicEvent, bool, error) {
	if ownerID <= 0 {
		return PublicEvent{}, false, fmt.Errorf("%w: owner is required", ErrInvalidInput)
	}
	if err := validateOpaqueID(requestID, MaxRequestIDBytes, "request id"); err != nil {
		return PublicEvent{}, false, err
	}
	if generation <= 0 {
		return PublicEvent{}, false, fmt.Errorf("%w: generation is required", ErrInvalidInput)
	}
	if err := validateOpaqueID(input.SourceEventID, MaxSourceIDBytes, "source event id"); err != nil {
		return PublicEvent{}, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return runStoreTransaction2(s, func(bound *Store) (PublicEvent, bool, error) {
		return bound.publishLocked(ownerID, conversationID, requestID, generation, input)
	})
}

func (s *Store) publishLocked(ownerID int64, conversationID, requestID string, generation int64, input EventInput) (PublicEvent, bool, error) {
	payloadJSON, err := ProjectPublicEvent(input.Kind, input.Payload)
	if err != nil {
		return PublicEvent{}, false, err
	}
	if input.Kind == EventKindTurn {
		var turn TurnPayload
		if err := json.Unmarshal([]byte(payloadJSON), &turn); err != nil {
			return PublicEvent{}, false, fmt.Errorf("%w: turn payload invalid", ErrInvalidEvent)
		}
		if turn.RequestID != requestID || turn.Generation != generation {
			return PublicEvent{}, false, fmt.Errorf("%w: turn payload must match current request and generation", ErrInvalidEvent)
		}
	}
	var projectedPayload map[string]any
	if err := json.Unmarshal([]byte(payloadJSON), &projectedPayload); err != nil {
		return PublicEvent{}, false, fmt.Errorf("decode projected event: %w", err)
	}
	record, err := s.loadConversationLocked(ownerID, conversationID)
	if err != nil {
		return PublicEvent{}, false, err
	}
	if record.State == ConversationStateArchived {
		return PublicEvent{}, false, ErrArchived
	}
	if record.State != ConversationStateRunning || record.ActiveRequestID != requestID ||
		record.ActiveGeneration != generation || record.Generation != generation {
		return PublicEvent{}, false, ErrStale
	}

	existing, found, err := s.findEventLocked(conversationID, input.SourceEventID)
	if err != nil {
		return PublicEvent{}, false, err
	}
	if found {
		if existing.Kind != input.Kind || string(canonicalPayload(existing.Payload)) != payloadJSON {
			return PublicEvent{}, false, ErrEventReused
		}
		return existing, false, nil
	}

	newSeq := record.LastSeq + 1
	newVersion := record.Version + 1
	if _, err := s.conn.Exec(`INSERT INTO ptmj_assistant_event
		(conversation_id, seq, source_event_id, kind, payload, generation, created_at)
		VALUES (?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)`,
		conversationID, newSeq, input.SourceEventID, input.Kind, payloadJSON, generation); err != nil {
		if isDuplicateError(err) {
			existing, found, readErr := s.findEventLocked(conversationID, input.SourceEventID)
			if readErr != nil {
				return PublicEvent{}, false, readErr
			}
			if found && existing.Kind == input.Kind && string(canonicalPayload(existing.Payload)) == payloadJSON {
				return existing, false, nil
			}
			return PublicEvent{}, false, ErrEventReused
		}
		return PublicEvent{}, false, fmt.Errorf("insert assistant event: %w", err)
	}
	result, updateErr := s.conn.Exec(`UPDATE ptmj_assistant_conversation
		SET last_seq = ?, version = ?, updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND user_id = ? AND state = 'running'
			AND active_request_id = ? AND active_generation = ? AND last_seq = ?`,
		newSeq, newVersion, conversationID, ownerID, requestID, generation, record.LastSeq)
	if updateErr != nil {
		s.deleteEventLocked(conversationID, newSeq)
		return PublicEvent{}, false, fmt.Errorf("advance assistant conversation after event: %w", updateErr)
	}
	affected, affectedErr := result.RowsAffected()
	if affectedErr != nil {
		s.deleteEventLocked(conversationID, newSeq)
		return PublicEvent{}, false, fmt.Errorf("assistant event rows affected: %w", affectedErr)
	}
	if affected == 0 {
		s.deleteEventLocked(conversationID, newSeq)
		return PublicEvent{}, false, ErrStale
	}
	return PublicEvent{
		Seq:           newSeq,
		Kind:          input.Kind,
		Payload:       projectedPayload,
		SourceEventID: input.SourceEventID,
		CreatedAt:     s.nowString(),
	}, true, nil
}

func canonicalPayload(payload map[string]any) []byte {
	encoded, err := encodeJSON(payload)
	if err != nil {
		return nil
	}
	return []byte(encoded)
}

// ListEvents pages public events with seq > after in ascending order. The
// owner check happens before any event row is returned.
func (s *Store) ListEvents(ownerID int64, conversationID string, after int64, limit int) (EventPage, error) {
	if ownerID <= 0 {
		return EventPage{}, fmt.Errorf("%w: owner is required", ErrInvalidInput)
	}
	if after < 0 {
		return EventPage{}, fmt.Errorf("%w: after must be non-negative", ErrInvalidInput)
	}
	if limit <= 0 {
		limit = DefaultEventLimit
	}
	if limit > MaxEventLimit {
		limit = MaxEventLimit
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.loadConversationLocked(ownerID, conversationID); err != nil {
		return EventPage{}, err
	}
	rows, err := s.conn.Query(`SELECT seq, kind, payload, source_event_id, created_at
		FROM ptmj_assistant_event
		WHERE conversation_id = ? AND seq > ?
		ORDER BY seq ASC LIMIT ?`, conversationID, after, limit)
	if err != nil {
		return EventPage{}, fmt.Errorf("list assistant events: %w", err)
	}
	events := make([]PublicEvent, 0, len(rows))
	for _, row := range rows {
		event, err := scanPublicEvent(row)
		if err != nil {
			return EventPage{}, err
		}
		events = append(events, event)
	}
	nextAfter := after
	if len(events) > 0 {
		nextAfter = events[len(events)-1].Seq
	}
	return EventPage{Events: events, NextAfter: nextAfter}, nil
}
