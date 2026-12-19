package assistant

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	SubjectActionList    = "list"
	SubjectActionCreate  = "create"
	SubjectActionRename  = "rename"
	SubjectActionDelete  = "delete"
	SubjectActionReorder = "reorder"
	SubjectActionMove    = "move"

	SubjectPositionBefore = "before"
	SubjectPositionAfter  = "after"

	defaultWorkspaceLabel = "默认工作区"
	englishDefaultLabel   = "default workspace"
)

// SubjectManageRequest is the complete strict input shape for
// POST /datum/assistant/subjects/manage. Unknown fields are rejected at the
// HTTP decoder; action-specific fields are rejected by
// ValidateSubjectManageRequest so forbidden keys can never be smuggled in.
type SubjectManageRequest struct {
	Action         string `json:"action"`
	Name           string `json:"name,omitempty"`
	NewName        string `json:"newName,omitempty"`
	Target         string `json:"target,omitempty"`
	Position       string `json:"position,omitempty"`
	ConversationID string `json:"conversationId,omitempty"`
}

// SubjectManageResponse is the single response envelope for every subject
// action. Conversations stay in the public Conversation shape and omit the
// internal DSH session binding.
type SubjectManageResponse struct {
	Profile            Profile        `json:"profile"`
	Workspace          string         `json:"workspace"`
	Conversations      []Conversation `json:"conversations"`
	Changed            string         `json:"changed"`
	MovedConversations int64          `json:"movedConversations"`
}

func isReservedWorkspaceName(name string) bool {
	return strings.EqualFold(name, GlobalWorkspace) ||
		strings.EqualFold(name, defaultWorkspaceLabel) ||
		strings.EqualFold(name, englishDefaultLabel)
}

func validateSubjectName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" || !utf8.ValidString(name) || hasControlCharacters(name) || runeCount(name) > MaxSubjectRunes {
		return "", fmt.Errorf("%w: subject name must be 1..%d valid characters", ErrInvalidInput, MaxSubjectRunes)
	}
	if isReservedWorkspaceName(name) {
		return "", fmt.Errorf("%w: subject name is reserved for the default workspace", ErrInvalidInput)
	}
	return name, nil
}

func normalizeMoveWorkspace(raw string) (string, error) {
	workspace := strings.TrimSpace(raw)
	// The UI labels for the default workspace are server aliases, never
	// separate subjects; canonical storage stays "global".
	if workspace == "" || isReservedWorkspaceName(workspace) {
		return GlobalWorkspace, nil
	}
	if !utf8.ValidString(workspace) || hasControlCharacters(workspace) || runeCount(workspace) > MaxSubjectRunes {
		return "", fmt.Errorf("%w: workspace must be 1..%d valid characters", ErrInvalidInput, MaxSubjectRunes)
	}
	return workspace, nil
}

func invalidSubjectRequest(reason string) error {
	return fmt.Errorf("%w: %s", ErrInvalidInput, reason)
}

// ValidateSubjectManageRequest checks action-specific field presence and
// normalizes bounded labels without touching storage. It is exported so the
// HTTP seam can reject schema errors before an optional backend is called.
func ValidateSubjectManageRequest(request SubjectManageRequest) (SubjectManageRequest, error) {
	action := request.Action
	if action == "" {
		return SubjectManageRequest{}, invalidSubjectRequest("action is required")
	}
	hasField := func(value string) bool { return value != "" }

	switch action {
	case SubjectActionList:
		if hasField(request.Name) || hasField(request.NewName) || hasField(request.Target) ||
			hasField(request.Position) || hasField(request.ConversationID) {
			return SubjectManageRequest{}, invalidSubjectRequest("list accepts only action")
		}
		return SubjectManageRequest{Action: action}, nil

	case SubjectActionCreate:
		if hasField(request.NewName) || hasField(request.Target) ||
			hasField(request.Position) || hasField(request.ConversationID) {
			return SubjectManageRequest{}, invalidSubjectRequest("create accepts only action and name")
		}
		name, err := validateSubjectName(request.Name)
		if err != nil {
			return SubjectManageRequest{}, err
		}
		return SubjectManageRequest{Action: action, Name: name}, nil

	case SubjectActionRename:
		if hasField(request.Target) || hasField(request.Position) || hasField(request.ConversationID) {
			return SubjectManageRequest{}, invalidSubjectRequest("rename accepts only action, name and newName")
		}
		name, err := validateSubjectName(request.Name)
		if err != nil {
			return SubjectManageRequest{}, err
		}
		newName, err := validateSubjectName(request.NewName)
		if err != nil {
			return SubjectManageRequest{}, err
		}
		return SubjectManageRequest{Action: action, Name: name, NewName: newName}, nil

	case SubjectActionDelete:
		if hasField(request.NewName) || hasField(request.Target) ||
			hasField(request.Position) || hasField(request.ConversationID) {
			return SubjectManageRequest{}, invalidSubjectRequest("delete accepts only action and name")
		}
		name, err := validateSubjectName(request.Name)
		if err != nil {
			return SubjectManageRequest{}, err
		}
		return SubjectManageRequest{Action: action, Name: name}, nil

	case SubjectActionReorder:
		if hasField(request.NewName) || hasField(request.ConversationID) {
			return SubjectManageRequest{}, invalidSubjectRequest("reorder accepts only action, name, target and position")
		}
		name, err := validateSubjectName(request.Name)
		if err != nil {
			return SubjectManageRequest{}, err
		}
		target, err := validateSubjectName(request.Target)
		if err != nil {
			return SubjectManageRequest{}, err
		}
		position := strings.TrimSpace(request.Position)
		if position == "" {
			position = SubjectPositionBefore
		}
		if position != SubjectPositionBefore && position != SubjectPositionAfter {
			return SubjectManageRequest{}, invalidSubjectRequest("position must be before or after")
		}
		return SubjectManageRequest{Action: action, Name: name, Target: target, Position: position}, nil

	case SubjectActionMove:
		if hasField(request.Name) || hasField(request.NewName) || hasField(request.Position) {
			return SubjectManageRequest{}, invalidSubjectRequest("move accepts only action, target and conversationId")
		}
		if request.ConversationID == "" {
			return SubjectManageRequest{}, invalidSubjectRequest("move requires conversationId")
		}
		if err := validateOpaqueID(request.ConversationID, 64, "conversation id"); err != nil {
			return SubjectManageRequest{}, err
		}
		target, err := normalizeMoveWorkspace(request.Target)
		if err != nil {
			return SubjectManageRequest{}, err
		}
		return SubjectManageRequest{Action: action, Target: target, ConversationID: request.ConversationID}, nil

	default:
		return SubjectManageRequest{}, invalidSubjectRequest("unsupported subject action")
	}
}

func containsSubject(subjects []string, name string) bool {
	for _, subject := range subjects {
		if subject == name {
			return true
		}
	}
	return false
}

func cloneSubjects(subjects []string) []string {
	return append([]string{}, subjects...)
}

func sameSubjects(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func reorderSubjects(subjects []string, name, target, position string) []string {
	without := make([]string, 0, len(subjects))
	for _, subject := range subjects {
		if subject != name {
			without = append(without, subject)
		}
	}
	insert := 0
	for index, subject := range without {
		if subject == target {
			insert = index
			if position == SubjectPositionAfter {
				insert = index + 1
			}
			break
		}
	}
	result := make([]string, 0, len(subjects))
	result = append(result, without[:insert]...)
	result = append(result, name)
	result = append(result, without[insert:]...)
	return result
}

func (s *Store) loadProfileForUpdate(ownerID int64) (Profile, bool, error) {
	rows, err := s.conn.Query(`SELECT major, grade, subjects, goal, preferences, revision, updated_at
		FROM ptmj_assistant_profile WHERE user_id = ? FOR UPDATE`, ownerID)
	if err != nil {
		return Profile{}, false, fmt.Errorf("lock assistant profile: %w", err)
	}
	if len(rows) == 0 {
		return emptyProfile(), false, nil
	}
	profile, err := decodeProfileRow(rows[0])
	if err != nil {
		return Profile{}, false, err
	}
	return profile, true, nil
}

// persistProfileSubjectsLocked writes only profile.subjects, preserving every
// other profile field. The revision predicate is the second defense after the
// row lock: if another writer advanced revision between read and write, the
// caller gets ErrStale and the surrounding transaction rolls back both sides.
func (s *Store) persistProfileSubjectsLocked(ownerID int64, profile Profile, exists bool, subjects []string) error {
	subjectsJSON, err := encodeJSON(subjects)
	if err != nil {
		return fmt.Errorf("encode assistant profile subjects: %w", err)
	}
	if exists {
		result, execErr := s.conn.Exec(`UPDATE ptmj_assistant_profile
			SET subjects = ?, revision = revision + 1, updated_at = CURRENT_TIMESTAMP
			WHERE user_id = ? AND revision = ?`,
			subjectsJSON, ownerID, profile.Revision)
		if execErr != nil {
			return fmt.Errorf("update assistant profile subjects: %w", execErr)
		}
		affected, affectedErr := result.RowsAffected()
		if affectedErr != nil {
			return fmt.Errorf("assistant profile subjects rows affected: %w", affectedErr)
		}
		if affected == 0 {
			return ErrStale
		}
		return nil
	}
	preferencesJSON, err := encodeJSON(profile.Preferences)
	if err != nil {
		return fmt.Errorf("encode assistant profile preferences: %w", err)
	}
	if _, err := s.conn.Exec(`INSERT INTO ptmj_assistant_profile
		(user_id, major, grade, subjects, goal, preferences, revision, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, 1, CURRENT_TIMESTAMP)`,
		ownerID, profile.Major, profile.Grade, subjectsJSON, profile.Goal, preferencesJSON); err != nil {
		return fmt.Errorf("insert assistant profile: %w", err)
	}
	return nil
}

func (s *Store) moveConversationsWorkspaceLocked(ownerID int64, from, to string) (int64, error) {
	result, err := s.conn.Exec(`UPDATE ptmj_assistant_conversation
		SET workspace = ?, version = version + 1, updated_at = CURRENT_TIMESTAMP
		WHERE user_id = ? AND workspace = ? AND state <> 'archived'`,
		to, ownerID, from)
	if err != nil {
		return 0, fmt.Errorf("move assistant conversations workspace: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("assistant conversation workspace rows affected: %w", err)
	}
	return affected, nil
}

func (s *Store) subjectManageResponse(ownerID int64, profile Profile, workspace, changed string, moved int64) (SubjectManageResponse, error) {
	conversations, err := s.ListConversations(ownerID)
	if err != nil {
		return SubjectManageResponse{}, err
	}
	if profile.Subjects == nil {
		profile.Subjects = []string{}
	}
	if profile.Preferences == nil {
		profile.Preferences = map[string]any{}
	}
	if conversations == nil {
		conversations = []Conversation{}
	}
	return SubjectManageResponse{
		Profile:            profile,
		Workspace:          workspace,
		Conversations:      conversations,
		Changed:            changed,
		MovedConversations: moved,
	}, nil
}

func (s *Store) reloadProfileAfterSubjectWrite(ownerID int64) (Profile, error) {
	return s.GetProfile(ownerID)
}

// ManageSubjects performs all subject actions in one database transaction:
// profile.subjects, related conversation workspaces, and the response snapshot
// either commit together or roll back together. If the connection cannot open
// a transaction, runStoreTransaction fails before issuing any SQL.
func (s *Store) ManageSubjects(ownerID int64, request SubjectManageRequest) (SubjectManageResponse, error) {
	if ownerID <= 0 {
		return SubjectManageResponse{}, fmt.Errorf("%w: owner is required", ErrInvalidInput)
	}
	normalized, err := ValidateSubjectManageRequest(request)
	if err != nil {
		return SubjectManageResponse{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return runStoreTransaction(s, func(bound *Store) (SubjectManageResponse, error) {
		return bound.manageSubjectsLocked(ownerID, normalized)
	})
}

func (bound *Store) manageSubjectsLocked(ownerID int64, request SubjectManageRequest) (SubjectManageResponse, error) {
	profile, exists, err := bound.loadProfileForUpdate(ownerID)
	if err != nil {
		return SubjectManageResponse{}, err
	}

	switch request.Action {
	case SubjectActionList:
		return bound.subjectManageResponse(ownerID, profile, GlobalWorkspace, "", 0)

	case SubjectActionCreate:
		if containsSubject(profile.Subjects, request.Name) {
			return SubjectManageResponse{}, invalidSubjectRequest("subject already exists")
		}
		if len(profile.Subjects) >= MaxSubjectsCount {
			return SubjectManageResponse{}, invalidSubjectRequest("too many subjects")
		}
		subjects := append(cloneSubjects(profile.Subjects), request.Name)
		if err := bound.persistProfileSubjectsLocked(ownerID, profile, exists, subjects); err != nil {
			return SubjectManageResponse{}, err
		}
		latest, err := bound.reloadProfileAfterSubjectWrite(ownerID)
		if err != nil {
			return SubjectManageResponse{}, err
		}
		return bound.subjectManageResponse(ownerID, latest, request.Name, request.Name, 0)

	case SubjectActionRename:
		nameIndex := -1
		for index, subject := range profile.Subjects {
			if subject == request.Name {
				nameIndex = index
				break
			}
		}
		if nameIndex < 0 {
			return SubjectManageResponse{}, ErrNotFound
		}
		if request.Name == request.NewName {
			return bound.subjectManageResponse(ownerID, profile, request.NewName, request.NewName, 0)
		}
		if containsSubject(profile.Subjects, request.NewName) {
			return SubjectManageResponse{}, invalidSubjectRequest("subject already exists")
		}
		moved, err := bound.moveConversationsWorkspaceLocked(ownerID, request.Name, request.NewName)
		if err != nil {
			return SubjectManageResponse{}, err
		}
		subjects := cloneSubjects(profile.Subjects)
		subjects[nameIndex] = request.NewName
		if err := bound.persistProfileSubjectsLocked(ownerID, profile, exists, subjects); err != nil {
			return SubjectManageResponse{}, err
		}
		latest, err := bound.reloadProfileAfterSubjectWrite(ownerID)
		if err != nil {
			return SubjectManageResponse{}, err
		}
		return bound.subjectManageResponse(ownerID, latest, request.NewName, request.NewName, moved)

	case SubjectActionDelete:
		nameIndex := -1
		for index, subject := range profile.Subjects {
			if subject == request.Name {
				nameIndex = index
				break
			}
		}
		if nameIndex < 0 {
			return SubjectManageResponse{}, ErrNotFound
		}
		moved, err := bound.moveConversationsWorkspaceLocked(ownerID, request.Name, GlobalWorkspace)
		if err != nil {
			return SubjectManageResponse{}, err
		}
		subjects := cloneSubjects(profile.Subjects[:nameIndex])
		subjects = append(subjects, profile.Subjects[nameIndex+1:]...)
		if err := bound.persistProfileSubjectsLocked(ownerID, profile, exists, subjects); err != nil {
			return SubjectManageResponse{}, err
		}
		latest, err := bound.reloadProfileAfterSubjectWrite(ownerID)
		if err != nil {
			return SubjectManageResponse{}, err
		}
		return bound.subjectManageResponse(ownerID, latest, GlobalWorkspace, request.Name, moved)

	case SubjectActionReorder:
		if !containsSubject(profile.Subjects, request.Name) || !containsSubject(profile.Subjects, request.Target) {
			return SubjectManageResponse{}, ErrNotFound
		}
		if request.Name == request.Target {
			return SubjectManageResponse{}, invalidSubjectRequest("reorder target must differ from subject")
		}
		next := reorderSubjects(profile.Subjects, request.Name, request.Target, request.Position)
		if sameSubjects(profile.Subjects, next) {
			return bound.subjectManageResponse(ownerID, profile, request.Target, request.Name, 0)
		}
		if err := bound.persistProfileSubjectsLocked(ownerID, profile, exists, next); err != nil {
			return SubjectManageResponse{}, err
		}
		latest, err := bound.reloadProfileAfterSubjectWrite(ownerID)
		if err != nil {
			return SubjectManageResponse{}, err
		}
		return bound.subjectManageResponse(ownerID, latest, request.Target, request.Name, 0)

	case SubjectActionMove:
		if request.Target != GlobalWorkspace && !containsSubject(profile.Subjects, request.Target) {
			return SubjectManageResponse{}, ErrNotFound
		}
		conversation, err := bound.loadConversationForUpdate(ownerID, request.ConversationID)
		if err != nil {
			return SubjectManageResponse{}, err
		}
		if conversation.State == ConversationStateArchived {
			return SubjectManageResponse{}, ErrArchived
		}
		if conversation.State == ConversationStateRunning {
			return SubjectManageResponse{}, ErrBusy
		}
		if conversation.Workspace == request.Target {
			return bound.subjectManageResponse(ownerID, profile, request.Target, "", 0)
		}
		result, err := bound.conn.Exec(`UPDATE ptmj_assistant_conversation
			SET workspace = ?, version = version + 1, updated_at = CURRENT_TIMESTAMP
			WHERE id = ? AND user_id = ? AND state = 'idle' AND workspace = ?`,
			request.Target, request.ConversationID, ownerID, conversation.Workspace)
		if err != nil {
			return SubjectManageResponse{}, fmt.Errorf("move assistant conversation workspace: %w", err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return SubjectManageResponse{}, fmt.Errorf("assistant move rows affected: %w", err)
		}
		if affected == 0 {
			return SubjectManageResponse{}, ErrStale
		}
		return bound.subjectManageResponse(ownerID, profile, request.Target, "", affected)

	default:
		return SubjectManageResponse{}, invalidSubjectRequest("unsupported subject action")
	}
}
