package studysync

import (
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxMajorBytes            = 200
	maxGradeValueBytes       = 100
	maxAsOfTermBytes         = 64
	maxCourses               = 100
	maxAttemptsPerCourse     = 50
	maxPreferences           = 200
	maxCourseIDBytes         = 128
	maxCourseNameBytes       = 200
	maxCourseTermBytes       = 64
	maxAttemptIDBytes        = 128
	maxAttemptNoteBytes      = 1000
	maxPreferenceIDBytes     = 128
	maxPreferenceTopicBytes  = 128
	maxPreferenceValueBytes  = 2000
	maxPreferenceScopeBytes  = 128
	maxPreferenceSourceBytes = 500
	maxMemoryMarkdownBytes   = 128 * 1024

	maxSessionTitleBytes     = 200
	maxTurnTextBytes         = 100000
	maxSourceCount           = 20
	maxSourceIDBytes         = 40
	maxSourceTitleBytes      = 300
	maxSourceHrefBytes       = 2048
	maxAttachmentsPerMsg     = 50
	maxArtifactTitleBytes    = 200
	maxArtifactFilenameBytes = 200
	maxRequestBodyBytes      = 2 << 20
	maxSessionsPerUser       = 5000
)

var (
	requestDeviceIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{8,128}$`)
	sourceIDPattern        = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,40}$`)
	memoryIDPattern        = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
	resourceIDPattern      = regexp.MustCompile(`^[0-9]{1,32}$`)
	revisionHexPattern     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	documentIDHexPattern   = regexp.MustCompile(`^[0-9a-f]{32}$`)
	sessionIDPattern       = regexp.MustCompile(`^ses_[0-9a-f]{16,64}$`)
	turnIDPattern          = regexp.MustCompile(`^turn_[0-9a-f]{16,64}$`)
	artifactIDPattern      = regexp.MustCompile(`^art_[0-9a-f]{16,64}$`)
)

func isValidSessionID(id string) bool { return sessionIDPattern.MatchString(id) }
func isValidTurnID(id string) bool    { return turnIDPattern.MatchString(id) }
func isValidArtifactID(id string) bool {
	return artifactIDPattern.MatchString(id)
}

func validBoundedText(value string, maxBytes int) bool {
	if len(value) > maxBytes || !utf8.ValidString(value) {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] == 0 {
			return false
		}
	}
	return true
}

func validRequiredText(value string, maxBytes int) bool {
	return strings.TrimSpace(value) != "" && validBoundedText(value, maxBytes)
}

func validOptionalText(value string, maxBytes int) bool {
	return value == "" || validBoundedText(value, maxBytes)
}

func validRFC3339(value string) bool {
	if value == "" || strings.TrimSpace(value) != value {
		return false
	}
	_, err := time.Parse(time.RFC3339, value)
	return err == nil
}

func validRequestOrDeviceID(value string) bool {
	return requestDeviceIDPattern.MatchString(value)
}

func normalizeMemoryInput(in *memoryInput) (bool, []Course, []Preference) {
	if in.BaseRevision == nil || *in.BaseRevision < 0 {
		return false, nil, nil
	}
	if !validOptionalText(in.Major, maxMajorBytes) {
		return false, nil, nil
	}
	if in.Grade != nil {
		if !validRequiredText(in.Grade.Value, maxGradeValueBytes) ||
			!validRequiredText(in.Grade.AsOfTerm, maxAsOfTermBytes) {
			return false, nil, nil
		}
	}
	if len(in.Courses) > maxCourses || len(in.Preferences) > maxPreferences {
		return false, nil, nil
	}
	seenCourses := make(map[string]struct{}, len(in.Courses))
	courses := make([]Course, 0, len(in.Courses))
	for _, course := range in.Courses {
		if !memoryIDPattern.MatchString(course.ID) || !validRequiredText(course.Name, maxCourseNameBytes) ||
			!validRequiredText(course.Term, maxCourseTermBytes) {
			return false, nil, nil
		}
		if _, dup := seenCourses[course.ID]; dup {
			return false, nil, nil
		}
		seenCourses[course.ID] = struct{}{}
		switch course.Status {
		case "active", "done", "retake", "archived":
		default:
			return false, nil, nil
		}
		if course.ExamAt != "" && !validRFC3339(course.ExamAt) {
			return false, nil, nil
		}
		if len(course.Attempts) > maxAttemptsPerCourse {
			return false, nil, nil
		}
		seenAttempts := make(map[string]struct{}, len(course.Attempts))
		attempts := make([]Attempt, 0, len(course.Attempts))
		for _, attempt := range course.Attempts {
			if !memoryIDPattern.MatchString(attempt.ID) || !validOptionalText(attempt.Note, maxAttemptNoteBytes) {
				return false, nil, nil
			}
			if _, dup := seenAttempts[attempt.ID]; dup {
				return false, nil, nil
			}
			seenAttempts[attempt.ID] = struct{}{}
			switch attempt.Kind {
			case "regular", "retake":
			default:
				return false, nil, nil
			}
			switch attempt.Status {
			case "planned", "pending", "done", "unknown":
			default:
				return false, nil, nil
			}
			if attempt.ExamAt != "" && !validRFC3339(attempt.ExamAt) {
				return false, nil, nil
			}
			attempts = append(attempts, attempt)
		}
		course.Attempts = attempts
		courses = append(courses, course)
	}
	seenPrefs := make(map[string]struct{}, len(in.Preferences))
	prefs := make([]Preference, 0, len(in.Preferences))
	for _, pref := range in.Preferences {
		if !memoryIDPattern.MatchString(pref.ID) || !validOptionalText(pref.Topic, maxPreferenceTopicBytes) ||
			!validRequiredText(pref.Value, maxPreferenceValueBytes) ||
			!validOptionalText(pref.Scope, maxPreferenceScopeBytes) ||
			!validOptionalText(pref.Source, maxPreferenceSourceBytes) {
			return false, nil, nil
		}
		if pref.Topic == "" || strings.TrimSpace(pref.Topic) == "" {
			return false, nil, nil
		}
		if _, dup := seenPrefs[pref.ID]; dup {
			return false, nil, nil
		}
		seenPrefs[pref.ID] = struct{}{}
		prefs = append(prefs, pref)
	}
	return true, courses, prefs
}

func validateSources(in []Source) ([]Source, bool) {
	if len(in) > maxSourceCount {
		return nil, false
	}
	out := make([]Source, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, src := range in {
		if !sourceIDPattern.MatchString(src.ID) {
			return nil, false
		}
		if _, dup := seen[src.ID]; dup {
			return nil, false
		}
		seen[src.ID] = struct{}{}
		if !validRequiredText(src.Title, maxSourceTitleBytes) {
			return nil, false
		}
		switch src.Kind {
		case "web":
			if src.Href == "" {
				return nil, false
			}
		case "catalog_file", "catalog_ebook":
			if src.Href != "" && !validSourceHref(src.Href) {
				return nil, false
			}
			if !resourceIDPattern.MatchString(src.ResourceID) {
				return nil, false
			}
		case "knowledge":
			if src.Href != "" && !validSourceHref(src.Href) {
				return nil, false
			}
			if !documentIDHexPattern.MatchString(src.DocumentID) {
				return nil, false
			}
		default:
			return nil, false
		}
		if src.Href != "" && !validSourceHref(src.Href) {
			return nil, false
		}
		if src.ResourceID != "" && !resourceIDPattern.MatchString(src.ResourceID) {
			return nil, false
		}
		if src.Revision != "" && !revisionHexPattern.MatchString(src.Revision) {
			return nil, false
		}
		if src.DocumentID != "" && !documentIDHexPattern.MatchString(src.DocumentID) {
			return nil, false
		}
		if src.Location != nil && (*src.Location < 0 || *src.Location > 1<<30) {
			return nil, false
		}
		copySrc := src
		if src.Location != nil {
			loc := *src.Location
			copySrc.Location = &loc
		}
		out = append(out, copySrc)
	}
	return out, true
}

func validSourceHref(href string) bool {
	if href == "" || len(href) > maxSourceHrefBytes || !utf8.ValidString(href) {
		return false
	}
	for _, r := range href {
		if r <= 0x20 || r == 0x7f {
			return false
		}
	}
	if strings.Contains(href, "\\") {
		return false
	}
	parsed, err := url.Parse(href)
	if err != nil || parsed.Opaque != "" || parsed.User != nil {
		return false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	if parsed.Host == "" || parsed.Hostname() == "" {
		return false
	}
	if parsed.RawQuery != "" {
		lowerQuery := strings.ToLower(parsed.RawQuery)
		for _, marker := range []string{"bearer", "access_token", "api_key", "apikey", "token=", "secret=", "auth="} {
			if strings.Contains(lowerQuery, marker) {
				return false
			}
		}
		query, qerr := url.ParseQuery(parsed.RawQuery)
		if qerr != nil {
			return false
		}
		for key, values := range query {
			lowerKey := strings.ToLower(key)
			for _, banned := range []string{"token", "access_token", "api_key", "apikey", "key", "bearer", "secret", "password", "sig", "signature", "authorization"} {
				if lowerKey == banned {
					return false
				}
			}
			for _, value := range values {
				if strings.Contains(strings.ToLower(value), "bearer ") {
					return false
				}
			}
		}
	}
	return true
}

func validateAttachmentIDs(in []string) ([]string, bool) {
	if len(in) > maxAttachmentsPerMsg {
		return nil, false
	}
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, id := range in {
		if !isValidArtifactID(id) {
			return nil, false
		}
		if _, dup := seen[id]; dup {
			return nil, false
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, true
}

func normalizeMessageArrays(msg *Message) {
	if msg.Sources == nil {
		msg.Sources = []Source{}
	}
	if msg.Attachments == nil {
		msg.Attachments = []ArtifactMetadata{}
	}
}

func normalizeSessionArrays(s *Session) {
	if s.Messages == nil {
		s.Messages = []Message{}
	}
	if s.Turns == nil {
		s.Turns = []Turn{}
	}
	for i := range s.Messages {
		normalizeMessageArrays(&s.Messages[i])
	}
}

func normalizeMemoryDoc(doc *MemoryDocument) {
	if doc.Courses == nil {
		doc.Courses = []Course{}
	}
	for i := range doc.Courses {
		if doc.Courses[i].Attempts == nil {
			doc.Courses[i].Attempts = []Attempt{}
		}
	}
	if doc.Preferences == nil {
		doc.Preferences = []Preference{}
	}
}
