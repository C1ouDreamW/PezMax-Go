package assistant

import "time"

// Public API types are unchanged for the Desktop client. Issuer, subject, the
// internal owner key, and DSH paths are deliberately not exposed by these types.
const (
	ConversationStateIdle     = "idle"
	ConversationStateRunning  = "running"
	ConversationStateArchived = "archived"

	EventKindMessage  = "message"
	EventKindProgress = "progress"
	EventKindTurn     = "turn"

	TurnStateAccepted  = "accepted"
	TurnStateCompleted = "completed"
	TurnStateFailed    = "failed"
	TurnStateStopped   = "stopped"

	DefaultConversationTitle = "新会话"
	GlobalWorkspace          = "global"
)

type Profile struct {
	Major       string         `json:"major"`
	Grade       string         `json:"grade"`
	Subjects    []string       `json:"subjects"`
	Goal        string         `json:"goal"`
	Preferences map[string]any `json:"preferences"`
	Revision    int64          `json:"revision"`
	UpdatedAt   string         `json:"updatedAt"`
}

type Conversation struct {
	ID              string `json:"id"`
	Title           string `json:"title"`
	Workspace       string `json:"workspace"`
	State           string `json:"state"`
	Version         int64  `json:"version"`
	Generation      int64  `json:"generation"`
	LastSeq         int64  `json:"lastSeq"`
	ActiveRequestID string `json:"activeRequestId,omitempty"`
	UpdatedAt       string `json:"updatedAt"`
}

type TurnRequest struct {
	RequestID   string `json:"requestId"`
	BaseVersion int64  `json:"baseVersion"`
	Text        string `json:"text"`
}

type TurnAccepted struct {
	RequestID  string        `json:"requestId"`
	Generation int64         `json:"generation"`
	Version    int64         `json:"version"`
	State      string        `json:"state"`
	Replayed   bool          `json:"replayed"`
	Events     []PublicEvent `json:"events,omitempty"`
}

type PublicEvent struct {
	Seq           int64          `json:"seq"`
	Kind          string         `json:"kind"`
	Payload       map[string]any `json:"payload"`
	SourceEventID string         `json:"sourceEventId"`
	CreatedAt     string         `json:"createdAt"`
}

type EventInput struct {
	SourceEventID string         `json:"sourceEventId"`
	Kind          string         `json:"kind"`
	Payload       map[string]any `json:"payload"`
}

type EventPage struct {
	Events    []PublicEvent `json:"events"`
	NextAfter int64         `json:"nextAfter"`
}

type MessagePayload struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

type ProgressPayload struct {
	Code  string `json:"code"`
	Label string `json:"label"`
	State string `json:"state"`
}

type TurnPayload struct {
	RequestID  string `json:"requestId"`
	Generation int64  `json:"generation"`
	State      string `json:"state"`
}

// ModelSettings only exposes presence flags. API keys are write-only, stored
// by the assistant service, never by the production library's business tables.
type ModelSettings struct {
	BaseURL   string `json:"baseUrl"`
	Model     string `json:"model"`
	HasAPIKey bool   `json:"hasApiKey"`
	APIKeySet bool   `json:"apiKeySet"`
	Remember  bool   `json:"remember"`
	Major     string `json:"major"`
	Grade     string `json:"grade"`
	UpdatedAt string `json:"updatedAt"`
}

type ModelSettingsUpdate struct {
	BaseURL     string `json:"baseUrl"`
	Model       string `json:"model"`
	APIKey      string `json:"apiKey,omitempty"`
	ClearAPIKey bool   `json:"clearApiKey,omitempty"`
	Remember    bool   `json:"remember"`
	Major       string `json:"major,omitempty"`
	Grade       string `json:"grade,omitempty"`
}

type Clock func() time.Time

func defaultClock() Clock { return time.Now }
