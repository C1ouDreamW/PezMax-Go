package assistant

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	MaxTitleRunes     = 80
	MaxRequestIDBytes = 128
	MaxSourceIDBytes  = 128
)

type conversationRecord struct {
	Conversation
	ActiveGeneration int64
}

func validateOpaqueID(value string, maxBytes int, field string) error {
	if value == "" || len(value) > maxBytes || strings.TrimSpace(value) != value || hasControlCharacters(value) {
		return fmt.Errorf("%w: invalid %s", ErrInvalidInput, field)
	}
	return nil
}

func validateTitle(raw string) (string, error) {
	title := strings.TrimSpace(raw)
	if title == "" {
		title = DefaultConversationTitle
	}
	if runeCount(title) > MaxTitleRunes || hasControlCharacters(title) || !utf8.ValidString(title) {
		return "", fmt.Errorf("%w: invalid title", ErrInvalidInput)
	}
	return title, nil
}

func validateWorkspace(raw string) (string, error) {
	workspace := strings.TrimSpace(raw)
	if workspace == "" {
		workspace = GlobalWorkspace
	}
	if runeCount(workspace) > MaxSubjectRunes || hasControlCharacters(workspace) || !utf8.ValidString(workspace) {
		return "", fmt.Errorf("%w: invalid workspace", ErrInvalidInput)
	}
	return workspace, nil
}

// CreateConversation creates an owner-scoped conversation. The opaque DSH
// session binding is generated server-side and never accepted from clients.
func (s *Store) CreateConversation(ownerID int64, title string, workspaceGroup ...string) (Conversation, error) {
	if ownerID <= 0 {
		return Conversation{}, fmt.Errorf("%w: owner is required", ErrInvalidInput)
	}
	normalizedTitle, err := validateTitle(title)
	if err != nil {
		return Conversation{}, err
	}
	if len(workspaceGroup) > 1 {
		return Conversation{}, fmt.Errorf("%w: invalid workspace", ErrInvalidInput)
	}
	workspace := ""
	if len(workspaceGroup) == 1 {
		workspace = workspaceGroup[0]
	}
	workspace, err = validateWorkspace(workspace)
	if err != nil {
		return Conversation{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	conversationID, err := s.newOpaqueID("conv_")
	if err != nil {
		return Conversation{}, err
	}
	internalDSHID, err := s.newOpaqueID("dsh_")
	if err != nil {
		return Conversation{}, err
	}
	if _, err := s.conn.Exec(`INSERT INTO ptmj_assistant_conversation
		(id, user_id, title, workspace, state, version, generation, last_seq,
		 active_request_id, active_generation, dsh_session_id, created_at, updated_at)
		VALUES (?, ?, ?, ?, 'idle', 1, 0, 0, NULL, NULL, ?, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`,
		conversationID, ownerID, normalizedTitle, workspace, internalDSHID); err != nil {
		return Conversation{}, fmt.Errorf("insert assistant conversation: %w", err)
	}
	return Conversation{
		ID:         conversationID,
		Title:      normalizedTitle,
		Workspace:  workspace,
		State:      ConversationStateIdle,
		Version:    1,
		Generation: 0,
		LastSeq:    0,
		UpdatedAt:  s.nowString(),
	}, nil
}

func (s *Store) loadConversationLocked(ownerID int64, conversationID string) (conversationRecord, error) {
	if err := validateOpaqueID(conversationID, 64, "conversation id"); err != nil {
		return conversationRecord{}, err
	}
	rows, err := s.conn.Query(`SELECT id, title, workspace, state, version, generation, last_seq,
		active_request_id, active_generation, updated_at
		FROM ptmj_assistant_conversation WHERE id = ? AND user_id = ?`, conversationID, ownerID)
	if err != nil {
		return conversationRecord{}, fmt.Errorf("read assistant conversation: %w", err)
	}
	if len(rows) == 0 {
		return conversationRecord{}, ErrNotFound
	}
	row := rows[0]
	record := conversationRecord{
		Conversation: Conversation{
			ID:              scanString(row, "id"),
			Title:           scanString(row, "title"),
			Workspace:       scanString(row, "workspace"),
			State:           scanString(row, "state"),
			Version:         scanInt64(row, "version"),
			Generation:      scanInt64(row, "generation"),
			LastSeq:         scanInt64(row, "last_seq"),
			ActiveRequestID: scanNullableString(row, "active_request_id"),
			UpdatedAt:       scanString(row, "updated_at"),
		},
		ActiveGeneration: scanInt64(row, "active_generation"),
	}
	if record.ID == "" {
		record.ID = conversationID
	}
	return record, nil
}

// GetConversation returns a conversation only when the owner matches.
func (s *Store) GetConversation(ownerID int64, conversationID string) (Conversation, error) {
	if ownerID <= 0 {
		return Conversation{}, fmt.Errorf("%w: owner is required", ErrInvalidInput)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	record, err := s.loadConversationLocked(ownerID, conversationID)
	if err != nil {
		return Conversation{}, err
	}
	return record.Conversation, nil
}

// ListConversations lists only the owner's non-archived conversations.
func (s *Store) ListConversations(ownerID int64) ([]Conversation, error) {
	if ownerID <= 0 {
		return nil, fmt.Errorf("%w: owner is required", ErrInvalidInput)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.conn.Query(`SELECT id, title, workspace, state, version, generation, last_seq,
		active_request_id, active_generation, updated_at
		FROM ptmj_assistant_conversation
		WHERE user_id = ? AND state <> 'archived'
		ORDER BY updated_at DESC, id ASC`, ownerID)
	if err != nil {
		return nil, fmt.Errorf("list assistant conversations: %w", err)
	}
	conversations := make([]Conversation, 0, len(rows))
	for _, row := range rows {
		conversations = append(conversations, Conversation{
			ID:              scanString(row, "id"),
			Title:           scanString(row, "title"),
			Workspace:       scanString(row, "workspace"),
			State:           scanString(row, "state"),
			Version:         scanInt64(row, "version"),
			Generation:      scanInt64(row, "generation"),
			LastSeq:         scanInt64(row, "last_seq"),
			ActiveRequestID: scanNullableString(row, "active_request_id"),
			UpdatedAt:       scanString(row, "updated_at"),
		})
	}
	return conversations, nil
}

// RenameConversation updates a bounded title for the owner and bumps version.
func (s *Store) RenameConversation(ownerID int64, conversationID, title string) (Conversation, error) {
	existing, err := s.GetConversation(ownerID, conversationID)
	if err != nil {
		return Conversation{}, err
	}
	return s.UpdateConversation(ownerID, conversationID, title, existing.Workspace)
}

// UpdateConversation changes group and title independently of a worker's
// generation; no title-to-course inference is involved.
func (s *Store) UpdateConversation(ownerID int64, conversationID, title, workspace string) (Conversation, error) {
	normalizedTitle, err := validateTitle(title)
	if err != nil {
		return Conversation{}, err
	}
	workspace, err = validateWorkspace(workspace)
	if err != nil {
		return Conversation{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	record, err := s.loadConversationLocked(ownerID, conversationID)
	if err != nil {
		return Conversation{}, err
	}
	if record.State == ConversationStateArchived {
		return Conversation{}, ErrArchived
	}
	result, err := s.conn.Exec(`UPDATE ptmj_assistant_conversation
		SET title = ?, workspace = ?, version = version + 1, updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND user_id = ? AND state <> 'archived'`,
		normalizedTitle, workspace, conversationID, ownerID)
	if err != nil {
		return Conversation{}, fmt.Errorf("rename assistant conversation: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return Conversation{}, fmt.Errorf("rename assistant conversation rows affected: %w", err)
	}
	if affected == 0 {
		return Conversation{}, ErrArchived
	}
	record.Title = normalizedTitle
	record.Workspace = workspace
	record.Version++
	record.UpdatedAt = s.nowString()
	return record.Conversation, nil
}

// ArchiveConversation marks the owner's conversation archived and clears the
// active writer so stale workers cannot publish. Archiving twice is idempotent.
func (s *Store) ArchiveConversation(ownerID int64, conversationID string) (Conversation, error) {
	if ownerID <= 0 {
		return Conversation{}, fmt.Errorf("%w: owner is required", ErrInvalidInput)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	record, err := s.loadConversationLocked(ownerID, conversationID)
	if err != nil {
		return Conversation{}, err
	}
	if record.State == ConversationStateArchived {
		return record.Conversation, nil
	}
	result, err := s.conn.Exec(`UPDATE ptmj_assistant_conversation
		SET state = 'archived', active_request_id = NULL, active_generation = NULL,
			version = version + 1, updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND user_id = ? AND state <> 'archived'`,
		conversationID, ownerID)
	if err != nil {
		return Conversation{}, fmt.Errorf("archive assistant conversation: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return Conversation{}, fmt.Errorf("archive assistant conversation rows affected: %w", err)
	}
	if affected == 0 {
		return Conversation{}, ErrNotFound
	}
	record.State = ConversationStateArchived
	record.ActiveRequestID = ""
	record.Version++
	record.UpdatedAt = s.nowString()
	return record.Conversation, nil
}
