package assistant

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

var _ OwnerMapper = (*Store)(nil)

func TestEnsureOwnerReusesIdentityAcrossTokenRotationAndUsesPrivateSchema(t *testing.T) {
	conn := newFakeConn()
	store := mustStore(t, conn)
	identity := Identity{Issuer: "https://issuer.example/tenant-a", Subject: "learner-42"}

	first, err := store.EnsureOwner(context.Background(), identity)
	if err != nil {
		t.Fatalf("EnsureOwner first: %v", err)
	}
	if first <= 0 {
		t.Fatalf("owner id = %d, want positive int64", first)
	}
	replayed, err := store.EnsureOwner(context.Background(), identity)
	if err != nil {
		t.Fatalf("EnsureOwner replay: %v", err)
	}
	if replayed != first {
		t.Fatalf("same issuer+subject mapped to different owners: %d != %d", replayed, first)
	}
	// Token rotation does not alter Identity (no token is accepted here); the
	// same canonical issuer+subject must keep the same internal owner. The
	// store must not silently trim a non-canonical identity into that owner.
	if _, err := store.EnsureOwner(context.Background(), Identity{
		Issuer:  "  https://issuer.example/tenant-a  ",
		Subject: "learner-42",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("non-canonical issuer error = %v, want ErrInvalidInput", err)
	}

	conn.mu.Lock()
	ownerRows := len(conn.owners)
	storedOwner := conn.owners[first]
	conn.mu.Unlock()
	if ownerRows != 1 {
		t.Fatalf("owner rows = %d, want 1", ownerRows)
	}
	if storedOwner == nil || scanString(storedOwner, "issuer") != identity.Issuer || scanString(storedOwner, "subject") != identity.Subject {
		t.Fatalf("stored owner row = %#v", storedOwner)
	}
	executed, _ := conn.snapshot()
	foundInsertConflict := false
	foundLookup := false
	for _, entry := range executed {
		if strings.Contains(entry, "ptmj_user") || strings.Contains(entry, "goadmin_users") {
			t.Fatalf("EnsureSchema/EnsureOwner touched business user table: %s", entry)
		}
		if strings.Contains(entry, "INSERT INTO assistant_owner") &&
			strings.Contains(entry, "ON CONFLICT (issuer, subject) DO NOTHING") {
			foundInsertConflict = true
		}
		if strings.Contains(entry, "SELECT owner_id FROM assistant_owner") &&
			strings.Contains(entry, "WHERE issuer = ? AND subject = ?") {
			foundLookup = true
		}
	}
	if !foundInsertConflict || !foundLookup {
		t.Fatalf("owner mapping SQL guards missing: insertConflict=%v lookup=%v", foundInsertConflict, foundLookup)
	}
}

func TestEnsureOwnerIsolatesSameSubjectAcrossIssuersAndBindsStateToMappedOwner(t *testing.T) {
	conn := newFakeConn()
	store := mustStore(t, conn, WithAllowLoopback())
	t.Setenv(MasterKeyEnv, strings.Repeat("ab", 32))
	t.Setenv(LegacyMasterKeyEnv, "")

	issuerAOwner, err := store.EnsureOwner(context.Background(), Identity{
		Issuer: "https://issuer-a.example", Subject: "shared-subject",
	})
	if err != nil {
		t.Fatalf("EnsureOwner issuer A: %v", err)
	}
	issuerBOwner, err := store.EnsureOwner(context.Background(), Identity{
		Issuer: "https://issuer-b.example", Subject: "shared-subject",
	})
	if err != nil {
		t.Fatalf("EnsureOwner issuer B: %v", err)
	}
	if issuerAOwner <= 0 || issuerBOwner <= 0 || issuerAOwner == issuerBOwner {
		t.Fatalf("issuer owners must be positive and distinct: A=%d B=%d", issuerAOwner, issuerBOwner)
	}

	if _, err := store.SaveProfile(issuerAOwner, Profile{Major: "数学", Subjects: []string{"数学"}}); err != nil {
		t.Fatalf("save issuer A profile: %v", err)
	}
	if _, err := store.SaveProfile(issuerBOwner, Profile{Major: "物理", Subjects: []string{"物理"}}); err != nil {
		t.Fatalf("save issuer B profile: %v", err)
	}
	profileA, err := store.GetProfile(issuerAOwner)
	if err != nil || profileA.Major != "数学" || len(profileA.Subjects) != 1 || profileA.Subjects[0] != "数学" {
		t.Fatalf("issuer A profile = %#v err=%v", profileA, err)
	}
	profileB, err := store.GetProfile(issuerBOwner)
	if err != nil || profileB.Major != "物理" || len(profileB.Subjects) != 1 || profileB.Subjects[0] != "物理" {
		t.Fatalf("issuer B profile = %#v err=%v", profileB, err)
	}

	conversationA, err := store.CreateConversation(issuerAOwner, "A 的会话", "数学")
	if err != nil {
		t.Fatalf("create issuer A conversation: %v", err)
	}
	conversationB, err := store.CreateConversation(issuerBOwner, "B 的会话", "物理")
	if err != nil {
		t.Fatalf("create issuer B conversation: %v", err)
	}
	if _, err := store.GetConversation(issuerBOwner, conversationA.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-issuer conversation read error = %v, want ErrNotFound", err)
	}
	listA, err := store.ListConversations(issuerAOwner)
	if err != nil || len(listA) != 1 || listA[0].ID != conversationA.ID {
		t.Fatalf("issuer A conversations = %#v err=%v", listA, err)
	}
	listB, err := store.ListConversations(issuerBOwner)
	if err != nil || len(listB) != 1 || listB[0].ID != conversationB.ID {
		t.Fatalf("issuer B conversations = %#v err=%v", listB, err)
	}

	secret := "sk-mapped-owner-aad-secret-123"
	if _, err := store.SaveModel(issuerAOwner, ModelSettingsUpdate{
		BaseURL: "http://127.0.0.1/v1", Model: "m", APIKey: secret, Remember: true,
	}); err != nil {
		t.Fatalf("save issuer A model: %v", err)
	}
	modelB, err := store.GetModel(issuerBOwner)
	if err != nil || modelB.HasAPIKey || modelB.APIKeySet || modelB.Model != "" {
		t.Fatalf("issuer B model leaked issuer A state: %#v err=%v", modelB, err)
	}
	conn.mu.Lock()
	rowA := rowCopy(conn.models[issuerAOwner])
	conn.mu.Unlock()
	ciphertext, _ := rowA["api_key_ciphertext"].(string)
	nonce, _ := rowA["api_key_nonce"].(string)
	if ciphertext == "" || nonce == "" {
		t.Fatalf("issuer A encrypted model row incomplete: %#v", rowA)
	}
	if _, err := decryptModelKey(issuerBOwner, ciphertext, nonce); !errors.Is(err, ErrMasterKeyMismatch) {
		t.Fatalf("AES AAD accepted another mapped owner: %v", err)
	}
	resolved, err := store.resolveAPIKey(issuerAOwner)
	if err != nil || string(resolved) != secret {
		t.Fatalf("issuer A key resolve = %q err=%v", resolved, err)
	}
	wipeBytes(resolved)
}

func TestEnsureOwnerCreationConflictAndFailuresFailClosed(t *testing.T) {
	t.Run("invalid identity rejected before SQL", func(t *testing.T) {
		conn := newFakeConn()
		store := mustStore(t, conn)
		invalid := []Identity{
			{Issuer: "", Subject: "u"},
			{Issuer: "issuer", Subject: ""},
			{Issuer: " issuer", Subject: "u"},
			{Issuer: "issuer", Subject: "u "},
			{Issuer: "issuer\nbad", Subject: "u"},
			{Issuer: "https://issuer.example", Subject: strings.Repeat("s", MaxIdentityPartBytes+1)},
		}
		for index, identity := range invalid {
			owner, err := store.EnsureOwner(context.Background(), identity)
			if !errors.Is(err, ErrInvalidInput) || owner != 0 {
				t.Errorf("invalid identity %d = owner %d err %v, want ErrInvalidInput", index, owner, err)
			}
		}
		conn.mu.Lock()
		ownerRows := len(conn.owners)
		conn.mu.Unlock()
		if ownerRows != 0 {
			t.Fatalf("invalid identities created %d owner rows", ownerRows)
		}
		executed, _ := conn.snapshot()
		for _, entry := range executed {
			if strings.Contains(entry, "assistant_owner") {
				t.Fatalf("invalid identity reached owner SQL: %s", entry)
			}
		}
	})

	t.Run("insert failure rolls back and does not fabricate owner", func(t *testing.T) {
		conn := newFakeConn()
		store := mustStore(t, conn)
		fixture := conn.txBackend
		boom := errors.New("owner insert failed")
		conn.addFault("INSERT INTO assistant_owner", boom)
		beforeRollbacks := fixture.rollbacks
		owner, err := store.EnsureOwner(context.Background(), Identity{Issuer: "issuer", Subject: "subject"})
		if err == nil || !errors.Is(err, boom) || owner != 0 {
			t.Fatalf("insert failure = owner %d err %v, want wrapped boom and zero", owner, err)
		}
		if fixture.rollbacks <= beforeRollbacks {
			t.Fatal("owner insert failure did not roll back transaction")
		}
		conn.mu.Lock()
		ownerRows := len(conn.owners)
		conn.mu.Unlock()
		if ownerRows != 0 {
			t.Fatalf("insert failure left %d owner rows", ownerRows)
		}
	})

	t.Run("read failure after insert rolls back created mapping", func(t *testing.T) {
		conn := newFakeConn()
		store := mustStore(t, conn)
		fixture := conn.txBackend
		boom := errors.New("owner read failed")
		conn.addFault("SELECT owner_id FROM assistant_owner", boom)
		beforeRollbacks := fixture.rollbacks
		owner, err := store.EnsureOwner(context.Background(), Identity{Issuer: "issuer", Subject: "subject"})
		if err == nil || !errors.Is(err, boom) || owner != 0 {
			t.Fatalf("read failure = owner %d err %v, want wrapped boom and zero", owner, err)
		}
		if fixture.rollbacks <= beforeRollbacks {
			t.Fatal("owner read failure did not roll back transaction")
		}
		conn.mu.Lock()
		ownerRows := len(conn.owners)
		conn.mu.Unlock()
		if ownerRows != 0 {
			t.Fatalf("read failure left %d owner rows", ownerRows)
		}
	})

	t.Run("primary key conflict on different identity fails closed", func(t *testing.T) {
		conn := newFakeConn()
		candidateBytes := []byte{0, 0, 0, 0, 0, 0, 0, 42}
		firstStore := mustStore(t, conn, WithRandom(bytes.NewReader(candidateBytes)))
		firstOwner, err := firstStore.EnsureOwner(context.Background(), Identity{Issuer: "issuer-a", Subject: "subject"})
		if err != nil || firstOwner != 42 {
			t.Fatalf("first owner = %d err=%v, want 42", firstOwner, err)
		}
		secondStore := mustStore(t, conn, WithRandom(bytes.NewReader(candidateBytes)))
		fixture := conn.txBackend
		beforeRollbacks := fixture.rollbacks
		secondOwner, err := secondStore.EnsureOwner(context.Background(), Identity{Issuer: "issuer-b", Subject: "subject"})
		if err == nil || secondOwner != 0 || !strings.Contains(err.Error(), "create assistant owner mapping") {
			t.Fatalf("conflicting owner insert = %d err=%v, want fail-closed error", secondOwner, err)
		}
		if fixture.rollbacks <= beforeRollbacks {
			t.Fatal("conflicting owner insert did not roll back")
		}
		conn.mu.Lock()
		ownerRows := len(conn.owners)
		conn.mu.Unlock()
		if ownerRows != 1 {
			t.Fatalf("conflicting owner insert left %d rows, want 1", ownerRows)
		}
	})

	t.Run("random failure and unavailable transaction fail before writing", func(t *testing.T) {
		conn := newFakeConn()
		candidateBytes := []byte{0, 0, 0, 0, 0, 0, 0, 42}
		store := mustStore(t, conn, WithRandom(failingReader{}))
		beforeRollbacks := conn.txBackend.rollbacks
		owner, err := store.EnsureOwner(context.Background(), Identity{Issuer: "issuer", Subject: "subject"})
		if err == nil || owner != 0 || !strings.Contains(err.Error(), "random source") {
			t.Fatalf("random failure = owner %d err=%v", owner, err)
		}
		if conn.txBackend.rollbacks != beforeRollbacks {
			t.Fatal("random failure should fail before opening a transaction")
		}
		conn.mu.Lock()
		ownerRows := len(conn.owners)
		conn.mu.Unlock()
		if ownerRows != 0 {
			t.Fatalf("random failure left %d owner rows", ownerRows)
		}

		noTx := &noTransactionConn{}
		noTxStore, err := NewStore(noTx, WithRandom(bytes.NewReader(candidateBytes)))
		if err != nil {
			t.Fatalf("NewStore noTx: %v", err)
		}
		owner, err = noTxStore.EnsureOwner(context.Background(), Identity{Issuer: "issuer", Subject: "subject"})
		if err == nil || owner != 0 || !strings.Contains(err.Error(), "begin transaction failed") {
			t.Fatalf("unavailable transaction = owner %d err=%v", owner, err)
		}
		if noTx.queryCalled {
			t.Fatal("EnsureOwner must fail closed before querying without a transaction")
		}
	})

	t.Run("canceled context fails closed", func(t *testing.T) {
		conn := newFakeConn()
		store := mustStore(t, conn)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		owner, err := store.EnsureOwner(ctx, Identity{Issuer: "issuer", Subject: "subject"})
		if err == nil || owner != 0 || !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled EnsureOwner = owner %d err=%v, want context.Canceled", owner, err)
		}
		conn.mu.Lock()
		ownerRows := len(conn.owners)
		conn.mu.Unlock()
		if ownerRows != 0 {
			t.Fatalf("canceled EnsureOwner left %d owner rows", ownerRows)
		}
	})
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) {
	return 0, errors.New("entropy unavailable")
}
