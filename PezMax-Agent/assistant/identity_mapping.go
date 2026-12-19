package assistant

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

const MaxIdentityPartBytes = 2048

// EnsureOwner implements OwnerMapper against the assistant-private database.
// The mapping key is the canonicalized issuer plus authenticated subject, never
// a caller-supplied owner or bearer token. A concurrent insert conflict is
// resolved by the unique constraint and ON CONFLICT inside one transaction,
// then the committed row is read back; any missing/invalid row fails closed.
func (s *Store) EnsureOwner(ctx context.Context, identity Identity) (int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return 0, fmt.Errorf("assistant ensure owner: %w", err)
	}
	issuer, subject, err := canonicalIdentity(identity)
	if err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, fmt.Errorf("assistant ensure owner: %w", err)
	}
	candidate, err := s.newOwnerID()
	if err != nil {
		return 0, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	return runStoreTransactionContext(ctx, s, func(bound *Store) (int64, error) {
		if _, err := bound.conn.Exec(`INSERT INTO assistant_owner
			(owner_id, issuer, subject, created_at, updated_at)
			VALUES (?, ?, ?, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)
			ON CONFLICT (issuer, subject) DO NOTHING`,
			candidate, issuer, subject); err != nil {
			return 0, fmt.Errorf("create assistant owner mapping: %w", err)
		}
		rows, err := bound.conn.Query(`SELECT owner_id FROM assistant_owner
			WHERE issuer = ? AND subject = ?`, issuer, subject)
		if err != nil {
			return 0, fmt.Errorf("read assistant owner mapping: %w", err)
		}
		if len(rows) != 1 {
			return 0, fmt.Errorf("assistant: owner mapping missing or duplicated")
		}
		ownerID := scanInt64(rows[0], "owner_id")
		if ownerID <= 0 {
			return 0, fmt.Errorf("assistant: owner mapping id is invalid")
		}
		return ownerID, nil
	})
}

// canonicalIdentity requires an already-canonical issuer/subject pair (the
// resolver owns URL canonicalization) and validates bounds. Case and trailing
// slashes are preserved because distinct issuer identifiers must not collapse
// into one owner; fail-closed isolation wins over guessing.
func canonicalIdentity(identity Identity) (string, string, error) {
	issuer, err := canonicalIdentityPart(identity.Issuer, "issuer")
	if err != nil {
		return "", "", err
	}
	subject, err := canonicalIdentityPart(identity.Subject, "subject")
	if err != nil {
		return "", "", err
	}
	return issuer, subject, nil
}

func canonicalIdentityPart(value, field string) (string, error) {
	if value == "" || strings.TrimSpace(value) != value || strings.TrimSpace(value) == "" {
		return "", fmt.Errorf("%w: identity %s is required and canonical", ErrInvalidInput, field)
	}
	if len(value) > MaxIdentityPartBytes {
		return "", fmt.Errorf("%w: identity %s exceeds %d bytes", ErrInvalidInput, field, MaxIdentityPartBytes)
	}
	if !utf8.ValidString(value) || hasControlCharacters(value) {
		return "", fmt.Errorf("%w: identity %s is invalid", ErrInvalidInput, field)
	}
	return value, nil
}

func (s *Store) newOwnerID() (int64, error) {
	for attempt := 0; attempt < 4; attempt++ {
		buf := make([]byte, 8)
		if _, err := io.ReadFull(s.random, buf); err != nil {
			return 0, fmt.Errorf("assistant owner random source: %w", err)
		}
		ownerID := int64(binary.BigEndian.Uint64(buf) & (1<<63 - 1))
		if ownerID > 0 {
			return ownerID, nil
		}
	}
	return 0, fmt.Errorf("assistant: owner random source produced no positive id")
}
