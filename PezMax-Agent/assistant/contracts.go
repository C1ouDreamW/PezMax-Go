package assistant

import "context"

// Identity is obtained from the configured platform's authenticated user-info
// endpoint. Issuer and Subject are internal facts, not values supplied by the
// model or accepted from request headers. The actor's bearer is not retained in
// the principal or in API responses.
type Identity struct {
	Issuer  string
	Subject string
}

type IdentityResolver interface {
	Resolve(context.Context, string) (Identity, error)
}

// OwnerMapper allocates a stable internal owner ID in the assistant's private
// database. This keeps equal platform numeric IDs on different issuers separate.
type OwnerMapper interface {
	EnsureOwner(context.Context, Identity) (int64, error)
}

// Backend is the public, versioned assistant contract shared by the standalone
// service and the optional thin production reverse-proxy adapter.
type Backend interface {
	GetProfile(int64) (Profile, error)
	SaveProfile(int64, Profile) (Profile, error)
	GetModel(int64) (ModelSettings, error)
	SaveModel(int64, ModelSettingsUpdate) (ModelSettings, error)
	CreateConversation(int64, string, ...string) (Conversation, error)
	ListConversations(int64) ([]Conversation, error)
	GetConversation(int64, string) (Conversation, error)
	RenameConversation(int64, string, string) (Conversation, error)
	UpdateConversation(int64, string, string, string) (Conversation, error)
	ArchiveConversation(int64, string) (Conversation, error)
	ListEvents(int64, string, int64, int) (EventPage, error)
	BeginTurn(int64, string, TurnRequest) (TurnAccepted, error)
	FinishTurn(int64, string, string, int64, string) (PublicEvent, error)
	Stop(int64, string, string, int64) (PublicEvent, error)
}

type SubjectBackend interface {
	ManageSubjects(int64, SubjectManageRequest) (SubjectManageResponse, error)
}

type Runner interface {
	Start(ownerID int64, conversationID string, accepted TurnAccepted, text, platformToken string) error
	Stop(ownerID int64, conversationID string, generation int64) error
	Ready() bool
}
