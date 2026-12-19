package identity

import "errors"

// Stable error classes for the platform identity resolver and owner seam.
// Callers translate these into authentication (401/403), service-unavailable
// (503), or rejected-identity (403/409) responses without parsing strings.
var (
	ErrUnauthenticated = errors.New("assistant identity: unauthenticated")
	ErrUnavailable     = errors.New("assistant identity: unavailable")
	ErrInvalidIdentity = errors.New("assistant identity: invalid identity")
	ErrInvalidConfig   = errors.New("assistant identity: invalid platform config")
)
