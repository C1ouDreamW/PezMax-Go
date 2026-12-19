// Package assistant preserves the production HTTP adapter's type and helper
// imports while PezMax-Agent owns the single persistence/runtime implementation.
package assistant

import (
	"github.com/GoAdminGroup/go-admin/modules/db"
	agent "github.com/PezMax/PezMax-Go/PezMax-Agent/assistant"
)

type (
	Store                 = agent.Store
	Connection            = agent.Connection
	Option                = agent.Option
	Clock                 = agent.Clock
	Profile               = agent.Profile
	Conversation          = agent.Conversation
	TurnRequest           = agent.TurnRequest
	TurnAccepted          = agent.TurnAccepted
	PublicEvent           = agent.PublicEvent
	EventInput            = agent.EventInput
	EventPage             = agent.EventPage
	MessagePayload        = agent.MessagePayload
	ProgressPayload       = agent.ProgressPayload
	TurnPayload           = agent.TurnPayload
	ModelSettings         = agent.ModelSettings
	ModelSettingsUpdate   = agent.ModelSettingsUpdate
	WorkerModel           = agent.WorkerModel
	SubjectManageRequest  = agent.SubjectManageRequest
	SubjectManageResponse = agent.SubjectManageResponse
)

var (
	ErrModelRequired             = agent.ErrModelRequired
	ErrNotFound                  = agent.ErrNotFound
	ErrInvalidInput              = agent.ErrInvalidInput
	ErrBusy                      = agent.ErrBusy
	ErrStale                     = agent.ErrStale
	ErrRequestReused             = agent.ErrRequestReused
	ErrEventReused               = agent.ErrEventReused
	ErrArchived                  = agent.ErrArchived
	ErrNoActiveTurn              = agent.ErrNoActiveTurn
	ErrInvalidProfile            = agent.ErrInvalidProfile
	ErrInvalidEvent              = agent.ErrInvalidEvent
	ErrInvalidModelURL           = agent.ErrInvalidModelURL
	ErrInvalidModel              = agent.ErrInvalidModel
	ErrMasterKeyMissing          = agent.ErrMasterKeyMissing
	ErrMasterKeyInvalid          = agent.ErrMasterKeyInvalid
	ErrMasterKeyMismatch         = agent.ErrMasterKeyMismatch
	NewStore                     = agent.NewStore
	WithAllowLoopback            = agent.WithAllowLoopback
	WithClock                    = agent.WithClock
	WithRandom                   = agent.WithRandom
	EnsureSchema                 = agent.EnsureSchema
	SchemaStatements             = agent.SchemaStatements
	ValidateProfile              = agent.ValidateProfile
	AllowedPreferenceKeys        = agent.AllowedPreferenceKeys
	ValidateModelBaseURL         = agent.ValidateModelBaseURL
	ValidateSubjectManageRequest = agent.ValidateSubjectManageRequest
	ProjectPublicEvent           = agent.ProjectPublicEvent
	ErrorCode                    = agent.ErrorCode
)

const (
	ConversationStateIdle     = agent.ConversationStateIdle
	ConversationStateRunning  = agent.ConversationStateRunning
	ConversationStateArchived = agent.ConversationStateArchived
	EventKindMessage          = agent.EventKindMessage
	EventKindProgress         = agent.EventKindProgress
	EventKindTurn             = agent.EventKindTurn
	TurnStateAccepted         = agent.TurnStateAccepted
	TurnStateCompleted        = agent.TurnStateCompleted
	TurnStateFailed           = agent.TurnStateFailed
	TurnStateStopped          = agent.TurnStateStopped
	DefaultConversationTitle  = agent.DefaultConversationTitle
	GlobalWorkspace           = agent.GlobalWorkspace
	SubjectActionList         = agent.SubjectActionList
	SubjectActionCreate       = agent.SubjectActionCreate
	SubjectActionRename       = agent.SubjectActionRename
	SubjectActionDelete       = agent.SubjectActionDelete
	SubjectActionReorder      = agent.SubjectActionReorder
	SubjectActionMove         = agent.SubjectActionMove
	SubjectPositionBefore     = agent.SubjectPositionBefore
	SubjectPositionAfter      = agent.SubjectPositionAfter
	CodeBusy                  = agent.CodeBusy
	CodeStale                 = agent.CodeStale
	CodeRequestReused         = agent.CodeRequestReused
	CodeNotFound              = agent.CodeNotFound
	CodeInvalidInput          = agent.CodeInvalidInput
	CodeArchived              = agent.CodeArchived
	CodeEventReused           = agent.CodeEventReused
	CodeInvalidModelURL       = agent.CodeInvalidModelURL
	CodeMasterKey             = agent.CodeMasterKey
	CodeModelRequired         = agent.CodeModelRequired
	MasterKeyEnv              = agent.MasterKeyEnv
	LegacyMasterKeyEnv        = agent.LegacyMasterKeyEnv
	MasterKeyHexLength        = agent.MasterKeyHexLength
	DefaultEventLimit         = agent.DefaultEventLimit
	MaxEventLimit             = agent.MaxEventLimit
	MaxMessageRunes           = agent.MaxMessageRunes
	MaxLabelRunes             = agent.MaxLabelRunes
	MaxTitleRunes             = agent.MaxTitleRunes
	MaxRequestIDBytes         = agent.MaxRequestIDBytes
	MaxSourceIDBytes          = agent.MaxSourceIDBytes
	MaxMajorRunes             = agent.MaxMajorRunes
	MaxGradeRunes             = agent.MaxGradeRunes
	MaxGoalRunes              = agent.MaxGoalRunes
	MaxSubjectsCount          = agent.MaxSubjectsCount
	MaxSubjectRunes           = agent.MaxSubjectRunes
	MaxPreferenceFields       = agent.MaxPreferenceFields
)

// Static proof that the existing GoAdmin interface satisfies Agent's narrower
// storage seam. No production SQL store or schema bootstrap is reimplemented.
var _ agent.Connection = db.Connection(nil)
