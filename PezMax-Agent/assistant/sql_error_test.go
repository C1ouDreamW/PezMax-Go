package assistant

import (
	"errors"
	"strings"
	"testing"
)

func assertFaultPropagated(t *testing.T, label string, err, boom error) {
	t.Helper()
	if err == nil || !errors.Is(err, boom) {
		t.Fatalf("%s error = %v, want wrapped boom", label, err)
	}
}

func TestSQLCompositionPlaceholdersOwnershipAndLeaseGuards(t *testing.T) {
	conn := newFakeConn()
	store := mustStore(t, conn)
	t.Setenv(MasterKeyEnv, strings.Repeat("ef", 32))
	t.Setenv(LegacyMasterKeyEnv, "")

	if err := EnsureSchema(conn); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	if _, err := store.SaveProfile(7, Profile{
		Major: "数学", Grade: "本科", Subjects: []string{"math"},
		Preferences: map[string]any{"language": "zh"},
	}); err != nil {
		t.Fatalf("SaveProfile insert: %v", err)
	}
	if _, err := store.SaveProfile(7, Profile{Major: "物理"}); err != nil {
		t.Fatalf("SaveProfile update: %v", err)
	}
	if _, err := store.GetProfile(7); err != nil {
		t.Fatalf("GetProfile: %v", err)
	}
	if _, err := store.SaveModel(7, ModelSettingsUpdate{
		BaseURL: "https://api.example.com/v1", Model: "m1", APIKey: "key-one", Remember: true,
		Major: "数学", Grade: "本科",
	}); err != nil {
		t.Fatalf("SaveModel insert: %v", err)
	}
	if _, err := store.SaveModel(7, ModelSettingsUpdate{
		BaseURL: "https://api.example.com/v2", Model: "m2", APIKey: "", Remember: true,
		Major: "英语", Grade: "硕士",
	}); err != nil {
		t.Fatalf("SaveModel update: %v", err)
	}
	if _, err := store.GetModel(7); err != nil {
		t.Fatalf("GetModel: %v", err)
	}

	sqlMarker := "标题'); DROP TABLE ptmj_user;--"
	conv, err := store.CreateConversation(7, sqlMarker)
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	if _, err := store.GetConversation(7, conv.ID); err != nil {
		t.Fatalf("GetConversation: %v", err)
	}
	if _, err := store.ListConversations(7); err != nil {
		t.Fatalf("ListConversations: %v", err)
	}
	renamed, err := store.RenameConversation(7, conv.ID, "合法标题")
	if err != nil {
		t.Fatalf("RenameConversation: %v", err)
	}
	accepted := mustBeginTurn(t, store, 7, conv.ID, "req-1", renamed.Version, "查询文本 ' OR 1=1 --")
	if _, _, err := store.Publish(7, conv.ID, "req-1", accepted.Generation, EventInput{
		SourceEventID: "source-1", Kind: EventKindProgress,
		Payload: map[string]any{"code": "reading", "label": "读取", "state": "running"},
	}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if _, err := store.FinishTurn(7, conv.ID, "req-1", accepted.Generation, TurnStateCompleted); err != nil {
		t.Fatalf("FinishTurn: %v", err)
	}
	if _, err := store.ListEvents(7, conv.ID, 0, 50); err != nil {
		t.Fatalf("ListEvents: %v", err)
	}

	stopConv, _ := store.CreateConversation(7, "stop")
	stopAccepted := mustBeginTurn(t, store, 7, stopConv.ID, "req-stop", 1, "停止测试")
	if _, err := store.Stop(7, stopConv.ID, "req-stop", stopAccepted.Generation); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if _, err := store.ArchiveConversation(7, conv.ID); err != nil {
		t.Fatalf("ArchiveConversation: %v", err)
	}

	executed, argsHistory := conn.snapshot()
	if len(executed) != len(argsHistory) {
		t.Fatalf("executed/args history mismatch: %d vs %d", len(executed), len(argsHistory))
	}
	allQueries := make([]string, 0, len(executed))
	for index, entry := range executed {
		prefix := "E:"
		if strings.HasPrefix(entry, "Q:") {
			prefix = "Q:"
		}
		query := strings.TrimPrefix(entry, prefix)
		allQueries = append(allQueries, query)
		placeholders := strings.Count(query, "?")
		if placeholders != len(argsHistory[index]) {
			t.Errorf("placeholder mismatch for %q: %d placeholders vs %d args", query, placeholders, len(argsHistory[index]))
		}
		if strings.Contains(query, sqlMarker) || strings.Contains(query, "' OR 1=1 --") {
			t.Errorf("user input was concatenated into SQL: %s", query)
		}
	}

	requireQuery := func(label, query string, fragments ...string) {
		t.Helper()
		for _, fragment := range fragments {
			if !strings.Contains(query, fragment) {
				t.Errorf("%s query missing %q: %s", label, fragment, query)
			}
		}
	}
	found := map[string]bool{}
	for _, query := range allQueries {
		switch {
		case strings.Contains(query, "SET state = 'running'"):
			found["begin"] = true
			requireQuery("begin lease guard", query,
				"user_id = ?", "state = 'idle'", "version = ?",
				"active_request_id IS NULL", "active_generation IS NULL")
		case strings.Contains(query, "SET last_seq = ?, version = ?"):
			found["publish"] = true
			requireQuery("publish guard", query,
				"user_id = ?", "state = 'running'", "active_request_id = ?",
				"active_generation = ?", "last_seq = ?")
		case strings.Contains(query, "SET state = 'idle'"):
			found["release"] = true
			requireQuery("release guard", query,
				"user_id = ?", "state = 'running'", "active_request_id = ?",
				"active_generation = ?", "last_seq = ?")
		case strings.Contains(query, "SET state = 'archived'"):
			found["archive"] = true
			requireQuery("archive guard", query,
				"user_id = ?", "state <> 'archived'",
				"active_request_id = NULL", "active_generation = NULL")
		case strings.Contains(query, "SET title = ?"):
			found["rename"] = true
			requireQuery("rename guard", query, "user_id = ?", "state <> 'archived'")
		case strings.Contains(query, "INSERT INTO ptmj_assistant_request"):
			found["request insert"] = true
			requireQuery("request insert", query, "input_digest", "generation", "accepted_version", "state")
		case strings.Contains(query, "UPDATE ptmj_assistant_request"):
			found["request update"] = true
			requireQuery("request update", query,
				"user_id = ?", "generation = ?", "state = ?")
		case strings.Contains(query, "INSERT INTO ptmj_assistant_event"):
			found["event insert"] = true
			requireQuery("event insert", query, "source_event_id", "payload", "generation")
		case strings.Contains(query, "seq > ?"):
			found["event list"] = true
			requireQuery("event list", query,
				"WHERE conversation_id = ? AND seq > ?", "ORDER BY seq ASC LIMIT ?")
		case strings.Contains(query, "FROM ptmj_assistant_conversation") &&
			strings.Contains(query, "WHERE id = ? AND user_id = ?"):
			found["conversation owner read"] = true
			if strings.Contains(query, "dsh_session_id") {
				t.Errorf("public conversation query selects DSH binding: %s", query)
			}
		case strings.Contains(query, "FROM ptmj_assistant_conversation") &&
			strings.Contains(query, "WHERE user_id = ? AND state <> 'archived'"):
			found["conversation list"] = true
			requireQuery("conversation list", query, "WHERE user_id = ?", "state <> 'archived'")
		case strings.Contains(query, "FROM ptmj_assistant_profile"):
			found["profile read"] = true
			requireQuery("profile owner", query, "user_id = ?")
		case strings.Contains(query, "FROM ptmj_assistant_model"):
			found["model read"] = true
			requireQuery("model owner", query, "user_id = ?")
		}
	}
	for _, label := range []string{
		"begin", "publish", "release", "archive", "rename",
		"request insert", "request update", "event insert", "event list",
		"conversation owner read", "conversation list", "profile read", "model read",
	} {
		if !found[label] {
			t.Errorf("expected SQL shape %q was not exercised", label)
		}
	}
	if !strings.Contains(SchemaSQL, "UNIQUE (conversation_id, source_event_id)") {
		t.Error("event DDL must enforce conversation+sourceEventId uniqueness")
	}
}

func TestConnectionErrorsPropagateAndLeaveStateUnchanged(t *testing.T) {
	boom := errors.New("boom")

	t.Run("profile and schema", func(t *testing.T) {
		conn := newFakeConn()
		store := mustStore(t, conn)
		conn.addFault("CREATE TABLE", boom)
		assertFaultPropagated(t, "EnsureSchema", EnsureSchema(conn), boom)

		conn.clearFaults()
		conn.addFault("FROM ptmj_assistant_profile WHERE user_id = ?", boom)
		_, err := store.GetProfile(7)
		assertFaultPropagated(t, "GetProfile", err, boom)

		conn.clearFaults()
		conn.addFault("SELECT revision FROM ptmj_assistant_profile", boom)
		_, err = store.SaveProfile(7, Profile{Major: "数学"})
		assertFaultPropagated(t, "SaveProfile select", err, boom)

		conn.clearFaults()
		conn.addFault("INSERT INTO ptmj_assistant_profile", boom)
		_, err = store.SaveProfile(7, Profile{Major: "数学"})
		assertFaultPropagated(t, "SaveProfile insert", err, boom)

		conn.clearFaults()
		if _, err := store.SaveProfile(7, Profile{Major: "数学"}); err != nil {
			t.Fatalf("setup profile: %v", err)
		}
		conn.addFault("UPDATE ptmj_assistant_profile SET", boom)
		_, err = store.SaveProfile(7, Profile{Major: "物理"})
		assertFaultPropagated(t, "SaveProfile update", err, boom)
	})

	t.Run("conversation lifecycle", func(t *testing.T) {
		conn := newFakeConn()
		store := mustStore(t, conn)
		conn.addFault("INSERT INTO ptmj_assistant_conversation", boom)
		_, err := store.CreateConversation(7, "x")
		assertFaultPropagated(t, "CreateConversation", err, boom)

		conn.clearFaults()
		conv, err := store.CreateConversation(7, "x")
		if err != nil {
			t.Fatalf("setup conversation: %v", err)
		}
		conn.addFault("FROM ptmj_assistant_conversation WHERE id = ? AND user_id = ?", boom)
		_, err = store.GetConversation(7, conv.ID)
		assertFaultPropagated(t, "GetConversation", err, boom)

		conn.clearFaults()
		conn.addFault("WHERE user_id = ? AND state <> 'archived'", boom)
		_, err = store.ListConversations(7)
		assertFaultPropagated(t, "ListConversations", err, boom)

		conn.clearFaults()
		conn.addFault("SET title = ?", boom)
		_, err = store.RenameConversation(7, conv.ID, "new")
		assertFaultPropagated(t, "RenameConversation", err, boom)

		conn.clearFaults()
		conn.addFault("SET state = 'archived'", boom)
		_, err = store.ArchiveConversation(7, conv.ID)
		assertFaultPropagated(t, "ArchiveConversation", err, boom)
		after, _ := store.GetConversation(7, conv.ID)
		if after.State != ConversationStateIdle || after.Version != 1 {
			t.Fatalf("failed archive mutated conversation: %#v", after)
		}
	})

	t.Run("begin turn failures clean up partial rows", func(t *testing.T) {
		faults := []string{
			"INSERT INTO ptmj_assistant_request",
			"INSERT INTO ptmj_assistant_event",
			"SET state = 'running'",
		}
		for _, fault := range faults {
			conn := newFakeConn()
			store := mustStore(t, conn)
			conv, _ := store.CreateConversation(7, "")
			conn.addFault(fault, boom)
			_, err := store.BeginTurn(7, conv.ID, TurnRequest{RequestID: "r1", BaseVersion: 1, Text: "失败测试"})
			assertFaultPropagated(t, "BeginTurn "+fault, err, boom)

			after, err := store.GetConversation(7, conv.ID)
			if err != nil || after.State != ConversationStateIdle || after.Version != 1 ||
				after.Generation != 0 || after.LastSeq != 0 || after.ActiveRequestID != "" {
				t.Fatalf("BeginTurn fault %q left lease state: %#v err=%v", fault, after, err)
			}
			conn.mu.Lock()
			requestCount := len(conn.requests)
			eventCount := len(conn.events[conv.ID])
			conn.mu.Unlock()
			if requestCount != 0 || eventCount != 0 {
				t.Fatalf("BeginTurn fault %q left rows: requests=%d events=%d", fault, requestCount, eventCount)
			}
		}
	})

	t.Run("publish failures keep sequence unchanged", func(t *testing.T) {
		conn := newFakeConn()
		store := mustStore(t, conn)
		conv, _ := store.CreateConversation(7, "")
		accepted := mustBeginTurn(t, store, 7, conv.ID, "r1", 1, "发布失败")
		input := EventInput{
			SourceEventID: "fail-source", Kind: EventKindMessage,
			Payload: map[string]any{"role": "assistant", "text": "失败"},
		}

		conn.addFault("INSERT INTO ptmj_assistant_event", boom)
		_, _, err := store.Publish(7, conv.ID, "r1", accepted.Generation, input)
		assertFaultPropagated(t, "Publish insert", err, boom)
		after, _ := store.GetConversation(7, conv.ID)
		if after.Version != 2 || after.LastSeq != 2 {
			t.Fatalf("failed publish insert mutated conversation: %#v", after)
		}

		conn.clearFaults()
		conn.addFault("SET last_seq = ?, version = ?", boom)
		_, _, err = store.Publish(7, conv.ID, "r1", accepted.Generation, input)
		assertFaultPropagated(t, "Publish advance", err, boom)
		after, _ = store.GetConversation(7, conv.ID)
		if after.Version != 2 || after.LastSeq != 2 {
			t.Fatalf("failed publish advance mutated conversation: %#v", after)
		}
		conn.mu.Lock()
		eventCount := len(conn.events[conv.ID])
		conn.mu.Unlock()
		if eventCount != 2 {
			t.Fatalf("failed publish left orphan event: count=%d", eventCount)
		}
		conn.clearFaults()
		retried, created, err := store.Publish(7, conv.ID, "r1", accepted.Generation, input)
		if err != nil || !created || retried.Seq != 3 {
			t.Fatalf("retry after cleanup = %#v created=%v err=%v", retried, created, err)
		}
	})

	t.Run("finish and stop failures roll back", func(t *testing.T) {
		for _, operation := range []string{"finish", "stop"} {
			for _, fault := range []string{
				"INSERT INTO ptmj_assistant_event",
				"UPDATE ptmj_assistant_request",
				"SET state = 'idle'",
			} {
				conn := newFakeConn()
				store := mustStore(t, conn)
				conv, _ := store.CreateConversation(7, "")
				accepted := mustBeginTurn(t, store, 7, conv.ID, "r1", 1, "完成失败")
				conn.addFault(fault, boom)
				var err error
				if operation == "finish" {
					_, err = store.FinishTurn(7, conv.ID, "r1", accepted.Generation, TurnStateCompleted)
				} else {
					_, err = store.Stop(7, conv.ID, "r1", accepted.Generation)
				}
				assertFaultPropagated(t, operation+" "+fault, err, boom)
				after, _ := store.GetConversation(7, conv.ID)
				if after.State != ConversationStateRunning || after.Version != 2 ||
					after.LastSeq != 2 || after.ActiveRequestID != "r1" {
					t.Fatalf("%s fault %q left bad conversation: %#v", operation, fault, after)
				}
				conn.mu.Lock()
				request := rowCopy(conn.requests[requestKey(conv.ID, "r1")])
				eventCount := len(conn.events[conv.ID])
				conn.mu.Unlock()
				if scanString(request, "state") != TurnStateAccepted || eventCount != 2 {
					t.Fatalf("%s fault %q left request/events: %#v events=%d", operation, fault, request, eventCount)
				}
			}
		}
	})

	t.Run("events list and model settings", func(t *testing.T) {
		conn := newFakeConn()
		store := mustStore(t, conn, WithAllowLoopback())
		conv, _ := store.CreateConversation(7, "")
		conn.addFault("FROM ptmj_assistant_event", boom)
		_, err := store.ListEvents(7, conv.ID, 0, 50)
		assertFaultPropagated(t, "ListEvents", err, boom)

		conn.clearFaults()
		conn.addFault("FROM ptmj_assistant_model", boom)
		_, err = store.GetModel(7)
		assertFaultPropagated(t, "GetModel", err, boom)

		conn.clearFaults()
		conn.addFault("INSERT INTO ptmj_assistant_model", boom)
		_, err = store.SaveModel(7, ModelSettingsUpdate{
			BaseURL: "http://127.0.0.1/v1", Model: "m", APIKey: "memory-key", Remember: false,
		})
		assertFaultPropagated(t, "SaveModel insert", err, boom)
		if len(store.memoryKeys[7]) != 0 {
			t.Fatal("failed model insert left memory key")
		}
		conn.mu.Lock()
		_, modelStored := conn.models[7]
		conn.mu.Unlock()
		if modelStored {
			t.Fatal("failed model insert created row")
		}

		conn.clearFaults()
		if _, err := store.SaveModel(7, ModelSettingsUpdate{
			BaseURL: "http://127.0.0.1/v1", Model: "m", APIKey: "memory-key", Remember: false,
		}); err != nil {
			t.Fatalf("setup model: %v", err)
		}
		conn.addFault("UPDATE ptmj_assistant_model", boom)
		_, err = store.SaveModel(7, ModelSettingsUpdate{
			BaseURL: "http://127.0.0.1/v2", Model: "m2", APIKey: "", Remember: false,
		})
		assertFaultPropagated(t, "SaveModel update", err, boom)
		model, _ := store.GetModel(7)
		if model.BaseURL != "http://127.0.0.1/v1" || !model.HasAPIKey {
			t.Fatalf("failed model update changed state: %#v", model)
		}
		resolved, err := store.resolveAPIKey(7)
		if err != nil || string(resolved) != "memory-key" {
			t.Fatalf("failed model update lost memory key: %q err=%v", resolved, err)
		}
		wipeBytes(resolved)
	})
}
