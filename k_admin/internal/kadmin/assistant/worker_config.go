package assistant

import "fmt"

// WorkerModel is an internal snapshot, never an HTTP DTO. APIKey is marked so
// incidental JSON encoding cannot turn it into a public response.
type WorkerModel struct {
	BaseURL string `json:"baseUrl"`
	Model   string `json:"model"`
	APIKey  string `json:"-"`
}

// ModelForWorker combines route metadata and key in one locked read. Separate
// reads could pair a newly saved endpoint with the previous endpoint's key.
func (s *Store) ModelForWorker(ownerID int64) (WorkerModel, error) {
	if ownerID <= 0 {
		return WorkerModel{}, fmt.Errorf("%w: owner is required", ErrInvalidInput)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	row, found, err := s.loadModelRowLocked(ownerID)
	if err != nil {
		return WorkerModel{}, err
	}
	if !found || row.BaseURL == "" || row.Model == "" {
		return WorkerModel{}, ErrModelRequired
	}
	var plaintext []byte
	if row.Ciphertext != "" {
		plaintext, err = decryptModelKey(ownerID, row.Ciphertext, row.Nonce)
	} else {
		plaintext = s.memoryKeyCopyLocked(ownerID)
	}
	if err != nil {
		return WorkerModel{}, err
	}
	if len(plaintext) == 0 {
		return WorkerModel{}, ErrModelRequired
	}
	defer wipeBytes(plaintext)
	return WorkerModel{BaseURL: row.BaseURL, Model: row.Model, APIKey: string(plaintext)}, nil
}

// DSHSessionForWorker resolves the privately generated binding only for the owner.
func (s *Store) DSHSessionForWorker(ownerID int64, conversationID string) (string, error) {
	if ownerID <= 0 {
		return "", fmt.Errorf("%w: owner is required", ErrInvalidInput)
	}
	if err := validateOpaqueID(conversationID, 64, "conversation id"); err != nil {
		return "", err
	}
	rows, err := s.conn.Query(`SELECT dsh_session_id FROM ptmj_assistant_conversation
		WHERE id = ? AND user_id = ?`, conversationID, ownerID)
	if err != nil {
		return "", fmt.Errorf("read assistant runtime binding: %w", err)
	}
	if len(rows) == 0 {
		return "", ErrNotFound
	}
	result := scanString(rows[0], "dsh_session_id")
	if result == "" {
		return "", ErrNotFound
	}
	return result, nil
}
