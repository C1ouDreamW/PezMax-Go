package assistant

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"
)

const MaxModelNameRunes = 128

// ValidateModelBaseURL enforces HTTPS, rejects URL userinfo, and blocks
// loopback/private/link-local targets unless allowLoopback is explicitly set
// by tests. Production callers never pass allowLoopback.
func ValidateModelBaseURL(raw string, allowLoopback bool) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 512 || hasControlCharacters(trimmed) {
		return "", fmt.Errorf("%w: baseUrl is required and bounded", ErrInvalidModelURL)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("%w: baseUrl must be an absolute URL", ErrInvalidModelURL)
	}
	if parsed.User != nil {
		return "", fmt.Errorf("%w: userinfo in baseUrl is not allowed", ErrInvalidModelURL)
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("%w: query or fragment in baseUrl is not allowed", ErrInvalidModelURL)
	}
	scheme := strings.ToLower(parsed.Scheme)
	host := strings.ToLower(parsed.Hostname())
	if host == "" {
		return "", fmt.Errorf("%w: baseUrl host is required", ErrInvalidModelURL)
	}
	hostForCheck := strings.TrimSuffix(host, ".")
	if port := parsed.Port(); port != "" {
		parsedPort, portErr := strconv.Atoi(port)
		if portErr != nil || parsedPort < 1 || parsedPort > 65535 {
			return "", fmt.Errorf("%w: baseUrl port is invalid", ErrInvalidModelURL)
		}
	}
	isLoopback := hostForCheck == "localhost" || strings.HasSuffix(hostForCheck, ".localhost")
	ip := net.ParseIP(hostForCheck)
	if ip != nil {
		if ip.IsLoopback() {
			isLoopback = true
		}
	}
	if !isLoopback && (strings.HasSuffix(hostForCheck, ".local") || strings.HasSuffix(hostForCheck, ".internal") || strings.HasSuffix(hostForCheck, ".home.arpa")) {
		return "", fmt.Errorf("%w: private hostname is not allowed", ErrInvalidModelURL)
	}
	if !isLoopback && looksLikeNumericHost(hostForCheck) {
		return "", fmt.Errorf("%w: invalid numeric host", ErrInvalidModelURL)
	}
	if isLoopback {
		if !allowLoopback {
			return "", fmt.Errorf("%w: loopback host is not allowed", ErrInvalidModelURL)
		}
		if scheme != "https" && scheme != "http" {
			return "", fmt.Errorf("%w: unsupported URL scheme", ErrInvalidModelURL)
		}
	} else {
		if scheme != "https" {
			return "", fmt.Errorf("%w: remote baseUrl must use HTTPS", ErrInvalidModelURL)
		}
		if ip != nil && (ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
			ip.IsUnspecified() || ip.IsMulticast()) {
			return "", fmt.Errorf("%w: private network host is not allowed", ErrInvalidModelURL)
		}
	}
	parsed.Scheme = scheme
	parsed.Host = strings.ToLower(parsed.Host)
	normalized := strings.TrimRight(parsed.String(), "/")
	return normalized, nil
}

func looksLikeNumericHost(host string) bool {
	if host == "" {
		return false
	}
	for _, r := range host {
		if (r < '0' || r > '9') && r != '.' {
			return false
		}
	}
	return true
}

func validateModelPreferences(major, grade string) (string, string, error) {
	major = strings.TrimSpace(major)
	grade = strings.TrimSpace(grade)
	if err := validateBoundedText(major, MaxMajorRunes, "major preference"); err != nil {
		return "", "", fmt.Errorf("%w: major preference invalid", ErrInvalidModel)
	}
	if err := validateBoundedText(grade, MaxGradeRunes, "grade preference"); err != nil {
		return "", "", fmt.Errorf("%w: grade preference invalid", ErrInvalidModel)
	}
	return major, grade, nil
}

func validateModelName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" || !utf8.ValidString(name) || hasControlCharacters(name) || runeCount(name) > MaxModelNameRunes {
		return "", fmt.Errorf("%w: model name is invalid", ErrInvalidModel)
	}
	if len(name) > 512 {
		return "", fmt.Errorf("%w: model name is invalid", ErrInvalidModel)
	}
	return name, nil
}

func validateAPIKeyInput(raw string) ([]byte, error) {
	key := strings.TrimSpace(raw)
	if key == "" {
		return nil, fmt.Errorf("%w: api key is empty", ErrInvalidModel)
	}
	if len(key) > 512 || hasControlCharacters(key) || !utf8.ValidString(key) {
		return nil, fmt.Errorf("%w: api key is invalid", ErrInvalidModel)
	}
	// The error text deliberately never includes the key value.
	return []byte(key), nil
}

func nullableString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func (s *Store) setMemoryKeyLocked(ownerID int64, key []byte) {
	if existing, ok := s.memoryKeys[ownerID]; ok {
		for index := range existing {
			existing[index] = 0
		}
		delete(s.memoryKeys, ownerID)
	}
	if len(key) == 0 {
		return
	}
	copyKey := make([]byte, len(key))
	copy(copyKey, key)
	s.memoryKeys[ownerID] = copyKey
}

func (s *Store) memoryKeyCopyLocked(ownerID int64) []byte {
	existing, ok := s.memoryKeys[ownerID]
	if !ok || len(existing) == 0 {
		return nil
	}
	copyKey := make([]byte, len(existing))
	copy(copyKey, existing)
	return copyKey
}

type modelRow struct {
	BaseURL    string
	Model      string
	Ciphertext string
	Nonce      string
	Remember   bool
	Major      string
	Grade      string
	UpdatedAt  string
}

func (s *Store) loadModelRowLocked(ownerID int64) (modelRow, bool, error) {
	rows, err := s.conn.Query(`SELECT base_url, model, api_key_ciphertext, api_key_nonce, remember,
		major_preference, grade_preference, updated_at
		FROM ptmj_assistant_model WHERE user_id = ?`, ownerID)
	if err != nil {
		return modelRow{}, false, fmt.Errorf("read assistant model settings: %w", err)
	}
	if len(rows) == 0 {
		return modelRow{}, false, nil
	}
	row := rows[0]
	return modelRow{
		BaseURL:    scanString(row, "base_url"),
		Model:      scanString(row, "model"),
		Ciphertext: scanNullableString(row, "api_key_ciphertext"),
		Nonce:      scanNullableString(row, "api_key_nonce"),
		Remember:   scanBool(row, "remember"),
		Major:      scanString(row, "major_preference"),
		Grade:      scanString(row, "grade_preference"),
		UpdatedAt:  scanString(row, "updated_at"),
	}, true, nil
}

// GetModel returns only public model metadata and key-presence booleans. It
// never selects or returns the plaintext key, master key, nonce, or ciphertext.
func (s *Store) GetModel(ownerID int64) (ModelSettings, error) {
	if ownerID <= 0 {
		return ModelSettings{}, fmt.Errorf("%w: owner is required", ErrInvalidInput)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	row, found, err := s.loadModelRowLocked(ownerID)
	if err != nil {
		return ModelSettings{}, err
	}
	if !found {
		return ModelSettings{}, nil
	}
	hasKey := row.Ciphertext != "" || len(s.memoryKeys[ownerID]) > 0
	return ModelSettings{
		BaseURL:   row.BaseURL,
		Model:     row.Model,
		HasAPIKey: hasKey,
		APIKeySet: hasKey,
		Remember:  row.Remember,
		Major:     row.Major,
		Grade:     row.Grade,
		UpdatedAt: row.UpdatedAt,
	}, nil
}

// SaveModel persists validated model settings. Remember=true encrypts the key
// with the independent environment master key; Remember=false keeps the key
// only in protected process memory and persists no key material.
func (s *Store) SaveModel(ownerID int64, update ModelSettingsUpdate) (ModelSettings, error) {
	if ownerID <= 0 {
		return ModelSettings{}, fmt.Errorf("%w: owner is required", ErrInvalidInput)
	}
	baseURL, err := ValidateModelBaseURL(update.BaseURL, s.allowLoopback)
	if err != nil {
		return ModelSettings{}, err
	}
	modelName, err := validateModelName(update.Model)
	if err != nil {
		return ModelSettings{}, err
	}
	major, grade, err := validateModelPreferences(update.Major, update.Grade)
	if err != nil {
		return ModelSettings{}, err
	}
	if update.ClearAPIKey && strings.TrimSpace(update.APIKey) != "" {
		return ModelSettings{}, fmt.Errorf("%w: clearApiKey and apiKey are mutually exclusive", ErrInvalidModel)
	}
	var suppliedKey []byte
	if update.APIKey != "" {
		suppliedKey, err = validateAPIKeyInput(update.APIKey)
		if err != nil {
			return ModelSettings{}, err
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	existing, found, err := s.loadModelRowLocked(ownerID)
	if err != nil {
		return ModelSettings{}, err
	}
	memoryKey := s.memoryKeyCopyLocked(ownerID)
	if memoryKey != nil {
		defer wipeBytes(memoryKey)
	}
	if suppliedKey != nil {
		defer wipeBytes(suppliedKey)
	}

	newCiphertext := ""
	newNonce := ""
	var newMemoryKey []byte
	defer func() { wipeBytes(newMemoryKey) }()

	switch {
	case update.ClearAPIKey:
		newCiphertext, newNonce = "", ""
		newMemoryKey = nil
	case suppliedKey != nil:
		if update.Remember {
			ciphertext, nonce, encryptErr := s.encryptModelKey(ownerID, suppliedKey)
			if encryptErr != nil {
				return ModelSettings{}, encryptErr
			}
			newCiphertext, newNonce = ciphertext, nonce
			newMemoryKey = nil
		} else {
			newCiphertext, newNonce = "", ""
			newMemoryKey = append([]byte(nil), suppliedKey...)
		}
	case update.Remember:
		if existing.Ciphertext != "" {
			newCiphertext, newNonce = existing.Ciphertext, existing.Nonce
		} else if len(memoryKey) > 0 {
			ciphertext, nonce, encryptErr := s.encryptModelKey(ownerID, memoryKey)
			if encryptErr != nil {
				return ModelSettings{}, encryptErr
			}
			newCiphertext, newNonce = ciphertext, nonce
			newMemoryKey = nil
		} else {
			newCiphertext, newNonce = "", ""
			newMemoryKey = nil
		}
	default:
		if existing.Ciphertext != "" {
			decrypted, decryptErr := decryptModelKey(ownerID, existing.Ciphertext, existing.Nonce)
			if decryptErr != nil {
				return ModelSettings{}, decryptErr
			}
			newCiphertext, newNonce = "", ""
			newMemoryKey = decrypted
		} else if len(memoryKey) > 0 {
			newCiphertext, newNonce = "", ""
			newMemoryKey = append([]byte(nil), memoryKey...)
		} else {
			newCiphertext, newNonce = "", ""
			newMemoryKey = nil
		}
	}

	var execErr error
	if found {
		_, execErr = s.conn.Exec(`UPDATE ptmj_assistant_model SET
			base_url = ?, model = ?, api_key_ciphertext = ?, api_key_nonce = ?,
			remember = ?, major_preference = ?, grade_preference = ?, updated_at = CURRENT_TIMESTAMP
			WHERE user_id = ?`,
			baseURL, modelName, nullableString(newCiphertext), nullableString(newNonce),
			update.Remember, major, grade, ownerID)
	} else {
		_, execErr = s.conn.Exec(`INSERT INTO ptmj_assistant_model
			(user_id, base_url, model, api_key_ciphertext, api_key_nonce, remember,
			 major_preference, grade_preference, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)`,
			ownerID, baseURL, modelName, nullableString(newCiphertext), nullableString(newNonce),
			update.Remember, major, grade)
	}
	if execErr != nil {
		return ModelSettings{}, fmt.Errorf("save assistant model settings: %w", execErr)
	}
	s.setMemoryKeyLocked(ownerID, newMemoryKey)
	hasKey := newCiphertext != "" || len(newMemoryKey) > 0
	return ModelSettings{
		BaseURL:   baseURL,
		Model:     modelName,
		HasAPIKey: hasKey,
		APIKeySet: hasKey,
		Remember:  update.Remember,
		Major:     major,
		Grade:     grade,
		UpdatedAt: s.nowString(),
	}, nil
}

// resolveAPIKey is the internal server-only accessor for future outbound
// model calls. It is intentionally unexported so public API shapes cannot
// accidentally serialize plaintext credentials.
func (s *Store) resolveAPIKey(ownerID int64) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row, found, err := s.loadModelRowLocked(ownerID)
	if err != nil {
		return nil, err
	}
	if row.Ciphertext != "" {
		plaintext, decryptErr := decryptModelKey(ownerID, row.Ciphertext, row.Nonce)
		if decryptErr != nil {
			return nil, decryptErr
		}
		return plaintext, nil
	}
	key := s.memoryKeyCopyLocked(ownerID)
	if key == nil {
		if !found {
			return nil, ErrNotFound
		}
		return nil, nil
	}
	return key, nil
}

func wipeBytes(buf []byte) {
	for index := range buf {
		buf[index] = 0
	}
}
