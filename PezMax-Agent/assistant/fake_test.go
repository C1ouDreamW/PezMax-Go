package assistant

import (
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
)

type fakeResult struct{ affected int64 }

func (r fakeResult) LastInsertId() (int64, error) { return 0, nil }
func (r fakeResult) RowsAffected() (int64, error) { return r.affected, nil }

type fakeFault struct {
	contains string
	err      error
}

// fakeAssistantConn is a scripted in-memory Connection used by all tests.
// It interprets the package's SQL shapes, enforces conditional UPDATE guards
// and unique constraints, and never opens a real database.
type fakeAssistantConn struct {
	mu                sync.Mutex
	owners            map[int64]map[string]any
	profiles          map[int64]map[string]any
	conversations     map[string]map[string]any
	conversationOrder []string
	requests          map[string]map[string]any
	events            map[string][]map[string]any
	models            map[int64]map[string]any
	txBackend         *txFixture

	executed    []string
	argsHistory [][]any
	faults      []fakeFault
	now         string

	// profileRevisionBumpOnLock simulates another device committing between
	// the FOR UPDATE read and the guarded profile update.
	profileRevisionBumpOnLock bool

	// missingWorkspace reproduces an older assistant table before the
	// workspace migration; EnsureSchema has to add the column exactly once.
	missingWorkspace bool
}

func newFakeConn() *fakeAssistantConn {
	return &fakeAssistantConn{
		owners:        make(map[int64]map[string]any),
		profiles:      make(map[int64]map[string]any),
		conversations: make(map[string]map[string]any),
		requests:      make(map[string]map[string]any),
		events:        make(map[string][]map[string]any),
		models:        make(map[int64]map[string]any),
		now:           "2026-01-02T03:04:05Z",
	}
}

func mustStore(t *testing.T, conn Connection, opts ...Option) *Store {
	t.Helper()
	if fixture, ok := conn.(*fakeAssistantConn); ok && fixture.txBackend == nil {
		fixture.enableTxFixture()
	}
	store, err := NewStore(conn, opts...)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	return store
}

func (f *fakeAssistantConn) addFault(contains string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.faults = append(f.faults, fakeFault{contains: contains, err: err})
}

func (f *fakeAssistantConn) clearFaults() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.faults = nil
}

func (f *fakeAssistantConn) checkFaultLocked(query string) error {
	for _, fault := range f.faults {
		if strings.Contains(query, fault.contains) {
			return fault.err
		}
	}
	return nil
}

func (f *fakeAssistantConn) recordLocked(prefix, query string, args []any) {
	f.executed = append(f.executed, prefix+query)
	copied := make([]any, len(args))
	copy(copied, args)
	f.argsHistory = append(f.argsHistory, copied)
}

func rowCopy(row map[string]any) map[string]any {
	if row == nil {
		return nil
	}
	copied := make(map[string]any, len(row))
	for key, value := range row {
		copied[key] = value
	}
	return copied
}

func (f *fakeAssistantConn) Query(query string, args ...any) ([]map[string]any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recordLocked("Q:", query, args)
	if err := f.checkFaultLocked(query); err != nil {
		return nil, err
	}

	switch {
	case strings.TrimSpace(query) == "SELECT workspace FROM ptmj_assistant_conversation LIMIT 0":
		if f.missingWorkspace {
			return nil, errors.New("no such column: workspace")
		}
		return []map[string]any{}, nil
	case strings.Contains(query, "SELECT owner_id FROM assistant_owner") &&
		strings.Contains(query, "WHERE issuer = ? AND subject = ?"):
		issuer, ok := argString(args, 0)
		subject, ok2 := argString(args, 1)
		if !ok || !ok2 {
			return nil, errors.New("fake: invalid owner lookup args")
		}
		for _, row := range f.owners {
			if scanString(row, "issuer") == issuer && scanString(row, "subject") == subject {
				return []map[string]any{{"owner_id": scanInt64(row, "owner_id")}}, nil
			}
		}
		return nil, nil
	case strings.Contains(query, "FROM ptmj_assistant_profile WHERE user_id = ?"):
		owner, ok := argInt64(args, 0)
		if !ok {
			return nil, errors.New("fake: invalid profile owner arg")
		}
		if row, found := f.profiles[owner]; found {
			copied := rowCopy(row)
			if f.profileRevisionBumpOnLock && strings.Contains(query, "FOR UPDATE") {
				row["revision"] = scanInt64(row, "revision") + 1
				f.profileRevisionBumpOnLock = false
			}
			return []map[string]any{copied}, nil
		}
		return nil, nil
	case strings.Contains(query, "FROM ptmj_assistant_conversation WHERE id = ? AND user_id = ?"):
		convID, ok := argString(args, 0)
		owner, ok2 := argInt64(args, 1)
		if !ok || !ok2 {
			return nil, errors.New("fake: invalid conversation lookup args")
		}
		if row, found := f.conversations[convID]; found && scanInt64(row, "user_id") == owner {
			return []map[string]any{rowCopy(row)}, nil
		}
		return nil, nil
	case strings.Contains(query, "FROM ptmj_assistant_conversation") &&
		strings.Contains(query, "WHERE user_id = ? AND state <> 'archived'"):
		owner, ok := argInt64(args, 0)
		if !ok {
			return nil, errors.New("fake: invalid conversation list owner")
		}
		rows := make([]map[string]any, 0)
		for _, id := range f.conversationOrder {
			row, found := f.conversations[id]
			if !found || scanInt64(row, "user_id") != owner || scanString(row, "state") == ConversationStateArchived {
				continue
			}
			rows = append(rows, rowCopy(row))
		}
		sort.Slice(rows, func(i, j int) bool {
			left, right := scanString(rows[i], "updated_at"), scanString(rows[j], "updated_at")
			if left != right {
				return left > right
			}
			return scanString(rows[i], "id") < scanString(rows[j], "id")
		})
		return rows, nil
	case strings.Contains(query, "FROM ptmj_assistant_request"):
		convID, ok := argString(args, 0)
		requestID, ok2 := argString(args, 1)
		owner, ok3 := argInt64(args, 2)
		if !ok || !ok2 || !ok3 {
			return nil, errors.New("fake: invalid request lookup args")
		}
		if row, found := f.requests[requestKey(convID, requestID)]; found && scanInt64(row, "user_id") == owner {
			return []map[string]any{rowCopy(row)}, nil
		}
		return nil, nil
	case strings.Contains(query, "FROM ptmj_assistant_event") &&
		strings.Contains(query, "WHERE conversation_id = ? AND source_event_id = ?"):
		convID, ok := argString(args, 0)
		sourceID, ok2 := argString(args, 1)
		if !ok || !ok2 {
			return nil, errors.New("fake: invalid event source lookup")
		}
		for _, event := range f.events[convID] {
			if scanString(event, "source_event_id") == sourceID {
				return []map[string]any{rowCopy(event)}, nil
			}
		}
		return nil, nil
	case strings.Contains(query, "FROM ptmj_assistant_event") &&
		strings.Contains(query, "WHERE conversation_id = ? AND seq > ?"):
		convID, ok := argString(args, 0)
		after, ok2 := argInt64(args, 1)
		limit, ok3 := argInt64(args, 2)
		if !ok || !ok2 || !ok3 {
			return nil, errors.New("fake: invalid event list args")
		}
		rows := make([]map[string]any, 0)
		for _, event := range f.events[convID] {
			if scanInt64(event, "seq") > after {
				rows = append(rows, rowCopy(event))
			}
		}
		sort.Slice(rows, func(i, j int) bool {
			return scanInt64(rows[i], "seq") < scanInt64(rows[j], "seq")
		})
		if int64(len(rows)) > limit {
			rows = rows[:limit]
		}
		return rows, nil
	case strings.Contains(query, "FROM ptmj_assistant_model WHERE user_id = ?"):
		owner, ok := argInt64(args, 0)
		if !ok {
			return nil, errors.New("fake: invalid model owner arg")
		}
		if row, found := f.models[owner]; found {
			return []map[string]any{rowCopy(row)}, nil
		}
		return nil, nil
	default:
		return nil, fmt.Errorf("fakeAssistantConn: unsupported query %q", query)
	}
}

func requestKey(convID, requestID string) string {
	return convID + "\x00" + requestID
}

func (f *fakeAssistantConn) Exec(query string, args ...any) (sql.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recordLocked("E:", query, args)
	if err := f.checkFaultLocked(query); err != nil {
		return nil, err
	}

	switch {
	case strings.HasPrefix(strings.TrimSpace(query), "ALTER TABLE ptmj_assistant_conversation"):
		f.missingWorkspace = false
		return fakeResult{affected: 1}, nil
	case strings.HasPrefix(strings.TrimSpace(query), "CREATE TABLE") ||
		strings.HasPrefix(strings.TrimSpace(query), "CREATE INDEX"):
		return fakeResult{affected: 0}, nil
	case strings.Contains(query, "INSERT INTO assistant_owner"):
		ownerID, ok := argInt64(args, 0)
		issuer, okIssuer := argString(args, 1)
		subject, okSubject := argString(args, 2)
		if !ok || !okIssuer || !okSubject {
			return nil, errors.New("fake: invalid owner insert args")
		}
		if _, exists := f.owners[ownerID]; exists {
			return nil, errors.New("duplicate key value violates unique constraint assistant_owner_pkey")
		}
		for _, row := range f.owners {
			if scanString(row, "issuer") == issuer && scanString(row, "subject") == subject {
				return fakeResult{affected: 0}, nil
			}
		}
		f.owners[ownerID] = map[string]any{
			"owner_id": ownerID, "issuer": issuer, "subject": subject,
			"created_at": f.now, "updated_at": f.now,
		}
		return fakeResult{affected: 1}, nil
	case strings.Contains(query, "INSERT INTO ptmj_assistant_profile"):
		owner, ok := argInt64(args, 0)
		if !ok {
			return nil, errors.New("fake: invalid profile insert owner")
		}
		f.profiles[owner] = map[string]any{
			"user_id": owner, "major": args[1], "grade": args[2], "subjects": args[3],
			"goal": args[4], "preferences": args[5], "revision": int64(1), "updated_at": f.now,
		}
		return fakeResult{affected: 1}, nil
	case strings.Contains(query, "UPDATE ptmj_assistant_profile") && strings.Contains(query, "SET subjects = ?"):
		subjects, ok := argString(args, 0)
		owner, okOwner := argInt64(args, 1)
		expectedRevision, okRevision := argInt64(args, 2)
		if !ok || !okOwner || !okRevision {
			return nil, errors.New("fake: invalid profile subjects update args")
		}
		row, found := f.profiles[owner]
		if !found || scanInt64(row, "revision") != expectedRevision {
			return fakeResult{affected: 0}, nil
		}
		row["subjects"] = subjects
		row["revision"] = expectedRevision + 1
		row["updated_at"] = f.now
		return fakeResult{affected: 1}, nil
	case strings.Contains(query, "UPDATE ptmj_assistant_profile SET"):
		owner, ok := argInt64(args, 5)
		if !ok {
			return nil, errors.New("fake: invalid profile update owner")
		}
		row, found := f.profiles[owner]
		if !found {
			return fakeResult{affected: 0}, nil
		}
		row["major"], row["grade"], row["subjects"] = args[0], args[1], args[2]
		row["goal"], row["preferences"] = args[3], args[4]
		row["revision"] = scanInt64(row, "revision") + 1
		row["updated_at"] = f.now
		return fakeResult{affected: 1}, nil
	case strings.Contains(query, "INSERT INTO ptmj_assistant_conversation"):
		convID, ok := argString(args, 0)
		owner, ok2 := argInt64(args, 1)
		if !ok || !ok2 {
			return nil, errors.New("fake: invalid conversation insert args")
		}
		row := map[string]any{
			"id": convID, "user_id": owner, "title": args[2], "workspace": args[3], "state": ConversationStateIdle,
			"version": int64(1), "generation": int64(0), "last_seq": int64(0),
			"active_request_id": nil, "active_generation": nil,
			"dsh_session_id": args[4], "created_at": f.now, "updated_at": f.now,
		}
		f.conversations[convID] = row
		f.conversationOrder = append(f.conversationOrder, convID)
		return fakeResult{affected: 1}, nil
	case strings.Contains(query, "UPDATE ptmj_assistant_conversation") &&
		strings.Contains(query, "SET workspace = ?") &&
		strings.Contains(query, "WHERE id = ?"):
		workspace, ok := argString(args, 0)
		convID, okID := argString(args, 1)
		owner, okOwner := argInt64(args, 2)
		expectedWorkspace, okWorkspace := argString(args, 3)
		if !ok || !okID || !okOwner || !okWorkspace {
			return nil, errors.New("fake: invalid conversation move args")
		}
		row, found := f.conversations[convID]
		if !found || scanInt64(row, "user_id") != owner || scanString(row, "state") != ConversationStateIdle ||
			scanString(row, "workspace") != expectedWorkspace {
			return fakeResult{affected: 0}, nil
		}
		row["workspace"] = workspace
		row["version"] = scanInt64(row, "version") + 1
		row["updated_at"] = f.now
		return fakeResult{affected: 1}, nil
	case strings.Contains(query, "UPDATE ptmj_assistant_conversation") &&
		strings.Contains(query, "SET workspace = ?"):
		workspace, ok := argString(args, 0)
		owner, okOwner := argInt64(args, 1)
		from, okFrom := argString(args, 2)
		if !ok || !okOwner || !okFrom {
			return nil, errors.New("fake: invalid conversation workspace batch args")
		}
		affected := int64(0)
		for _, convID := range f.conversationOrder {
			row, found := f.conversations[convID]
			if !found || scanInt64(row, "user_id") != owner || scanString(row, "state") == ConversationStateArchived ||
				scanString(row, "workspace") != from {
				continue
			}
			row["workspace"] = workspace
			row["version"] = scanInt64(row, "version") + 1
			row["updated_at"] = f.now
			affected++
		}
		return fakeResult{affected: affected}, nil
	case strings.Contains(query, "UPDATE ptmj_assistant_conversation") &&
		strings.Contains(query, "SET title = ?"):
		title, ok := argString(args, 0)
		workspace, okWorkspace := argString(args, 1)
		convID, ok2 := argString(args, 2)
		owner, ok3 := argInt64(args, 3)
		if !ok || !ok2 || !ok3 || !okWorkspace {
			return nil, errors.New("fake: invalid rename args")
		}
		row, found := f.conversations[convID]
		if !found || scanInt64(row, "user_id") != owner || scanString(row, "state") == ConversationStateArchived {
			return fakeResult{affected: 0}, nil
		}
		row["title"] = title
		row["workspace"] = workspace
		row["version"] = scanInt64(row, "version") + 1
		row["updated_at"] = f.now
		return fakeResult{affected: 1}, nil
	case strings.Contains(query, "UPDATE ptmj_assistant_conversation") &&
		strings.Contains(query, "SET state = 'archived'"):
		convID, ok := argString(args, 0)
		owner, ok2 := argInt64(args, 1)
		if !ok || !ok2 {
			return nil, errors.New("fake: invalid archive args")
		}
		row, found := f.conversations[convID]
		if !found || scanInt64(row, "user_id") != owner || scanString(row, "state") == ConversationStateArchived {
			return fakeResult{affected: 0}, nil
		}
		row["state"] = ConversationStateArchived
		row["active_request_id"] = nil
		row["active_generation"] = nil
		row["version"] = scanInt64(row, "version") + 1
		row["updated_at"] = f.now
		return fakeResult{affected: 1}, nil
	case strings.Contains(query, "UPDATE ptmj_assistant_conversation") &&
		strings.Contains(query, "SET state = 'running'"):
		newVersion, ok := argInt64(args, 0)
		newGeneration, ok2 := argInt64(args, 1)
		newSeq, ok3 := argInt64(args, 2)
		requestID, ok4 := argString(args, 3)
		activeGeneration, ok5 := argInt64(args, 4)
		title, ok6 := argString(args, 5)
		convID, ok7 := argString(args, 6)
		owner, ok8 := argInt64(args, 7)
		expectedVersion, ok9 := argInt64(args, 8)
		if !ok || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 || !ok7 || !ok8 || !ok9 {
			return nil, errors.New("fake: invalid begin lease args")
		}
		row, found := f.conversations[convID]
		if !found || scanInt64(row, "user_id") != owner || scanString(row, "state") != ConversationStateIdle ||
			scanInt64(row, "version") != expectedVersion || row["active_request_id"] != nil || row["active_generation"] != nil {
			return fakeResult{affected: 0}, nil
		}
		row["state"] = ConversationStateRunning
		row["version"] = newVersion
		row["generation"] = newGeneration
		row["last_seq"] = newSeq
		row["active_request_id"] = requestID
		row["active_generation"] = activeGeneration
		row["title"] = title
		row["updated_at"] = f.now
		return fakeResult{affected: 1}, nil
	case strings.Contains(query, "UPDATE ptmj_assistant_conversation") &&
		strings.Contains(query, "SET last_seq = ?, version = ?"):
		newSeq, ok := argInt64(args, 0)
		newVersion, ok2 := argInt64(args, 1)
		convID, ok3 := argString(args, 2)
		owner, ok4 := argInt64(args, 3)
		requestID, ok5 := argString(args, 4)
		generation, ok6 := argInt64(args, 5)
		oldSeq, ok7 := argInt64(args, 6)
		if !ok || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 || !ok7 {
			return nil, errors.New("fake: invalid publish advance args")
		}
		row, found := f.conversations[convID]
		if !found || scanInt64(row, "user_id") != owner || scanString(row, "state") != ConversationStateRunning ||
			scanString(row, "active_request_id") != requestID || scanInt64(row, "active_generation") != generation ||
			scanInt64(row, "last_seq") != oldSeq {
			return fakeResult{affected: 0}, nil
		}
		row["last_seq"] = newSeq
		row["version"] = newVersion
		row["updated_at"] = f.now
		return fakeResult{affected: 1}, nil
	case strings.Contains(query, "UPDATE ptmj_assistant_conversation") &&
		strings.Contains(query, "SET state = 'idle'"):
		newVersion, ok := argInt64(args, 0)
		newSeq, ok2 := argInt64(args, 1)
		convID, ok3 := argString(args, 2)
		owner, ok4 := argInt64(args, 3)
		requestID, ok5 := argString(args, 4)
		generation, ok6 := argInt64(args, 5)
		oldSeq, ok7 := argInt64(args, 6)
		if !ok || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 || !ok7 {
			return nil, errors.New("fake: invalid release lease args")
		}
		row, found := f.conversations[convID]
		if !found || scanInt64(row, "user_id") != owner || scanString(row, "state") != ConversationStateRunning ||
			scanString(row, "active_request_id") != requestID || scanInt64(row, "active_generation") != generation ||
			scanInt64(row, "last_seq") != oldSeq {
			return fakeResult{affected: 0}, nil
		}
		row["state"] = ConversationStateIdle
		row["version"] = newVersion
		row["last_seq"] = newSeq
		row["active_request_id"] = nil
		row["active_generation"] = nil
		row["updated_at"] = f.now
		return fakeResult{affected: 1}, nil
	case strings.Contains(query, "SELECT revision FROM ptmj_assistant_profile"):
		return nil, errors.New("fake: profile revision select must be Query")
	case strings.Contains(query, "INSERT INTO ptmj_assistant_request"):
		convID, ok := argString(args, 0)
		requestID, ok2 := argString(args, 1)
		owner, ok3 := argInt64(args, 2)
		digest, ok4 := argString(args, 3)
		generation, ok5 := argInt64(args, 4)
		acceptedVersion, ok6 := argInt64(args, 5)
		if !ok || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 {
			return nil, errors.New("fake: invalid request insert args")
		}
		key := requestKey(convID, requestID)
		if _, exists := f.requests[key]; exists {
			return nil, errors.New("duplicate key value violates unique constraint ptmj_assistant_request_pkey")
		}
		f.requests[key] = map[string]any{
			"conversation_id": convID, "request_id": requestID, "user_id": owner,
			"input_digest": digest, "generation": generation, "accepted_version": acceptedVersion,
			"state": TurnStateAccepted, "created_at": f.now, "updated_at": f.now,
		}
		return fakeResult{affected: 1}, nil
	case strings.Contains(query, "UPDATE ptmj_assistant_request"):
		newState, ok := argString(args, 0)
		convID, ok2 := argString(args, 1)
		requestID, ok3 := argString(args, 2)
		owner, ok4 := argInt64(args, 3)
		generation, ok5 := argInt64(args, 4)
		expectedState, ok6 := argString(args, 5)
		if !ok || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 {
			return nil, errors.New("fake: invalid request state args")
		}
		key := requestKey(convID, requestID)
		row, found := f.requests[key]
		if !found || scanInt64(row, "user_id") != owner ||
			scanInt64(row, "generation") != generation || scanString(row, "state") != expectedState {
			return fakeResult{affected: 0}, nil
		}
		row["state"] = newState
		row["updated_at"] = f.now
		return fakeResult{affected: 1}, nil
	case strings.Contains(query, "DELETE FROM ptmj_assistant_request"):
		convID, ok := argString(args, 0)
		requestID, ok2 := argString(args, 1)
		owner, ok3 := argInt64(args, 2)
		generation, ok4 := argInt64(args, 3)
		if !ok || !ok2 || !ok3 || !ok4 {
			return nil, errors.New("fake: invalid request delete args")
		}
		key := requestKey(convID, requestID)
		row, found := f.requests[key]
		if found && scanInt64(row, "user_id") == owner && scanInt64(row, "generation") == generation {
			delete(f.requests, key)
			return fakeResult{affected: 1}, nil
		}
		return fakeResult{affected: 0}, nil
	case strings.Contains(query, "INSERT INTO ptmj_assistant_event"):
		convID, ok := argString(args, 0)
		seq, ok2 := argInt64(args, 1)
		sourceID, ok3 := argString(args, 2)
		kind, ok4 := argString(args, 3)
		payload, ok5 := argString(args, 4)
		generation, ok6 := argInt64(args, 5)
		if !ok || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 {
			return nil, errors.New("fake: invalid event insert args")
		}
		for _, event := range f.events[convID] {
			if scanString(event, "source_event_id") == sourceID || scanInt64(event, "seq") == seq {
				return nil, errors.New("duplicate key value violates unique constraint uk_assistant_event_source")
			}
		}
		f.events[convID] = append(f.events[convID], map[string]any{
			"conversation_id": convID, "seq": seq, "source_event_id": sourceID,
			"kind": kind, "payload": payload, "generation": generation, "created_at": f.now,
		})
		sort.Slice(f.events[convID], func(i, j int) bool {
			return scanInt64(f.events[convID][i], "seq") < scanInt64(f.events[convID][j], "seq")
		})
		return fakeResult{affected: 1}, nil
	case strings.Contains(query, "DELETE FROM ptmj_assistant_event"):
		convID, ok := argString(args, 0)
		seq, ok2 := argInt64(args, 1)
		if !ok || !ok2 {
			return nil, errors.New("fake: invalid event delete args")
		}
		events := f.events[convID]
		filtered := make([]map[string]any, 0, len(events))
		affected := int64(0)
		for _, event := range events {
			if scanInt64(event, "seq") == seq {
				affected++
				continue
			}
			filtered = append(filtered, event)
		}
		f.events[convID] = filtered
		return fakeResult{affected: affected}, nil
	case strings.Contains(query, "INSERT INTO ptmj_assistant_model"):
		owner, ok := argInt64(args, 0)
		if !ok {
			return nil, errors.New("fake: invalid model insert owner")
		}
		f.models[owner] = map[string]any{
			"user_id": owner, "base_url": args[1], "model": args[2],
			"api_key_ciphertext": args[3], "api_key_nonce": args[4],
			"remember": args[5], "major_preference": args[6], "grade_preference": args[7],
			"updated_at": f.now,
		}
		return fakeResult{affected: 1}, nil
	case strings.Contains(query, "UPDATE ptmj_assistant_model"):
		owner, ok := argInt64(args, 7)
		if !ok {
			return nil, errors.New("fake: invalid model update owner")
		}
		row, found := f.models[owner]
		if !found {
			return fakeResult{affected: 0}, nil
		}
		row["base_url"], row["model"] = args[0], args[1]
		row["api_key_ciphertext"], row["api_key_nonce"] = args[2], args[3]
		row["remember"], row["major_preference"], row["grade_preference"] = args[4], args[5], args[6]
		row["updated_at"] = f.now
		return fakeResult{affected: 1}, nil
	default:
		return nil, fmt.Errorf("fakeAssistantConn: unsupported exec %q", query)
	}
}

var _ Connection = (*fakeAssistantConn)(nil)

func argString(args []any, index int) (string, bool) {
	if index < 0 || index >= len(args) {
		return "", false
	}
	value, ok := args[index].(string)
	return value, ok
}

func argInt64(args []any, index int) (int64, bool) {
	if index < 0 || index >= len(args) {
		return 0, false
	}
	switch typed := args[index].(type) {
	case int:
		return int64(typed), true
	case int64:
		return typed, true
	case int32:
		return int64(typed), true
	default:
		return 0, false
	}
}

func (f *fakeAssistantConn) snapshot() (executed []string, args [][]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	executed = append([]string(nil), f.executed...)
	for _, history := range f.argsHistory {
		copied := append([]any(nil), history...)
		args = append(args, copied)
	}
	return executed, args
}

func (f *fakeAssistantConn) allArgumentText() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	values := make([]string, 0)
	for _, history := range f.argsHistory {
		for _, value := range history {
			switch typed := value.(type) {
			case string:
				values = append(values, typed)
			case []byte:
				values = append(values, string(typed))
			}
		}
	}
	return values
}
