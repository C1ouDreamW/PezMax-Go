package assistant

import "errors"

// Sentinel errors preserve the stable v1 client identifiers without coupling
// this package to HTTP handlers or the kadmin package.
var (
	ErrModelRequired     = errors.New("assistant: model configuration is required")
	ErrNotFound          = errors.New("assistant: resource not found")
	ErrInvalidInput      = errors.New("assistant: invalid input")
	ErrBusy              = errors.New("assistant: conversation busy")
	ErrStale             = errors.New("assistant: stale version or generation")
	ErrRequestReused     = errors.New("assistant: request id reused with different input")
	ErrEventReused       = errors.New("assistant: source event id reused with different payload")
	ErrArchived          = errors.New("assistant: conversation archived")
	ErrNoActiveTurn      = errors.New("assistant: no matching active turn")
	ErrInvalidProfile    = errors.New("assistant: invalid profile")
	ErrInvalidEvent      = errors.New("assistant: invalid public event")
	ErrInvalidModelURL   = errors.New("assistant: invalid model base url")
	ErrInvalidModel      = errors.New("assistant: invalid model settings")
	ErrMasterKeyMissing  = errors.New("assistant: model master key is not configured")
	ErrMasterKeyInvalid  = errors.New("assistant: model master key is invalid")
	ErrMasterKeyMismatch = errors.New("assistant: stored model key cannot be decrypted")
)

const (
	CodeBusy            = "ASSISTANT_BUSY"
	CodeStale           = "ASSISTANT_STALE"
	CodeRequestReused   = "ASSISTANT_REQUEST_REUSED"
	CodeNotFound        = "ASSISTANT_NOT_FOUND"
	CodeInvalidInput    = "ASSISTANT_INVALID_INPUT"
	CodeArchived        = "ASSISTANT_ARCHIVED"
	CodeEventReused     = "ASSISTANT_EVENT_REUSED"
	CodeInvalidModelURL = "ASSISTANT_INVALID_MODEL_URL"
	// CodeMasterKey is the stable public identifier consumed by the desktop
	// StudyAssistant error map. Keep it aligned with that caller; it names the
	// configuration error, never the secret value or env variable spelling.
	CodeMasterKey       = "ASSISTANT_MASTER_KEY"
	CodeModelRequired   = "ASSISTANT_MODEL_REQUIRED"
)

// ErrorCode maps package errors to the stable identifiers callers translate
// into HTTP status responses. It never inspects or exposes secret values.
func ErrorCode(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrBusy):
		return CodeBusy
	case errors.Is(err, ErrStale), errors.Is(err, ErrNoActiveTurn):
		return CodeStale
	case errors.Is(err, ErrRequestReused):
		return CodeRequestReused
	case errors.Is(err, ErrEventReused):
		return CodeEventReused
	case errors.Is(err, ErrModelRequired):
		return CodeModelRequired
	case errors.Is(err, ErrArchived):
		return CodeArchived
	case errors.Is(err, ErrNotFound):
		return CodeNotFound
	case errors.Is(err, ErrInvalidModelURL):
		return CodeInvalidModelURL
	case errors.Is(err, ErrMasterKeyMissing), errors.Is(err, ErrMasterKeyInvalid), errors.Is(err, ErrMasterKeyMismatch):
		return CodeMasterKey
	case errors.Is(err, ErrInvalidProfile), errors.Is(err, ErrInvalidEvent), errors.Is(err, ErrInvalidModel), errors.Is(err, ErrInvalidInput):
		return CodeInvalidInput
	default:
		return ""
	}
}
