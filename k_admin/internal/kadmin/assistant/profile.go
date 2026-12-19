package assistant

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	MaxMajorRunes       = 80
	MaxGradeRunes       = 40
	MaxGoalRunes        = 500
	MaxSubjectsCount    = 12
	MaxSubjectRunes     = 64
	MaxPreferenceFields = 8
)

// AllowedSubjects offers common UI suggestions. These are not a closed enum:
// university programs need their real course names, bounded as scalar labels.
var AllowedSubjects = []string{
	"语文", "数学", "英语", "物理", "化学", "生物", "历史", "地理", "政治", "科学",
	"信息技术", "高数", "线性代数", "概率论", "考研数学", "考研英语", "考研政治", "专业课",
	"math", "chinese", "english", "physics", "chemistry", "biology", "history",
	"geography", "politics", "science", "computer", "other", "general",
}

// preferenceLimits is the server-side whitelist for Profile.Preferences.
// Keys outside this table are rejected; values are bounded scalars only.
var preferenceLimits = map[string]int{
	"language":         16,
	"answerStyle":      32,
	"explanationDepth": 32,
	"citationStyle":    32,
	"showSteps":        8,
	"examYear":         8,
	"targetScore":      8,
	"summaryLength":    16,
}

// AllowedPreferenceKeys returns the preference whitelist in stable order.
func AllowedPreferenceKeys() []string {
	keys := make([]string, 0, len(preferenceLimits))
	for key := range preferenceLimits {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// ValidateProfile normalizes and validates the bounded profile fields. It
// does not allocate a revision; callers persist and return the server value.
func ValidateProfile(profile Profile) (Profile, error) {
	normalized := Profile{
		Major:       strings.TrimSpace(profile.Major),
		Grade:       strings.TrimSpace(profile.Grade),
		Subjects:    []string{},
		Goal:        strings.TrimSpace(profile.Goal),
		Preferences: map[string]any{},
	}
	if err := validateBoundedText(normalized.Major, MaxMajorRunes, "major"); err != nil {
		return Profile{}, err
	}
	if err := validateBoundedText(normalized.Grade, MaxGradeRunes, "grade"); err != nil {
		return Profile{}, err
	}
	if runeCount(normalized.Goal) > MaxGoalRunes {
		return Profile{}, fmt.Errorf("%w: goal exceeds %d characters", ErrInvalidProfile, MaxGoalRunes)
	}
	if !utf8.ValidString(normalized.Goal) || hasControlCharacters(normalized.Goal) {
		return Profile{}, fmt.Errorf("%w: goal is invalid", ErrInvalidProfile)
	}

	if len(profile.Subjects) > MaxSubjectsCount {
		return Profile{}, fmt.Errorf("%w: too many subjects", ErrInvalidProfile)
	}
	seenSubjects := make(map[string]struct{}, len(profile.Subjects))
	for _, raw := range profile.Subjects {
		subject, subjectErr := validateSubjectName(raw)
		if subjectErr != nil {
			return Profile{}, fmt.Errorf("%w: %v", ErrInvalidProfile, subjectErr)
		}
		if _, duplicate := seenSubjects[subject]; duplicate {
			return Profile{}, fmt.Errorf("%w: duplicate subject", ErrInvalidProfile)
		}
		seenSubjects[subject] = struct{}{}
		normalized.Subjects = append(normalized.Subjects, subject)
	}

	if len(profile.Preferences) > MaxPreferenceFields {
		return Profile{}, fmt.Errorf("%w: too many preference fields", ErrInvalidProfile)
	}
	for key, raw := range profile.Preferences {
		limit, ok := preferenceLimits[key]
		if !ok {
			return Profile{}, fmt.Errorf("%w: preference key is not in whitelist", ErrInvalidProfile)
		}
		value, err := normalizePreferenceValue(raw, limit)
		if err != nil {
			return Profile{}, err
		}
		normalized.Preferences[key] = value
	}
	return normalized, nil
}

func validateBoundedText(value string, maxRunes int, field string) error {
	if utf8.ValidString(value) == false {
		return fmt.Errorf("%w: %s is not valid UTF-8", ErrInvalidProfile, field)
	}
	if runeCount(value) > maxRunes {
		return fmt.Errorf("%w: %s exceeds %d characters", ErrInvalidProfile, field, maxRunes)
	}
	if hasControlCharacters(value) {
		return fmt.Errorf("%w: %s contains control characters", ErrInvalidProfile, field)
	}
	return nil
}

func normalizePreferenceValue(raw any, maxRunes int) (any, error) {
	switch typed := raw.(type) {
	case string:
		value := strings.TrimSpace(typed)
		if value == "" || !utf8.ValidString(value) || hasControlCharacters(value) || runeCount(value) > maxRunes {
			return nil, fmt.Errorf("%w: invalid preference value", ErrInvalidProfile)
		}
		return value, nil
	case bool:
		return typed, nil
	case int:
		return int64(typed), validatePreferenceNumber(float64(typed))
	case int8:
		return int64(typed), validatePreferenceNumber(float64(typed))
	case int16:
		return int64(typed), validatePreferenceNumber(float64(typed))
	case int32:
		return int64(typed), validatePreferenceNumber(float64(typed))
	case int64:
		return typed, validatePreferenceNumber(float64(typed))
	case uint:
		if uint64(typed) > (1<<63 - 1) {
			return nil, fmt.Errorf("%w: invalid preference number", ErrInvalidProfile)
		}
		return int64(typed), validatePreferenceNumber(float64(typed))
	case uint64:
		if typed > (1<<63 - 1) {
			return nil, fmt.Errorf("%w: invalid preference number", ErrInvalidProfile)
		}
		return int64(typed), validatePreferenceNumber(float64(typed))
	case float64:
		if err := validatePreferenceNumber(typed); err != nil {
			return nil, err
		}
		if typed == math.Trunc(typed) {
			return int64(typed), nil
		}
		return typed, nil
	case json.Number:
		if integer, err := typed.Int64(); err == nil {
			if err := validatePreferenceNumber(float64(integer)); err != nil {
				return nil, err
			}
			return integer, nil
		}
		floating, err := typed.Float64()
		if err != nil {
			return nil, fmt.Errorf("%w: invalid preference number", ErrInvalidProfile)
		}
		if err := validatePreferenceNumber(floating); err != nil {
			return nil, err
		}
		return floating, nil
	default:
		return nil, fmt.Errorf("%w: preference values must be bounded scalars", ErrInvalidProfile)
	}
}

func validatePreferenceNumber(value float64) error {
	if math.IsNaN(value) || math.IsInf(value, 0) || math.Abs(value) > 1_000_000 {
		return fmt.Errorf("%w: invalid preference number", ErrInvalidProfile)
	}
	return nil
}

// GetProfile reads only the current owner's row. A missing row returns an
// empty default profile with revision 0 rather than another user's data.
func (s *Store) GetProfile(ownerID int64) (Profile, error) {
	if ownerID <= 0 {
		return Profile{}, fmt.Errorf("%w: owner is required", ErrInvalidInput)
	}
	rows, err := s.conn.Query(`SELECT major, grade, subjects, goal, preferences, revision, updated_at
		FROM ptmj_assistant_profile WHERE user_id = ?`, ownerID)
	if err != nil {
		return Profile{}, fmt.Errorf("get assistant profile: %w", err)
	}
	if len(rows) == 0 {
		return emptyProfile(), nil
	}
	return decodeProfileRow(rows[0])
}

func emptyProfile() Profile {
	return Profile{Subjects: []string{}, Preferences: map[string]any{}, Revision: 0}
}

func decodeProfileRow(row map[string]any) (Profile, error) {
	// Legacy rows may contain data that predates a stricter subject validator;
	// reads keep returning exactly what is stored so callers can inspect it,
	// while every write goes through the bounded mutation paths below.
	profile := Profile{
		Major:       scanString(row, "major"),
		Grade:       scanString(row, "grade"),
		Subjects:    []string{},
		Goal:        scanString(row, "goal"),
		Preferences: map[string]any{},
		Revision:    scanInt64(row, "revision"),
		UpdatedAt:   scanString(row, "updated_at"),
	}
	if rawSubjects := scanNullableString(row, "subjects"); rawSubjects != "" {
		if err := json.Unmarshal([]byte(rawSubjects), &profile.Subjects); err != nil {
			return Profile{}, fmt.Errorf("decode assistant profile subjects: %w", err)
		}
		if profile.Subjects == nil {
			profile.Subjects = []string{}
		}
	}
	if rawPreferences := scanNullableString(row, "preferences"); rawPreferences != "" {
		if err := json.Unmarshal([]byte(rawPreferences), &profile.Preferences); err != nil {
			return Profile{}, fmt.Errorf("decode assistant profile preferences: %w", err)
		}
		if profile.Preferences == nil {
			profile.Preferences = map[string]any{}
		}
	}
	return profile, nil
}

// SaveProfile validates and persists the owner's profile, incrementing the
// server-managed revision on every successful write.
func (s *Store) SaveProfile(ownerID int64, profile Profile) (Profile, error) {
	if ownerID <= 0 {
		return Profile{}, fmt.Errorf("%w: owner is required", ErrInvalidInput)
	}
	normalized, err := ValidateProfile(profile)
	if err != nil {
		return Profile{}, err
	}
	subjectsJSON, err := encodeJSON(normalized.Subjects)
	if err != nil {
		return Profile{}, fmt.Errorf("encode assistant profile subjects: %w", err)
	}
	preferencesJSON, err := encodeJSON(normalized.Preferences)
	if err != nil {
		return Profile{}, fmt.Errorf("encode assistant profile preferences: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	rows, err := s.conn.Query(`SELECT revision FROM ptmj_assistant_profile WHERE user_id = ?`, ownerID)
	if err != nil {
		return Profile{}, fmt.Errorf("read assistant profile revision: %w", err)
	}
	revision := int64(1)
	if len(rows) > 0 {
		currentRevision := scanInt64(rows[0], "revision")
		revision = currentRevision + 1
		result, updateErr := s.conn.Exec(`UPDATE ptmj_assistant_profile SET
			major = ?, grade = ?, subjects = ?, goal = ?, preferences = ?,
			revision = revision + 1, updated_at = CURRENT_TIMESTAMP
			WHERE user_id = ?`,
			normalized.Major, normalized.Grade, subjectsJSON, normalized.Goal, preferencesJSON, ownerID)
		if updateErr != nil {
			return Profile{}, fmt.Errorf("update assistant profile: %w", updateErr)
		}
		affected, affectedErr := result.RowsAffected()
		if affectedErr != nil {
			return Profile{}, fmt.Errorf("assistant profile rows affected: %w", affectedErr)
		}
		if affected == 0 {
			return Profile{}, ErrNotFound
		}
	} else {
		if _, insertErr := s.conn.Exec(`INSERT INTO ptmj_assistant_profile
			(user_id, major, grade, subjects, goal, preferences, revision, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, 1, CURRENT_TIMESTAMP)`,
			ownerID, normalized.Major, normalized.Grade, subjectsJSON, normalized.Goal, preferencesJSON); insertErr != nil {
			return Profile{}, fmt.Errorf("insert assistant profile: %w", insertErr)
		}
	}
	normalized.Revision = revision
	normalized.UpdatedAt = s.nowString()
	return normalized, nil
}
