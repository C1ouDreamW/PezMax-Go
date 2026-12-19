package identity

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant"
)

type ownerStoreStub struct {
	mu       sync.Mutex
	owners   map[string]int64
	nextID   int64
	calls    int
	failWith error
	returnID int64
}

func (s *ownerStoreStub) EnsureOwner(_ context.Context, issuer, subject string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.failWith != nil {
		return 0, s.failWith
	}
	if s.returnID != 0 {
		return s.returnID, nil
	}
	if s.owners == nil {
		s.owners = map[string]int64{}
	}
	// (issuer, subject) is a compound key exactly as the service's private
	// schema must enforce; a bare numeric subject is never sufficient.
	key := issuer + "\x00" + subject
	if id, ok := s.owners[key]; ok {
		return id, nil
	}
	s.nextID++
	s.owners[key] = s.nextID
	return s.nextID, nil
}

func TestOwnerMapperKeepsIssuersSeparateAndStable(t *testing.T) {
	store := &ownerStoreStub{}
	mapper, err := NewOwnerMapper(store)
	if err != nil {
		t.Fatalf("NewOwnerMapper: %v", err)
	}

	firstIssuer := assistant.Identity{Issuer: "https://platform-a.example", Subject: "9007199254740993"}
	secondIssuer := assistant.Identity{Issuer: "https://platform-b.example", Subject: "9007199254740993"}

	firstID, err := mapper.EnsureOwner(context.Background(), firstIssuer)
	if err != nil {
		t.Fatalf("first EnsureOwner: %v", err)
	}
	secondID, err := mapper.EnsureOwner(context.Background(), secondIssuer)
	if err != nil {
		t.Fatalf("second EnsureOwner: %v", err)
	}
	againID, err := mapper.EnsureOwner(context.Background(), firstIssuer)
	if err != nil {
		t.Fatalf("repeat EnsureOwner: %v", err)
	}
	if firstID <= 0 || secondID <= 0 {
		t.Fatalf("non-positive owner ids: first=%d second=%d", firstID, secondID)
	}
	if firstID == secondID {
		t.Fatalf("equal subjects on different issuers collided: %d", firstID)
	}
	if againID != firstID {
		t.Fatalf("same issuer/subject not stable: first=%d again=%d", firstID, againID)
	}
	if store.calls != 3 {
		t.Fatalf("store calls = %d, want 3", store.calls)
	}
}

func TestOwnerMapperRejectsInvalidIdentityBeforeStore(t *testing.T) {
	store := &ownerStoreStub{}
	mapper, err := NewOwnerMapper(store)
	if err != nil {
		t.Fatalf("NewOwnerMapper: %v", err)
	}
	invalid := []assistant.Identity{
		{Issuer: "", Subject: "7"},
		{Issuer: " https://platform.example", Subject: "7"},
		{Issuer: "https://platform.example", Subject: ""},
		{Issuer: "https://platform.example", Subject: "0"},
		{Issuer: "https://platform.example", Subject: "-7"},
		{Issuer: "https://platform.example", Subject: "7.0"},
		{Issuer: "https://platform.example", Subject: "9223372036854775808"},
	}
	for _, identity := range invalid {
		if _, err := mapper.EnsureOwner(context.Background(), identity); !errors.Is(err, ErrInvalidIdentity) {
			t.Fatalf("EnsureOwner(%+v) error = %v", identity, err)
		}
	}
	if store.calls != 0 {
		t.Fatalf("store called %d times for invalid identities", store.calls)
	}
}

func TestOwnerMapperFailClosedAndErrorClassification(t *testing.T) {
	if _, err := NewOwnerMapper(nil); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("nil store error = %v", err)
	}

	var zero OwnerMapper
	if _, err := zero.EnsureOwner(context.Background(), assistant.Identity{Issuer: "https://platform.example", Subject: "7"}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("zero mapper error = %v", err)
	}

	storeErr := errors.New("private database offline")
	mapper, err := NewOwnerMapper(&ownerStoreStub{failWith: storeErr})
	if err != nil {
		t.Fatalf("NewOwnerMapper: %v", err)
	}
	if _, err := mapper.EnsureOwner(context.Background(), assistant.Identity{Issuer: "https://platform.example", Subject: "7"}); !errors.Is(err, ErrUnavailable) || !errors.Is(err, storeErr) {
		t.Fatalf("store failure error = %v", err)
	}

	mapper, err = NewOwnerMapper(&ownerStoreStub{returnID: -1})
	if err != nil {
		t.Fatalf("NewOwnerMapper: %v", err)
	}
	if _, err := mapper.EnsureOwner(context.Background(), assistant.Identity{Issuer: "https://platform.example", Subject: "7"}); !errors.Is(err, ErrInvalidIdentity) {
		t.Fatalf("non-positive store id error = %v", err)
	}
}

var _ assistant.OwnerMapper = (*OwnerMapper)(nil)
