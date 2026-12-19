package studysync

// MemoryDocument is the management projection for a user's study memory.
// Legacy structured records are rendered into memory.md on save. New free-form
// memory uses Format="markdown": memory.md is the authoritative content and
// memory.json stores only metadata (Markdown is never duplicated into JSON).
type MemoryDocument struct {
	Enabled     bool         `json:"enabled"`
	Revision    int64        `json:"revision"`
	UpdatedAt   string       `json:"updatedAt"`
	Major       string       `json:"major"`
	Grade       *Grade       `json:"grade"`
	Courses     []Course     `json:"courses"`
	Preferences []Preference `json:"preferences"`
	Format      string       `json:"format,omitempty"`
	Markdown    *string      `json:"markdown,omitempty"`
}

type Grade struct {
	Value    string `json:"value"`
	AsOfTerm string `json:"asOfTerm"`
}

type Course struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Term     string    `json:"term"`
	Status   string    `json:"status"`
	ExamAt   string    `json:"examAt,omitempty"`
	Attempts []Attempt `json:"attempts"`
}

type Attempt struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Status string `json:"status"`
	ExamAt string `json:"examAt,omitempty"`
	Note   string `json:"note,omitempty"`
}

type Preference struct {
	ID     string `json:"id"`
	Topic  string `json:"topic"`
	Value  string `json:"value"`
	Scope  string `json:"scope,omitempty"`
	Source string `json:"source,omitempty"`
}

// memoryInput is the strict wire shape for PUT /memory and POST /memory/remember.
// enabled/revision/updatedAt are deliberately absent so DisallowUnknownFields
// rejects any attempt to smuggle them into a content update.
type memoryInput struct {
	BaseRevision *int64       `json:"baseRevision"`
	Major        string       `json:"major"`
	Grade        *Grade       `json:"grade"`
	Courses      []Course     `json:"courses"`
	Preferences  []Preference `json:"preferences"`
}

// Free-form memory grows through plain Markdown so future preference types
// (study habits, explanation style, goals, tools, etc.) need no schema change.
type memoryMarkdownInput struct {
	BaseRevision *int64  `json:"baseRevision"`
	Markdown     *string `json:"markdown"`
}

type turnRewriteInput struct {
	RequestID string  `json:"requestId"`
	DeviceID  string  `json:"deviceId"`
	Text      *string `json:"text"`
}

type enabledInput struct {
	Enabled      *bool  `json:"enabled"`
	BaseRevision *int64 `json:"baseRevision"`
}

type memoryContextDisabled struct {
	Enabled  bool  `json:"enabled"`
	Revision int64 `json:"revision"`
}

type memoryContextEnabled struct {
	Enabled  bool           `json:"enabled"`
	Revision int64          `json:"revision"`
	Memory   MemoryDocument `json:"memory"`
	Markdown string         `json:"markdown"`
}

// Source is the synced evidence metadata attached to an assistant message.
// It never contains document bodies, quotes, tool arguments or credentials.
type Source struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	Title      string `json:"title"`
	Href       string `json:"href,omitempty"`
	ResourceID string `json:"resourceId,omitempty"`
	Revision   string `json:"revision,omitempty"`
	DocumentID string `json:"documentId,omitempty"`
	Location   *int   `json:"location,omitempty"`
}

type Message struct {
	ID          string             `json:"id"`
	Seq         int64              `json:"seq"`
	Role        string             `json:"role"`
	Text        string             `json:"text"`
	TurnID      string             `json:"turnId"`
	CreatedAt   string             `json:"createdAt"`
	Sources     []Source           `json:"sources"`
	Attachments []ArtifactMetadata `json:"attachments"`
}

type Turn struct {
	ID                 string  `json:"id"`
	RequestID          string  `json:"requestId"`
	OriginDeviceID     string  `json:"originDeviceId"`
	State              string  `json:"state"`
	Generation         int64   `json:"generation"`
	UserMessageID      string  `json:"userMessageId"`
	AssistantMessageID string  `json:"assistantMessageId"`
	CreatedAt          string  `json:"createdAt"`
	StartedAt          *string `json:"startedAt"`
	FinishedAt         *string `json:"finishedAt"`
}

type Session struct {
	ID           string    `json:"id"`
	Title        string    `json:"title"`
	Version      int64     `json:"version"`
	CreatedAt    string    `json:"createdAt"`
	UpdatedAt    string    `json:"updatedAt"`
	ActiveTurnID string    `json:"activeTurnId"`
	Messages     []Message `json:"messages"`
	Turns        []Turn    `json:"turns"`
}

type SessionSummary struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Version      int64  `json:"version"`
	CreatedAt    string `json:"createdAt"`
	UpdatedAt    string `json:"updatedAt"`
	ActiveTurnID string `json:"activeTurnId"`
	ActiveTurn   *Turn  `json:"activeTurn"`
	MessageCount int    `json:"messageCount"`
	TurnCount    int    `json:"turnCount"`
}

type sessionListResponse struct {
	Sessions []SessionSummary `json:"sessions"`
}

type sessionCreateInput struct {
	Title *string `json:"title"`
}

type sessionRenameInput struct {
	Title *string `json:"title"`
}

type sessionOrderInput struct {
	IDs []string `json:"ids"`
}

type sessionOrderFile struct {
	IDs []string `json:"ids"`
}

type turnCreateInput struct {
	RequestID string `json:"requestId"`
	DeviceID  string `json:"deviceId"`
	Text      string `json:"text"`
}

type takeoverInput struct {
	RequestID string `json:"requestId"`
	DeviceID  string `json:"deviceId"`
	Text      string `json:"text"`
}

type turnStartInput struct {
	DeviceID   string `json:"deviceId"`
	Generation *int64 `json:"generation"`
}

type turnFinishInput struct {
	DeviceID    string   `json:"deviceId"`
	Generation  *int64   `json:"generation"`
	State       string   `json:"state"`
	Text        *string  `json:"text"`
	Sources     []Source `json:"sources"`
	Attachments []string `json:"attachments"`
}

type turnStopInput struct {
	DeviceID   string `json:"deviceId"`
	Generation *int64 `json:"generation"`
}

type turnResponse struct {
	Turn    Turn  `json:"turn"`
	Version int64 `json:"version"`
}

type turnAcceptedResponse struct {
	Turn     Turn  `json:"turn"`
	Replayed bool  `json:"replayed"`
	Version  int64 `json:"version"`
}

// ArtifactMetadata is both the upload response and the sidecar stored next to
// the opaque binary file. It never includes a filesystem path.
type ArtifactMetadata struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Filename  string `json:"filename"`
	MediaType string `json:"mediaType"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	CreatedAt string `json:"createdAt"`
}
