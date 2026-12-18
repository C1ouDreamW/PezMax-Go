package assistant

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func mustBeginTurn(t *testing.T, store *Store, owner int64, convID, requestID string, baseVersion int64, text string) TurnAccepted {
	t.Helper()
	accepted, err := store.BeginTurn(owner, convID, TurnRequest{
		RequestID: requestID, BaseVersion: baseVersion, Text: text,
	})
	if err != nil {
		t.Fatalf("BeginTurn(%s): %v", requestID, err)
	}
	return accepted
}

func TestBeginTurnVersionBusyReplayAndFinish(t *testing.T) {
	conn := newFakeConn()
	store := mustStore(t, conn)
	conv, err := store.CreateConversation(7, "")
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	if _, err := store.BeginTurn(7, conv.ID, TurnRequest{RequestID: "r0", BaseVersion: 0, Text: "x"}); !errors.Is(err, ErrStale) {
		t.Fatalf("stale baseVersion error = %v, want ErrStale", err)
	}
	if _, err := store.BeginTurn(7, conv.ID, TurnRequest{RequestID: "r0", BaseVersion: 1, Text: "   "}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("blank text error = %v, want ErrInvalidInput", err)
	}
	if _, err := store.BeginTurn(7, conv.ID, TurnRequest{RequestID: "r0", BaseVersion: 1, Text: strings.Repeat("字", MaxTurnTextRunes+1)}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("long text error = %v, want ErrInvalidInput", err)
	}
	unchanged, err := store.GetConversation(7, conv.ID)
	if err != nil || unchanged.Version != 1 || unchanged.Generation != 0 || unchanged.LastSeq != 0 || unchanged.ActiveRequestID != "" {
		t.Fatalf("rejected turns acquired a lease: %#v err=%v", unchanged, err)
	}

	accepted := mustBeginTurn(t, store, 7, conv.ID, "r1", 1, "  请总结第三章  ")
	if accepted.Generation != 1 || accepted.Version != 2 || accepted.State != TurnStateAccepted || accepted.Replayed || len(accepted.Events) != 2 {
		t.Fatalf("accepted = %#v", accepted)
	}
	if accepted.Events[0].Seq != 1 || accepted.Events[0].Kind != EventKindMessage ||
		accepted.Events[0].Payload["role"] != "user" || accepted.Events[0].Payload["text"] != "请总结第三章" {
		t.Fatalf("message event = %#v", accepted.Events[0])
	}
	if accepted.Events[1].Seq != 2 || accepted.Events[1].Kind != EventKindTurn ||
		accepted.Events[1].Payload["requestId"] != "r1" || accepted.Events[1].Payload["state"] != TurnStateAccepted {
		t.Fatalf("turn accepted event = %#v", accepted.Events[1])
	}
	running, err := store.GetConversation(7, conv.ID)
	if err != nil || running.State != ConversationStateRunning || running.Version != 2 || running.Generation != 1 ||
		running.LastSeq != 2 || running.ActiveRequestID != "r1" || running.Title != "请总结第三章" {
		t.Fatalf("running conversation = %#v err=%v", running, err)
	}

	for _, baseVersion := range []int64{2, 1} {
		if _, err := store.BeginTurn(7, conv.ID, TurnRequest{RequestID: "r-other", BaseVersion: baseVersion, Text: "另一个问题"}); !errors.Is(err, ErrBusy) {
			t.Fatalf("busy baseVersion %d error = %v, want ErrBusy", baseVersion, err)
		}
	}

	replayed := mustBeginTurn(t, store, 7, conv.ID, "r1", 1, "请总结第三章")
	if !replayed.Replayed || replayed.Generation != 1 || replayed.Version != 2 || len(replayed.Events) != 0 {
		t.Fatalf("replay = %#v", replayed)
	}
	if _, err := store.BeginTurn(7, conv.ID, TurnRequest{RequestID: "r1", BaseVersion: 1, Text: "不同内容"}); !errors.Is(err, ErrRequestReused) {
		t.Fatalf("request reuse error = %v, want ErrRequestReused", err)
	}
	afterReplay, err := store.GetConversation(7, conv.ID)
	if err != nil || afterReplay.Version != 2 || afterReplay.Generation != 1 || afterReplay.LastSeq != 2 {
		t.Fatalf("replay changed lease state: %#v err=%v", afterReplay, err)
	}

	finished, err := store.FinishTurn(7, conv.ID, "r1", 1, TurnStateCompleted)
	if err != nil {
		t.Fatalf("FinishTurn: %v", err)
	}
	if finished.Seq != 3 || finished.Kind != EventKindTurn || finished.Payload["state"] != TurnStateCompleted {
		t.Fatalf("finished event = %#v", finished)
	}
	idle, err := store.GetConversation(7, conv.ID)
	if err != nil || idle.State != ConversationStateIdle || idle.Version != 3 || idle.Generation != 1 ||
		idle.LastSeq != 3 || idle.ActiveRequestID != "" {
		t.Fatalf("idle conversation = %#v err=%v", idle, err)
	}
	if _, err := store.FinishTurn(7, conv.ID, "r1", 1, TurnStateCompleted); !errors.Is(err, ErrNoActiveTurn) {
		t.Fatalf("duplicate finish error = %v, want ErrNoActiveTurn", err)
	}
	if _, err := store.BeginTurn(7, conv.ID, TurnRequest{RequestID: "r2", BaseVersion: 2, Text: "旧版本"}); !errors.Is(err, ErrStale) {
		t.Fatalf("stale after finish error = %v, want ErrStale", err)
	}
	replayedAfterFinish := mustBeginTurn(t, store, 7, conv.ID, "r1", 2, "请总结第三章")
	if !replayedAfterFinish.Replayed || replayedAfterFinish.Generation != 1 || replayedAfterFinish.Version != 2 {
		t.Fatalf("replay after finish = %#v", replayedAfterFinish)
	}
}

func TestEventsWhitelistProjectionIdempotencyAndPagination(t *testing.T) {
	validCases := []struct {
		kind    string
		payload map[string]any
	}{
		{EventKindMessage, map[string]any{"role": "assistant", "text": "回答"}},
		{EventKindProgress, map[string]any{"code": "searching", "label": "查找资料", "state": "running"}},
		{EventKindTurn, map[string]any{"requestId": "r1", "generation": int64(1), "state": "completed"}},
	}
	for _, testCase := range validCases {
		if _, err := ProjectPublicEvent(testCase.kind, testCase.payload); err != nil {
			t.Errorf("valid projection %s failed: %v", testCase.kind, err)
		}
	}
	forbidden := []struct {
		kind    string
		payload map[string]any
	}{
		{EventKindMessage, map[string]any{"role": "assistant", "text": "x", "reasoning": "private chain"}},
		{EventKindMessage, map[string]any{"role": "assistant", "text": "x", "thinking": "private thought"}},
		{EventKindProgress, map[string]any{"code": "thinking", "label": "x", "state": "running"}},
		{EventKindProgress, map[string]any{"code": "reading", "label": "x", "state": "done", "toolArgs": "{raw}"}},
		{EventKindTurn, map[string]any{"requestId": "r1", "generation": int64(1), "state": "accepted", "toolArguments": "{}"}},
		{EventKindMessage, map[string]any{"role": "system", "text": "x"}},
		{EventKindMessage, map[string]any{"role": "assistant", "text": "   "}},
		{"raw", map[string]any{"text": "x"}},
	}
	for index, testCase := range forbidden {
		if _, err := ProjectPublicEvent(testCase.kind, testCase.payload); !errors.Is(err, ErrInvalidEvent) {
			t.Errorf("forbidden projection %d error = %v, want ErrInvalidEvent", index, err)
		}
	}

	conn := newFakeConn()
	store := mustStore(t, conn)
	conv, _ := store.CreateConversation(7, "")
	accepted := mustBeginTurn(t, store, 7, conv.ID, "r1", 1, "第一问")
	if _, _, err := store.Publish(7, conv.ID, "r1", accepted.Generation, EventInput{
		SourceEventID: "bad-source", Kind: EventKindMessage,
		Payload: map[string]any{"role": "assistant", "text": "不应保存", "reasoning": "私密"},
	}); !errors.Is(err, ErrInvalidEvent) {
		t.Fatalf("publish forbidden payload error = %v", err)
	}
	afterBad, _ := store.GetConversation(7, conv.ID)
	if afterBad.Version != 2 || afterBad.LastSeq != 2 {
		t.Fatalf("rejected event changed conversation: %#v", afterBad)
	}

	firstEvent, created, err := store.Publish(7, conv.ID, "r1", accepted.Generation, EventInput{
		SourceEventID: "src-a", Kind: EventKindMessage,
		Payload: map[string]any{"role": "assistant", "text": "回答 A"},
	})
	if err != nil || !created || firstEvent.Seq != 3 || firstEvent.Kind != EventKindMessage || firstEvent.SourceEventID != "src-a" {
		t.Fatalf("publish first event = %#v created=%v err=%v", firstEvent, created, err)
	}
	duplicate, createdAgain, err := store.Publish(7, conv.ID, "r1", accepted.Generation, EventInput{
		SourceEventID: "src-a", Kind: EventKindMessage,
		Payload: map[string]any{"role": "assistant", "text": "回答 A"},
	})
	if err != nil || createdAgain || duplicate.Seq != firstEvent.Seq {
		t.Fatalf("duplicate event = %#v created=%v err=%v", duplicate, createdAgain, err)
	}
	afterDuplicate, _ := store.GetConversation(7, conv.ID)
	if afterDuplicate.Version != 3 || afterDuplicate.LastSeq != 3 {
		t.Fatalf("duplicate event bumped state: %#v", afterDuplicate)
	}
	if _, _, err := store.Publish(7, conv.ID, "r1", accepted.Generation, EventInput{
		SourceEventID: "src-a", Kind: EventKindMessage,
		Payload: map[string]any{"role": "assistant", "text": "不同内容"},
	}); !errors.Is(err, ErrEventReused) {
		t.Fatalf("conflicting source event error = %v, want ErrEventReused", err)
	}

	for index := 0; index < 3; index++ {
		kind := EventKindProgress
		payload := map[string]any{"code": "reading", "label": "步骤", "state": "running"}
		if index == 2 {
			kind = EventKindMessage
			payload = map[string]any{"role": "assistant", "text": "最终回答"}
		}
		if _, _, err := store.Publish(7, conv.ID, "r1", accepted.Generation, EventInput{
			SourceEventID: "src-" + string(rune('b'+index)), Kind: kind, Payload: payload,
		}); err != nil {
			t.Fatalf("publish additional event %d: %v", index, err)
		}
	}
	if _, err := store.FinishTurn(7, conv.ID, "r1", accepted.Generation, TurnStateCompleted); err != nil {
		t.Fatalf("FinishTurn: %v", err)
	}

	page, err := store.ListEvents(7, conv.ID, 0, 2)
	if err != nil || len(page.Events) != 2 || page.NextAfter != 2 ||
		page.Events[0].Seq != 1 || page.Events[1].Seq != 2 {
		t.Fatalf("first page = %#v err=%v", page, err)
	}
	page, err = store.ListEvents(7, conv.ID, page.NextAfter, 2)
	if err != nil || len(page.Events) != 2 || page.NextAfter != 4 || page.Events[0].Seq != 3 {
		t.Fatalf("second page = %#v err=%v", page, err)
	}
	page, err = store.ListEvents(7, conv.ID, page.NextAfter, 2)
	if err != nil || len(page.Events) != 2 || page.NextAfter != 6 {
		t.Fatalf("third page = %#v err=%v", page, err)
	}
	page, err = store.ListEvents(7, conv.ID, page.NextAfter, 2)
	if err != nil || len(page.Events) != 1 || page.NextAfter != 7 || page.Events[0].Seq != 7 {
		t.Fatalf("last page = %#v err=%v", page, err)
	}
	page, err = store.ListEvents(7, conv.ID, page.NextAfter, 2)
	if err != nil || len(page.Events) != 0 || page.NextAfter != 7 {
		t.Fatalf("empty page = %#v err=%v", page, err)
	}

	// Default limit is 50, maximum is 100, asserted via the SQL arguments.
	if _, err := store.ListEvents(7, conv.ID, 0, 0); err != nil {
		t.Fatalf("ListEvents default limit: %v", err)
	}
	_, argsHistory := conn.snapshot()
	if limit := scanArgInt64(argsHistory[len(argsHistory)-1][2]); limit != DefaultEventLimit {
		t.Fatalf("default limit arg = %d, want %d", limit, DefaultEventLimit)
	}
	if _, err := store.ListEvents(7, conv.ID, 0, 500); err != nil {
		t.Fatalf("ListEvents max limit: %v", err)
	}
	_, argsHistory = conn.snapshot()
	if limit := scanArgInt64(argsHistory[len(argsHistory)-1][2]); limit != MaxEventLimit {
		t.Fatalf("max limit arg = %d, want %d", limit, MaxEventLimit)
	}

	allEvents, err := store.ListEvents(7, conv.ID, 0, 100)
	if err != nil {
		t.Fatalf("ListEvents all: %v", err)
	}
	raw, err := json.Marshal(allEvents)
	if err != nil {
		t.Fatalf("marshal events: %v", err)
	}
	for _, forbiddenKey := range []string{"reasoning", "thinking", "toolArgs", "toolArguments"} {
		if strings.Contains(string(raw), forbiddenKey) {
			t.Fatalf("public events leaked %q: %s", forbiddenKey, raw)
		}
	}
}

func TestStopRejectsStaleWorkersAndDoesNotStopNextGeneration(t *testing.T) {
	conn := newFakeConn()
	store := mustStore(t, conn)
	conv, _ := store.CreateConversation(7, "")
	first := mustBeginTurn(t, store, 7, conv.ID, "r1", 1, "第一轮")
	if _, _, err := store.Publish(7, conv.ID, "r1", first.Generation, EventInput{
		SourceEventID: "p1", Kind: EventKindProgress,
		Payload: map[string]any{"code": "searching", "label": "检索", "state": "running"},
	}); err != nil {
		t.Fatalf("publish first progress: %v", err)
	}
	stopped, err := store.Stop(7, conv.ID, "r1", first.Generation)
	if err != nil || stopped.Seq != 4 || stopped.Payload["state"] != TurnStateStopped {
		t.Fatalf("Stop = %#v err=%v", stopped, err)
	}
	if _, _, err := store.Publish(7, conv.ID, "r1", first.Generation, EventInput{
		SourceEventID: "p-after-stop", Kind: EventKindMessage,
		Payload: map[string]any{"role": "assistant", "text": "过期发布"},
	}); !errors.Is(err, ErrStale) {
		t.Fatalf("publish after stop error = %v, want ErrStale", err)
	}
	if _, err := store.FinishTurn(7, conv.ID, "r1", first.Generation, TurnStateCompleted); !errors.Is(err, ErrNoActiveTurn) {
		t.Fatalf("finish after stop error = %v, want ErrNoActiveTurn", err)
	}

	current, _ := store.GetConversation(7, conv.ID)
	if current.State != ConversationStateIdle || current.Generation != 1 || current.Version != 4 || current.LastSeq != 4 {
		t.Fatalf("conversation after stop = %#v", current)
	}
	second := mustBeginTurn(t, store, 7, conv.ID, "r2", current.Version, "第二轮")
	if second.Generation != 2 || second.Version != 5 {
		t.Fatalf("second turn = %#v", second)
	}
	beforeStaleStop, _ := store.GetConversation(7, conv.ID)
	if _, err := store.Stop(7, conv.ID, "r1", first.Generation); !errors.Is(err, ErrStale) {
		t.Fatalf("olds stop error = %v, want ErrStale", err)
	}
	if _, err := store.Stop(7, conv.ID, "r2", first.Generation); !errors.Is(err, ErrStale) {
		t.Fatalf("wrong generation stop error = %v, want ErrStale", err)
	}
	if _, err := store.FinishTurn(7, conv.ID, "r1", first.Generation, TurnStateCompleted); !errors.Is(err, ErrStale) {
		t.Fatalf("old finish error = %v, want ErrStale", err)
	}
	if _, _, err := store.Publish(7, conv.ID, "r1", first.Generation, EventInput{
		SourceEventID: "p-old", Kind: EventKindProgress,
		Payload: map[string]any{"code": "reading", "label": "旧", "state": "running"},
	}); !errors.Is(err, ErrStale) {
		t.Fatalf("old generation publish error = %v, want ErrStale", err)
	}
	afterStale, _ := store.GetConversation(7, conv.ID)
	if afterStale.State != ConversationStateRunning || afterStale.Generation != 2 ||
		afterStale.ActiveRequestID != "r2" || afterStale.Version != beforeStaleStop.Version ||
		afterStale.LastSeq != beforeStaleStop.LastSeq {
		t.Fatalf("stale stop/publish disturbed next turn: before=%#v after=%#v", beforeStaleStop, afterStale)
	}
	if _, _, err := store.Publish(7, conv.ID, "r2", second.Generation, EventInput{
		SourceEventID: "p2", Kind: EventKindProgress,
		Payload: map[string]any{"code": "reading", "label": "继续", "state": "done"},
	}); err != nil {
		t.Fatalf("current generation publish after stale attempts: %v", err)
	}
	if _, err := store.FinishTurn(7, conv.ID, "r2", second.Generation, TurnStateFailed); err != nil {
		t.Fatalf("current generation finish: %v", err)
	}
}

func TestCrossUserCannotRestorePublishFinishStopOrArchive(t *testing.T) {
	conn := newFakeConn()
	store := mustStore(t, conn)
	conv, _ := store.CreateConversation(7, "")
	accepted := mustBeginTurn(t, store, 7, conv.ID, "r1", 1, "owner content")
	if _, _, err := store.Publish(7, conv.ID, "r1", accepted.Generation, EventInput{
		SourceEventID: "owner-event", Kind: EventKindProgress,
		Payload: map[string]any{"code": "reading", "label": "所有者进度", "state": "running"},
	}); err != nil {
		t.Fatalf("owner publish: %v", err)
	}
	before, _ := store.GetConversation(7, conv.ID)

	if _, err := store.GetConversation(8, conv.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("user8 get: %v", err)
	}
	if list, err := store.ListConversations(8); err != nil || len(list) != 0 {
		t.Fatalf("user8 list = %#v err=%v", list, err)
	}
	if page, err := store.ListEvents(8, conv.ID, 0, 50); !errors.Is(err, ErrNotFound) || len(page.Events) != 0 {
		t.Fatalf("user8 events = %#v err=%v", page, err)
	}
	if _, err := store.RenameConversation(8, conv.ID, "hijack"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("user8 rename: %v", err)
	}
	if _, err := store.ArchiveConversation(8, conv.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("user8 archive: %v", err)
	}
	if _, err := store.BeginTurn(8, conv.ID, TurnRequest{RequestID: "r8", BaseVersion: before.Version, Text: "hijack"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("user8 begin: %v", err)
	}
	if _, _, err := store.Publish(8, conv.ID, "r1", accepted.Generation, EventInput{
		SourceEventID: "foreign", Kind: EventKindMessage,
		Payload: map[string]any{"role": "assistant", "text": "Hacked"},
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("user8 publish: %v", err)
	}
	if _, err := store.FinishTurn(8, conv.ID, "r1", accepted.Generation, TurnStateCompleted); !errors.Is(err, ErrNotFound) {
		t.Fatalf("user8 finish: %v", err)
	}
	if _, err := store.Stop(8, conv.ID, "r1", accepted.Generation); !errors.Is(err, ErrNotFound) {
		t.Fatalf("user8 stop: %v", err)
	}
	after, _ := store.GetConversation(7, conv.ID)
	if after.State != ConversationStateRunning || after.ActiveRequestID != "r1" ||
		after.Version != before.Version || after.LastSeq != before.LastSeq || after.Generation != before.Generation {
		t.Fatalf("foreign attempts changed owner state: before=%#v after=%#v", before, after)
	}
	page, err := store.ListEvents(7, conv.ID, 0, 50)
	if err != nil || len(page.Events) != 3 {
		t.Fatalf("owner event history = %#v err=%v", page, err)
	}
	for _, event := range page.Events {
		if text, _ := event.Payload["text"].(string); text == "Hacked" {
			t.Fatal("foreign publish entered owner history")
		}
	}
	if _, _, err := store.Publish(7, conv.ID, "r1", accepted.Generation, EventInput{
		SourceEventID: "owner-event-2", Kind: EventKindMessage,
		Payload: map[string]any{"role": "assistant", "text": "仍然可用"},
	}); err != nil {
		t.Fatalf("owner publish after foreign attempts: %v", err)
	}
	if _, err := store.FinishTurn(7, conv.ID, "r1", accepted.Generation, TurnStateCompleted); err != nil {
		t.Fatalf("owner finish after foreign attempts: %v", err)
	}
}

func TestArchivedConversationRejectsBeginPublishFinishAndStop(t *testing.T) {
	conn := newFakeConn()
	store := mustStore(t, conn)
	conv, _ := store.CreateConversation(7, "")
	accepted := mustBeginTurn(t, store, 7, conv.ID, "r1", 1, "运行中归档")
	archived, err := store.ArchiveConversation(7, conv.ID)
	if err != nil || archived.State != ConversationStateArchived || archived.ActiveRequestID != "" {
		t.Fatalf("archive = %#v err=%v", archived, err)
	}
	if _, _, err := store.Publish(7, conv.ID, "r1", accepted.Generation, EventInput{
		SourceEventID: "after-archive", Kind: EventKindProgress,
		Payload: map[string]any{"code": "reading", "label": "x", "state": "running"},
	}); !errors.Is(err, ErrArchived) {
		t.Fatalf("publish archived error = %v, want ErrArchived", err)
	}
	if _, err := store.FinishTurn(7, conv.ID, "r1", accepted.Generation, TurnStateCompleted); !errors.Is(err, ErrArchived) {
		t.Fatalf("finish archived error = %v, want ErrArchived", err)
	}
	if _, err := store.Stop(7, conv.ID, "r1", accepted.Generation); !errors.Is(err, ErrArchived) {
		t.Fatalf("stop archived error = %v, want ErrArchived", err)
	}
	if _, err := store.BeginTurn(7, conv.ID, TurnRequest{RequestID: "r2", BaseVersion: archived.Version, Text: "新请求"}); !errors.Is(err, ErrArchived) {
		t.Fatalf("begin archived error = %v, want ErrArchived", err)
	}
}

func scanArgInt64(value any) int64 {
	switch typed := value.(type) {
	case int:
		return int64(typed)
	case int64:
		return typed
	default:
		return 0
	}
}
