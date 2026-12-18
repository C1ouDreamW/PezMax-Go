package assistant

import "time"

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

// Profile is the bounded, server-validated user profile from assistant v1.
// Revision is allocated by the server on every successful save.
type Profile struct {
	Major       string         `json:"major"`
	Grade       string         `json:"grade"`
	Subjects    []string       `json:"subjects"`
	Goal        string         `json:"goal"`
	Preferences map[string]any `json:"preferences"`
	Revision    int64          `json:"revision"`
	UpdatedAt   string         `json:"updatedAt"`
}

// Conversation is the public conversation state. It deliberately omits any
// DSH path, session process, or internal introspection identifier.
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

// TurnRequest is the accepted turn submission shape. Text is trimmed and must
// contain between 1 and 2000 Unicode code points.
type TurnRequest struct {
	RequestID   string `json:"requestId"`
	BaseVersion int64  `json:"baseVersion"`
	Text        string `json:"text"`
}

// TurnAccepted is the replayable acceptance result of BeginTurn. Replayed is
// true only when an existing requestId with identical input was queried again.
type TurnAccepted struct {
	RequestID  string        `json:"requestId"`
	Generation int64         `json:"generation"`
	Version    int64         `json:"version"`
	State      string        `json:"state"`
	Replayed   bool          `json:"replayed"`
	Events     []PublicEvent `json:"events,omitempty"`
}

// PublicEvent is the read-only projection exposed to clients. Payload only
// contains the per-kind whitelisted fields; never reasoning/tool arguments.
type PublicEvent struct {
	Seq           int64          `json:"seq"`
	Kind          string         `json:"kind"`
	Payload       map[string]any `json:"payload"`
	SourceEventID string         `json:"sourceEventId"`
	CreatedAt     string         `json:"createdAt"`
}

// EventInput is what a worker supplies to Publish. SourceEventID is the stable
// idempotency key scoped by conversation.
type EventInput struct {
	SourceEventID string         `json:"sourceEventId"`
	Kind          string         `json:"kind"`
	Payload       map[string]any `json:"payload"`
}

// EventPage is the nextAfter cursor response for ListEvents.
type EventPage struct {
	Events    []PublicEvent `json:"events"`
	NextAfter int64         `json:"nextAfter"`
}

// MessagePayload, ProgressPayload, and TurnPayload are the only shape allowed
// through the public event projection.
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

// ModelSettings is the only public model shape. It contains presence flags,
// never the plaintext API key or the master key.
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

// ModelSettingsUpdate carries PUT /model input. APIKey is write-only and never
// appears in ModelSettings or SQL arguments. Remember controls whether an
// encrypted copy may be persisted. Major and Grade are preferences stored in
// the model table, deliberately separate from Profile storage.
type ModelSettingsUpdate struct {
	BaseURL     string `json:"baseUrl"`
	Model       string `json:"model"`
	APIKey      string `json:"apiKey,omitempty"`
	ClearAPIKey bool   `json:"clearApiKey,omitempty"`
	Remember    bool   `json:"remember"`
	Major       string `json:"major,omitempty"`
	Grade       string `json:"grade,omitempty"`
}

// Clock is injectable for deterministic tests; production uses time.Now.
type Clock func() time.Time

func defaultClock() time.Time { return time.Now() }
