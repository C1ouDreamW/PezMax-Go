package identity

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant"
)

// OwnerStore is the standalone assistant service's private-database seam.
// The service implements this using its own storage; the production business
// tables and ptmj_user are never read, copied, or written here.
//
// EnsureOwner must treat (issuer, subject) as a unique compound key and return
// a stable positive internal owner id. Equal numeric platform subjects on
// different issuers therefore map to different owners. The same pair must
// return the same id across restarts and concurrent callers.
type OwnerStore interface {
	EnsureOwner(ctx context.Context, issuer, subject string) (int64, error)
}

// OwnerMapper adapts an OwnerStore to assistant.OwnerMapper. It validates the
// resolved identity and preserves the issuer/subject pair without collapsing
// them to a bare numeric platform user id.
type OwnerMapper struct {
	store OwnerStore
}

var _ assistant.OwnerMapper = (*OwnerMapper)(nil)

// NewOwnerMapper wires the service's private owner store into the assistant
// contract. A nil store fails closed because owner allocation must never fall
// back to an in-memory or platform-derived id in production.
func NewOwnerMapper(store OwnerStore) (*OwnerMapper, error) {
	if store == nil {
		return nil, fmt.Errorf("%w: owner store is required", ErrInvalidConfig)
	}
	return &OwnerMapper{store: store}, nil
}

// EnsureOwner implements assistant.OwnerMapper. It rejects empty/non-canonical
// issuers and non-positive or non-decimal subjects before touching the store.
func (m *OwnerMapper) EnsureOwner(ctx context.Context, identity assistant.Identity) (int64, error) {
	if m == nil || m.store == nil {
		return 0, fmt.Errorf("%w: owner mapper is not initialized", ErrUnavailable)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := validateOwnerIdentity(identity); err != nil {
		return 0, err
	}
	ownerID, err := m.store.EnsureOwner(ctx, identity.Issuer, identity.Subject)
	if err != nil {
		// Keep the original error inspectable while classifying storage
		// failures as unavailable for HTTP callers.
		return 0, fmt.Errorf("%w: private owner mapping failed: %w", ErrUnavailable, err)
	}
	if ownerID <= 0 {
		return 0, fmt.Errorf("%w: private owner store returned a non-positive owner id", ErrInvalidIdentity)
	}
	return ownerID, nil
}

func validateOwnerIdentity(identity assistant.Identity) error {
	if identity.Issuer == "" || strings.TrimSpace(identity.Issuer) != identity.Issuer ||
		strings.ContainsAny(identity.Issuer, "\r\n\t\x00") || len(identity.Issuer) > 2048 {
		return fmt.Errorf("%w: issuer is invalid", ErrInvalidIdentity)
	}
	if identity.Subject == "" || len(identity.Subject) > 19 {
		return fmt.Errorf("%w: subject is invalid", ErrInvalidIdentity)
	}
	for _, char := range identity.Subject {
		if char < '0' || char > '9' {
			return fmt.Errorf("%w: subject must be a positive decimal integer", ErrInvalidIdentity)
		}
	}
	userID, err := strconv.ParseInt(identity.Subject, 10, 64)
	if err != nil || userID <= 0 {
		return fmt.Errorf("%w: subject must be a positive int64", ErrInvalidIdentity)
	}
	return nil
}
