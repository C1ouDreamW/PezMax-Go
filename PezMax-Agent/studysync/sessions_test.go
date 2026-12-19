package studysync

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestSessionQueueTwoDevicesOwnershipAndGeneration(t *testing.T) {
	env := newTestEnv(t)
	session := env.createSession(tokenAlice, "线性代数")
	sid := session.ID
	deviceA, deviceB, deviceC := validDeviceA(), validDeviceB(), validDeviceC()

	// q1 becomes the sole ready active turn; q2/q3 queue with generation 0.
	status, q1, raw := env.createTurn(tokenAlice, sid, "req-queue-01", deviceA, "第一问")
	if status != http.StatusAccepted || q1.Replayed || q1.Turn.State != "ready" || q1.Turn.Generation != 1 ||
		q1.Turn.OriginDeviceID != deviceA || q1.Version != 2 {
		t.Fatalf("q1 create status=%d accepted=%+v body=%s", status, q1, raw)
	}
	status, q2, raw := env.createTurn(tokenAlice, sid, "req-queue-02", deviceB, "第二问")
	if status != http.StatusAccepted || q2.Turn.State != "queued" || q2.Turn.Generation != 0 || q2.Version != 3 {
		t.Fatalf("q2 create status=%d accepted=%+v body=%s", status, q2, raw)
	}
	status, q3, raw := env.createTurn(tokenAlice, sid, "req-queue-03", deviceC, "第三问")
	if status != http.StatusAccepted || q3.Turn.State != "queued" || q3.Turn.Generation != 0 || q3.Version != 4 {
		t.Fatalf("q3 create status=%d accepted=%+v body=%s", status, q3, raw)
	}
	status, raw, _ = env.jsonRequest(http.MethodGet, "/v1/study/sessions/"+sid, tokenAlice, nil)
	if status != http.StatusOK {
		t.Fatalf("GET session status=%d body=%s", status, raw)
	}
	state := decodeInto[Session](t, raw)
	if state.ActiveTurnID != q1.Turn.ID || len(state.Turns) != 3 || len(state.Messages) != 3 {
		t.Fatalf("initial session state unexpected: %+v", state)
	}
	if state.Turns[1].State != "queued" || state.Turns[2].State != "queued" {
		t.Fatalf("queue states unexpected: %+v", state.Turns)
	}
	for i, msg := range state.Messages {
		if msg.Role != "user" || msg.Seq != int64(i+1) || msg.Sources == nil || len(msg.Sources) != 0 ||
			msg.Attachments == nil || len(msg.Attachments) != 0 {
			t.Fatalf("user message %d unexpected: %+v", i, msg)
		}
	}
	if !strings.Contains(string(raw), `"sources":[]`) || !strings.Contains(string(raw), `"attachments":[]`) {
		t.Fatalf("empty arrays not stable in session JSON: %s", raw)
	}

	// Queued q2 cannot start; non-owner start/finish returns 403.
	status, raw = env.startTurn(tokenAlice, sid, q2.Turn.ID, deviceB, 1)
	expectError(t, status, raw, http.StatusConflict, codeTurnStale)
	status, raw = env.startTurn(tokenAlice, sid, q1.Turn.ID, deviceB, 1)
	expectError(t, status, raw, http.StatusForbidden, codeTurnOwner)
	status, raw = env.finishTurn(tokenAlice, sid, q1.Turn.ID, deviceB, 1, "completed", map[string]any{"text": "越权回答"})
	expectError(t, status, raw, http.StatusForbidden, codeTurnOwner)

	// q1 start is idempotent for the same device/generation.
	status, raw = env.startTurn(tokenAlice, sid, q1.Turn.ID, deviceA, 1)
	if status != http.StatusOK {
		t.Fatalf("q1 start status=%d body=%s", status, raw)
	}
	started := decodeInto[turnResponse](t, raw)
	if started.Turn.State != "running" || started.Turn.StartedAt == nil || started.Turn.Generation != 1 || started.Version != 5 {
		t.Fatalf("q1 start response unexpected: %+v", started)
	}
	status, raw = env.startTurn(tokenAlice, sid, q1.Turn.ID, deviceA, 1)
	if status != http.StatusOK {
		t.Fatalf("idempotent start status=%d body=%s", status, raw)
	}
	restarted := decodeInto[turnResponse](t, raw)
	if restarted.Version != started.Version || *restarted.Turn.StartedAt != *started.Turn.StartedAt || restarted.Turn.State != "running" {
		t.Fatalf("idempotent start changed state/version: %+v vs %+v", restarted, started)
	}
	status, raw = env.startTurn(tokenAlice, sid, q1.Turn.ID, deviceA, 2)
	expectError(t, status, raw, http.StatusConflict, codeTurnStale)

	// Device A finishes q1; assistant message appended and q2 becomes ready.
	status, raw = env.finishTurn(tokenAlice, sid, q1.Turn.ID, deviceA, 1, "completed", map[string]any{
		"text": "第一答", "sources": validSourceList(), "attachments": []string{},
	})
	if status != http.StatusOK {
		t.Fatalf("q1 finish status=%d body=%s", status, raw)
	}
	finished := decodeInto[turnResponse](t, raw)
	if finished.Turn.State != "completed" || finished.Turn.AssistantMessageID == "" || finished.Turn.FinishedAt == nil {
		t.Fatalf("q1 finish response unexpected: %+v", finished)
	}
	state = env.getSession(tokenAlice, sid)
	if state.ActiveTurnID != q2.Turn.ID || state.Turns[0].State != "completed" ||
		state.Turns[1].State != "ready" || state.Turns[1].Generation <= q1.Turn.Generation ||
		state.Turns[2].State != "queued" || state.Turns[2].Generation != 0 {
		t.Fatalf("after q1 finish queue state unexpected: %+v", state)
	}
	q2Gen := state.Turns[1].Generation
	if len(state.Messages) != 4 || state.Messages[3].Role != "assistant" ||
		state.Messages[3].TurnID != q1.Turn.ID || len(state.Messages[3].Sources) != 4 ||
		state.Messages[3].Attachments == nil || len(state.Messages[3].Attachments) != 0 {
		t.Fatalf("assistant message unexpected: %+v", state.Messages)
	}

	// Device B uses its own device/identity to complete its queued turn.
	status, raw = env.startTurn(tokenAlice, sid, q2.Turn.ID, deviceB, q2Gen)
	if status != http.StatusOK {
		t.Fatalf("q2 start status=%d body=%s", status, raw)
	}
	status, raw = env.finishTurn(tokenAlice, sid, q2.Turn.ID, deviceB, q2Gen, "completed", map[string]any{"text": "第二答"})
	if status != http.StatusOK {
		t.Fatalf("q2 finish status=%d body=%s", status, raw)
	}
	state = env.getSession(tokenAlice, sid)
	if state.ActiveTurnID != q3.Turn.ID || state.Turns[2].State != "ready" || state.Turns[2].Generation <= q2Gen {
		t.Fatalf("q3 not activated after q2: %+v", state.Turns)
	}
	q3Gen := state.Turns[2].Generation

	// q3 belongs to device C; B cannot borrow execution of it.
	status, raw = env.startTurn(tokenAlice, sid, q3.Turn.ID, deviceB, q3Gen)
	expectError(t, status, raw, http.StatusForbidden, codeTurnOwner)
	status, raw = env.startTurn(tokenAlice, sid, q3.Turn.ID, deviceC, q3Gen)
	if status != http.StatusOK {
		t.Fatalf("q3 start status=%d body=%s", status, raw)
	}
	status, raw = env.finishTurn(tokenAlice, sid, q3.Turn.ID, deviceC, q3Gen, "completed", map[string]any{"text": "第三答"})
	if status != http.StatusOK {
		t.Fatalf("q3 finish status=%d body=%s", status, raw)
	}
	state = env.getSession(tokenAlice, sid)
	if state.ActiveTurnID != "" {
		t.Fatalf("activeTurnId should be empty after queue drained: %q", state.ActiveTurnID)
	}
	if len(state.Messages) != 6 || len(state.Turns) != 3 {
		t.Fatalf("final session counts messages=%d turns=%d", len(state.Messages), len(state.Turns))
	}
	for i, msg := range state.Messages {
		if msg.Seq != int64(i+1) {
			t.Fatalf("message seq not server-assigned contiguous: %+v", state.Messages)
		}
	}
	for _, turn := range state.Turns {
		if turn.State != "completed" {
			t.Fatalf("turn not completed: %+v", turn)
		}
	}

	// A new request after no active turn becomes immediately ready with newer gen.
	status, q4, raw := env.createTurn(tokenAlice, sid, "req-queue-04", deviceA, "第四问")
	if status != http.StatusAccepted || q4.Turn.State != "ready" || q4.Turn.Generation <= q3Gen {
		t.Fatalf("q4 create status=%d accepted=%+v body=%s", status, q4, raw)
	}
	if state = env.getSession(tokenAlice, sid); state.ActiveTurnID != q4.Turn.ID {
		t.Fatalf("q4 not active: %+v", state)
	}

	// Session list returns summaries with stable array (not null).
	status, raw, _ = env.jsonRequest(http.MethodGet, "/v1/study/sessions", tokenAlice, nil)
	if status != http.StatusOK {
		t.Fatalf("list sessions status=%d body=%s", status, raw)
	}
	list := decodeInto[sessionListResponse](t, raw)
	if list.Sessions == nil || len(list.Sessions) != 1 || list.Sessions[0].ID != sid ||
		list.Sessions[0].ActiveTurnID != q4.Turn.ID || list.Sessions[0].ActiveTurn == nil ||
		list.Sessions[0].Title != "线性代数" || list.Sessions[0].MessageCount != 7 || list.Sessions[0].TurnCount != 4 {
		t.Fatalf("session list unexpected: %+v", list)
	}
}

func TestRequestIDIdempotencyReuseAndInputValidation(t *testing.T) {
	env := newTestEnv(t)
	session := env.createSession(tokenAlice, "幂等会话")
	sid := session.ID
	deviceA, deviceB, deviceC := validDeviceA(), validDeviceB(), validDeviceC()

	status, first, raw := env.createTurn(tokenAlice, sid, "req-idem-001", deviceA, "原始问题")
	if status != http.StatusAccepted || first.Replayed || first.Version != 2 {
		t.Fatalf("first turn status=%d accepted=%+v body=%s", status, first, raw)
	}
	// Same requestId + same payload replays without adding messages/version.
	status, replay, raw := env.createTurn(tokenAlice, sid, "req-idem-001", deviceA, "原始问题")
	if status != http.StatusAccepted || !replay.Replayed || replay.Turn.ID != first.Turn.ID || replay.Version != 2 {
		t.Fatalf("replay status=%d accepted=%+v body=%s", status, replay, raw)
	}
	// Same requestId + different text or device conflicts.
	status, raw, _ = env.jsonRequest(http.MethodPost, "/v1/study/sessions/"+sid+"/turns", tokenAlice, map[string]any{
		"requestId": "req-idem-001", "deviceId": deviceA, "text": "不同文本",
	})
	expectError(t, status, raw, http.StatusConflict, codeRequestReused)
	status, raw, _ = env.jsonRequest(http.MethodPost, "/v1/study/sessions/"+sid+"/turns", tokenAlice, map[string]any{
		"requestId": "req-idem-001", "deviceId": deviceB, "text": "原始问题",
	})
	expectError(t, status, raw, http.StatusConflict, codeRequestReused)
	state := env.getSession(tokenAlice, sid)
	if len(state.Messages) != 1 || len(state.Turns) != 1 || state.Version != 2 {
		t.Fatalf("reuse/replay mutated session: %+v", state)
	}

	// Finish q1, then replaying its requestId still returns original completed turn.
	status, raw = env.startTurn(tokenAlice, sid, first.Turn.ID, deviceA, first.Turn.Generation)
	if status != http.StatusOK {
		t.Fatalf("start status=%d body=%s", status, raw)
	}
	status, raw = env.finishTurn(tokenAlice, sid, first.Turn.ID, deviceA, first.Turn.Generation, "completed", map[string]any{"text": "完成回答"})
	if status != http.StatusOK {
		t.Fatalf("finish status=%d body=%s", status, raw)
	}
	stateAfterFinish := env.getSession(tokenAlice, sid)
	status, replay, raw = env.createTurn(tokenAlice, sid, "req-idem-001", deviceA, "原始问题")
	if status != http.StatusAccepted || !replay.Replayed || replay.Turn.ID != first.Turn.ID ||
		replay.Turn.State != "completed" || replay.Version != stateAfterFinish.Version {
		t.Fatalf("late replay status=%d accepted=%+v body=%s", status, replay, raw)
	}

	// Setup active turn for takeover idempotency.
	status, active, raw := env.createTurn(tokenAlice, sid, "req-idem-002", deviceB, "待接管问题")
	if status != http.StatusAccepted || active.Turn.State != "ready" {
		t.Fatalf("second turn status=%d accepted=%+v body=%s", status, active, raw)
	}
	beforeTake := env.getSession(tokenAlice, sid)
	status, raw, taken := env.takeoverTurn(tokenAlice, sid, "req-take-001", deviceC, "接管请求")
	if status != http.StatusAccepted || taken.Replayed || taken.Turn.OriginDeviceID != deviceC ||
		taken.Turn.State != "ready" || taken.Turn.Generation <= active.Turn.Generation {
		t.Fatalf("takeover status=%d accepted=%+v body=%s", status, taken, raw)
	}
	status, raw, takeReplay := env.takeoverTurn(tokenAlice, sid, "req-take-001", deviceC, "接管请求")
	if status != http.StatusAccepted || !takeReplay.Replayed || takeReplay.Turn.ID != taken.Turn.ID ||
		takeReplay.Version != taken.Version {
		t.Fatalf("takeover replay status=%d accepted=%+v body=%s", status, takeReplay, raw)
	}
	if after := env.getSession(tokenAlice, sid); len(after.Messages) != len(beforeTake.Messages)+1 {
		// one message added by the first takeover, none by replay
		t.Fatalf("takeover replay added messages: before=%d after=%d", len(beforeTake.Messages), len(after.Messages))
	}
	status, raw, _ = env.takeoverTurn(tokenAlice, sid, "req-take-001", deviceC, "不同接管文本")
	if status != http.StatusConflict {
		t.Fatalf("takeover reuse status=%d body=%s", status, raw)
	}
	expectError(t, status, raw, http.StatusConflict, codeRequestReused)

	// Input validation: invalid request/device IDs, text and unknown fields.
	validReq := "req-validate-01"
	validDevice := deviceA
	invalidBodies := []struct {
		name   string
		method string
		path   string
		body   any
	}{
		{"requestId too short", http.MethodPost, "/turns", map[string]any{
			"requestId": "short", "deviceId": validDevice, "text": "x",
		}},
		{"requestId unsafe", http.MethodPost, "/turns", map[string]any{
			"requestId": "req/with/slash", "deviceId": validDevice, "text": "x",
		}},
		{"requestId too long", http.MethodPost, "/turns", map[string]any{
			"requestId": strings.Repeat("r", 129), "deviceId": validDevice, "text": "x",
		}},
		{"deviceId too short", http.MethodPost, "/turns", map[string]any{
			"requestId": validReq, "deviceId": "short", "text": "x",
		}},
		{"deviceId space", http.MethodPost, "/turns", map[string]any{
			"requestId": validReq, "deviceId": "device bad id", "text": "x",
		}},
		{"empty text", http.MethodPost, "/turns", map[string]any{
			"requestId": validReq, "deviceId": validDevice, "text": "",
		}},
		{"whitespace text", http.MethodPost, "/turns", map[string]any{
			"requestId": validReq, "deviceId": validDevice, "text": "   \n\t",
		}},
		{"text too long", http.MethodPost, "/turns", map[string]any{
			"requestId": validReq, "deviceId": validDevice, "text": strings.Repeat("a", maxTurnTextBytes+1),
		}},
		{"turn unknown provider", http.MethodPost, "/turns", map[string]any{
			"requestId": validReq, "deviceId": validDevice, "text": "x", "provider": "openai",
		}},
		{"turn unknown apiKey", http.MethodPost, "/turns", map[string]any{
			"requestId": validReq, "deviceId": validDevice, "text": "x", "apiKey": "sk-secret",
		}},
		{"takeover unknown apiKey", http.MethodPost, "/takeover", map[string]any{
			"requestId": validReq, "deviceId": validDevice, "text": "x", "apiKey": "sk-secret",
		}},
		{"takeover text empty", http.MethodPost, "/takeover", map[string]any{
			"requestId": validReq, "deviceId": validDevice, "text": "",
		}},
	}
	beforeInvalid := env.getSession(tokenAlice, sid)
	for _, tc := range invalidBodies {
		t.Run(tc.name, func(t *testing.T) {
			path := "/v1/study/sessions/" + sid + tc.path
			status, raw, _ := env.jsonRequest(tc.method, path, tokenAlice, tc.body)
			expectError(t, status, raw, http.StatusBadRequest, codeInvalidInput)
		})
	}
	afterInvalid := env.getSession(tokenAlice, sid)
	if afterInvalid.Version != beforeInvalid.Version || len(afterInvalid.Messages) != len(beforeInvalid.Messages) ||
		len(afterInvalid.Turns) != len(beforeInvalid.Turns) {
		t.Fatalf("invalid turn input changed session: before=%+v after=%+v", beforeInvalid, afterInvalid)
	}

	// Session create strict validation and unknown fields.
	for _, body := range []any{
		map[string]any{"provider": "openai"},
		map[string]any{"apiKey": "sk-secret"},
		map[string]any{"title": strings.Repeat("标", 70)},
		map[string]any{"title": "   "},
		map[string]any{"unexpected": true},
	} {
		status, raw, _ := env.jsonRequest(http.MethodPost, "/v1/study/sessions", tokenAlice, body)
		expectError(t, status, raw, http.StatusBadRequest, codeInvalidInput)
	}
	// No provider/apiKey text was persisted into session files.
	status, raw, _ = env.jsonRequest(http.MethodGet, "/v1/study/sessions", tokenAlice, nil)
	if status != http.StatusOK || strings.Contains(string(raw), "sk-secret") {
		t.Fatalf("session list leaked rejected input status=%d body=%s", status, raw)
	}
}

func TestTakeoverSupersedesAdvancesGenerationAndRejectsLateFinish(t *testing.T) {
	env := newTestEnv(t)
	session := env.createSession(tokenAlice, "接管会话")
	sid := session.ID
	deviceA, deviceB, deviceC := validDeviceA(), validDeviceB(), validDeviceC()

	status, q1, raw := env.createTurn(tokenAlice, sid, "req-take-01", deviceA, "问题一")
	if status != http.StatusAccepted {
		t.Fatalf("q1 status=%d body=%s", status, raw)
	}
	status, _ = env.startTurn(tokenAlice, sid, q1.Turn.ID, deviceA, q1.Turn.Generation)
	if status != http.StatusOK {
		t.Fatalf("q1 start status=%d", status)
	}
	status, q2, raw := env.createTurn(tokenAlice, sid, "req-take-02", deviceB, "排队问题二")
	if status != http.StatusAccepted || q2.Turn.State != "queued" {
		t.Fatalf("q2 status=%d accepted=%+v body=%s", status, q2, raw)
	}
	status, q3, raw := env.createTurn(tokenAlice, sid, "req-take-03", deviceC, "排队问题三")
	if status != http.StatusAccepted || q3.Turn.State != "queued" {
		t.Fatalf("q3 status=%d accepted=%+v body=%s", status, q3, raw)
	}
	beforeTake := env.getSession(tokenAlice, sid)

	// Takeover by device B supersedes q1 and becomes ready with a larger generation.
	status, raw, taken := env.takeoverTurn(tokenAlice, sid, "req-takeover-01", deviceB, "抢占接管问题")
	if status != http.StatusAccepted || taken.Replayed || taken.Turn.State != "ready" ||
		taken.Turn.OriginDeviceID != deviceB || taken.Turn.Generation <= q1.Turn.Generation {
		t.Fatalf("takeover status=%d accepted=%+v body=%s", status, taken, raw)
	}
	afterTake := env.getSession(tokenAlice, sid)
	if afterTake.ActiveTurnID != taken.Turn.ID {
		t.Fatalf("takeover turn not active: %q vs %q", afterTake.ActiveTurnID, taken.Turn.ID)
	}
	if len(afterTake.Turns) != 4 || afterTake.Turns[0].ID != q1.Turn.ID ||
		afterTake.Turns[0].State != "superseded" || afterTake.Turns[0].FinishedAt == nil ||
		afterTake.Turns[1].ID != q2.Turn.ID || afterTake.Turns[1].State != "queued" || afterTake.Turns[1].Generation != 0 ||
		afterTake.Turns[2].ID != q3.Turn.ID || afterTake.Turns[2].State != "queued" || afterTake.Turns[2].Generation != 0 ||
		afterTake.Turns[3].ID != taken.Turn.ID || afterTake.Turns[3].State != "ready" {
		t.Fatalf("takeover mutated queue/old turn unexpectedly: %+v", afterTake.Turns)
	}
	if len(afterTake.Messages) != len(beforeTake.Messages)+1 {
		t.Fatalf("takeover message count before=%d after=%d", len(beforeTake.Messages), len(afterTake.Messages))
	}

	// Old device's late finish is rejected and must not append an assistant message.
	lateBefore := afterTake
	status, raw = env.finishTurn(tokenAlice, sid, q1.Turn.ID, deviceA, q1.Turn.Generation, "completed", map[string]any{
		"text": "迟到答案", "sources": validSourceList(),
	})
	expectError(t, status, raw, http.StatusConflict, codeTurnStale)
	status, raw = env.startTurn(tokenAlice, sid, q1.Turn.ID, deviceA, q1.Turn.Generation)
	expectError(t, status, raw, http.StatusConflict, codeTurnStale)
	lateAfter := env.getSession(tokenAlice, sid)
	if lateAfter.Version != lateBefore.Version || len(lateAfter.Messages) != len(lateBefore.Messages) ||
		lateAfter.Turns[0].State != "superseded" || lateAfter.Turns[0].AssistantMessageID != "" ||
		lateAfter.ActiveTurnID != taken.Turn.ID {
		t.Fatalf("late finish modified session: %+v", lateAfter)
	}

	// Replay same takeover requestId is idempotent; different payload conflicts.
	status, raw, replay := env.takeoverTurn(tokenAlice, sid, "req-takeover-01", deviceB, "抢占接管问题")
	if status != http.StatusAccepted || !replay.Replayed || replay.Turn.ID != taken.Turn.ID ||
		replay.Version != lateAfter.Version {
		t.Fatalf("takeover replay status=%d accepted=%+v body=%s", status, replay, raw)
	}
	if now := env.getSession(tokenAlice, sid); len(now.Messages) != len(lateAfter.Messages) {
		t.Fatalf("takeover replay added message")
	}
	status, raw, _ = env.takeoverTurn(tokenAlice, sid, "req-takeover-01", deviceB, "不同接管")
	if status != http.StatusConflict {
		t.Fatalf("takeover reuse status=%d body=%s", status, raw)
	}
	expectError(t, status, raw, http.StatusConflict, codeRequestReused)

	// B executes the takeover turn; finishing it activates q2 (not q3), preserving order.
	takenGen := taken.Turn.Generation
	status, raw = env.startTurn(tokenAlice, sid, taken.Turn.ID, deviceB, takenGen)
	if status != http.StatusOK {
		t.Fatalf("takeover start status=%d body=%s", status, raw)
	}
	status, raw = env.finishTurn(tokenAlice, sid, taken.Turn.ID, deviceB, takenGen, "completed", map[string]any{"text": "接管回答"})
	if status != http.StatusOK {
		t.Fatalf("takeover finish status=%d body=%s", status, raw)
	}
	state := env.getSession(tokenAlice, sid)
	if state.ActiveTurnID != q2.Turn.ID || state.Turns[1].State != "ready" ||
		state.Turns[1].Generation <= takenGen || state.Turns[2].State != "queued" {
		t.Fatalf("queue order/generation after takeover finish unexpected: %+v", state.Turns)
	}
	q2Gen := state.Turns[1].Generation
	status, raw = env.startTurn(tokenAlice, sid, q2.Turn.ID, deviceB, q2Gen)
	if status != http.StatusOK {
		t.Fatalf("q2 start status=%d body=%s", status, raw)
	}
	status, raw = env.finishTurn(tokenAlice, sid, q2.Turn.ID, deviceB, q2Gen, "completed", map[string]any{"text": "问题二回答"})
	if status != http.StatusOK {
		t.Fatalf("q2 finish status=%d body=%s", status, raw)
	}
	state = env.getSession(tokenAlice, sid)
	if state.ActiveTurnID != q3.Turn.ID || state.Turns[2].State != "ready" || state.Turns[2].Generation <= q2Gen {
		t.Fatalf("q3 not activated after q2: %+v", state.Turns)
	}
	q3Gen := state.Turns[2].Generation
	status, raw = env.startTurn(tokenAlice, sid, q3.Turn.ID, deviceC, q3Gen)
	if status != http.StatusOK {
		t.Fatalf("q3 start status=%d body=%s", status, raw)
	}
	status, raw = env.finishTurn(tokenAlice, sid, q3.Turn.ID, deviceC, q3Gen, "completed", map[string]any{"text": "问题三回答"})
	if status != http.StatusOK {
		t.Fatalf("q3 finish status=%d body=%s", status, raw)
	}
	state = env.getSession(tokenAlice, sid)
	if state.ActiveTurnID != "" {
		t.Fatalf("activeTurnId not cleared: %q", state.ActiveTurnID)
	}
	if len(state.Messages) != 7 { // 4 user + 3 assistant
		t.Fatalf("expected 7 messages after takeover flow, got %d", len(state.Messages))
	}

	// No active turn => takeover returns NO_ACTIVE_TURN; normal turns still work.
	beforeNoActive := state
	status, raw, _ = env.takeoverTurn(tokenAlice, sid, "req-takeover-none", deviceA, "无活动接管")
	expectError(t, status, raw, http.StatusConflict, codeNoActiveTurn)
	if after := env.getSession(tokenAlice, sid); after.Version != beforeNoActive.Version || len(after.Messages) != len(beforeNoActive.Messages) {
		t.Fatalf("NO_ACTIVE_TURN mutated session")
	}
	status, normal, raw := env.createTurn(tokenAlice, sid, "req-after-takeover", deviceA, "普通新问题")
	if status != http.StatusAccepted || normal.Turn.State != "ready" || normal.Turn.Generation <= q3Gen {
		t.Fatalf("normal turn after drain status=%d accepted=%+v body=%s", status, normal, raw)
	}
}

func TestRemoteStopOnlyCurrentGeneration(t *testing.T) {
	env := newTestEnv(t)
	session := env.createSession(tokenAlice, "停止会话")
	sid := session.ID
	deviceA, deviceB, deviceC := validDeviceA(), validDeviceB(), validDeviceC()

	status, q1, raw := env.createTurn(tokenAlice, sid, "req-stop-01", deviceA, "停止问题一")
	if status != http.StatusAccepted {
		t.Fatalf("q1 status=%d body=%s", status, raw)
	}
	status, _ = env.startTurn(tokenAlice, sid, q1.Turn.ID, deviceA, q1.Turn.Generation)
	if status != http.StatusOK {
		t.Fatalf("q1 start status=%d", status)
	}
	_, q2, _ := env.createTurn(tokenAlice, sid, "req-stop-02", deviceB, "排队问题二")
	_, q3, _ := env.createTurn(tokenAlice, sid, "req-stop-03", deviceC, "排队问题三")

	// Any device of the same user may stop current generation; no assistant message.
	status, raw = env.stopTurn(tokenAlice, sid, q1.Turn.ID, deviceC, q1.Turn.Generation)
	if status != http.StatusOK {
		t.Fatalf("remote stop status=%d body=%s", status, raw)
	}
	stopped := decodeInto[turnResponse](t, raw)
	if stopped.Turn.State != "stopped" || stopped.Turn.AssistantMessageID != "" || stopped.Turn.FinishedAt == nil {
		t.Fatalf("stopped turn unexpected: %+v", stopped)
	}
	state := env.getSession(tokenAlice, sid)
	if state.ActiveTurnID != q2.Turn.ID || state.Turns[1].State != "ready" ||
		state.Turns[1].Generation <= q1.Turn.Generation || len(state.Messages) != 3 {
		t.Fatalf("after stop state unexpected: %+v", state)
	}
	q2Gen := state.Turns[1].Generation

	// Old generation stop/finish cannot touch the newly active turn.
	beforeStale := state
	status, raw = env.stopTurn(tokenAlice, sid, q1.Turn.ID, deviceA, q1.Turn.Generation)
	expectError(t, status, raw, http.StatusConflict, codeTurnStale)
	status, raw = env.stopTurn(tokenAlice, sid, q2.Turn.ID, deviceA, q1.Turn.Generation)
	expectError(t, status, raw, http.StatusConflict, codeTurnStale)
	status, raw = env.stopTurn(tokenAlice, sid, q2.Turn.ID, deviceA, 0)
	expectError(t, status, raw, http.StatusBadRequest, codeInvalidInput)
	status, raw = env.stopTurn(tokenAlice, sid, q2.Turn.ID, "short", q2Gen)
	expectError(t, status, raw, http.StatusBadRequest, codeInvalidInput)
	afterStale := env.getSession(tokenAlice, sid)
	if afterStale.Version != beforeStale.Version || afterStale.ActiveTurnID != q2.Turn.ID ||
		afterStale.Turns[1].State != "ready" || afterStale.Turns[1].Generation != q2Gen {
		t.Fatalf("stale stop changed active turn: %+v", afterStale)
	}

	// Start q2 then stop by current generation; next queued q3 activates.
	status, _ = env.startTurn(tokenAlice, sid, q2.Turn.ID, deviceB, q2Gen)
	if status != http.StatusOK {
		t.Fatalf("q2 start status=%d", status)
	}
	status, raw = env.stopTurn(tokenAlice, sid, q2.Turn.ID, deviceA, q2Gen)
	if status != http.StatusOK {
		t.Fatalf("q2 stop status=%d body=%s", status, raw)
	}
	state = env.getSession(tokenAlice, sid)
	if state.ActiveTurnID != q3.Turn.ID || state.Turns[2].State != "ready" || state.Turns[2].Generation <= q2Gen {
		t.Fatalf("q3 not activated after q2 stop: %+v", state.Turns)
	}
	q3Gen := state.Turns[2].Generation
	status, raw = env.stopTurn(tokenAlice, sid, q2.Turn.ID, deviceB, q2Gen)
	expectError(t, status, raw, http.StatusConflict, codeTurnStale)
	if check := env.getSession(tokenAlice, sid); check.ActiveTurnID != q3.Turn.ID || check.Turns[2].State != "ready" {
		t.Fatalf("old generation stop affected q3")
	}

	status, raw = env.stopTurn(tokenAlice, sid, q3.Turn.ID, deviceB, q3Gen)
	if status != http.StatusOK {
		t.Fatalf("q3 stop status=%d body=%s", status, raw)
	}
	state = env.getSession(tokenAlice, sid)
	if state.ActiveTurnID != "" || len(state.Messages) != 3 {
		t.Fatalf("active/messages after all stopped unexpected: active=%q messages=%d", state.ActiveTurnID, len(state.Messages))
	}
	for _, turn := range state.Turns {
		if turn.State != "stopped" || turn.AssistantMessageID != "" {
			t.Fatalf("turn should be stopped without assistant: %+v", turn)
		}
	}
	status, raw = env.stopTurn(tokenAlice, sid, q3.Turn.ID, deviceB, q3Gen)
	expectError(t, status, raw, http.StatusConflict, codeTurnStale)
}

func TestFinishStatesNoAssistantAndStrictValidation(t *testing.T) {
	env := newTestEnv(t)
	session := env.createSession(tokenAlice, "终态会话")
	sid := session.ID
	deviceA, deviceB := validDeviceA(), validDeviceB()

	_, q1, _ := env.createTurn(tokenAlice, sid, "req-finish-01", deviceA, "问题一")
	_, q2, _ := env.createTurn(tokenAlice, sid, "req-finish-02", deviceB, "问题二")
	status, _ := env.startTurn(tokenAlice, sid, q1.Turn.ID, deviceA, q1.Turn.Generation)
	if status != http.StatusOK {
		t.Fatalf("q1 start status=%d", status)
	}
	beforeInvalid := env.getSession(tokenAlice, sid)
	invalidFinishes := []struct {
		name  string
		extra map[string]any
		state string
	}{
		{"completed missing text", map[string]any{}, "completed"},
		{"completed empty text", map[string]any{"text": ""}, "completed"},
		{"completed whitespace text", map[string]any{"text": " \n\t"}, "completed"},
		{"text too long", map[string]any{"text": strings.Repeat("a", maxTurnTextBytes+1)}, "completed"},
		{"invalid state", map[string]any{"text": "x"}, "done"},
		{"unknown provider", map[string]any{"text": "x", "provider": "openai"}, "completed"},
		{"unknown apiKey", map[string]any{"text": "x", "apiKey": "sk-secret"}, "completed"},
		{"unknown baseVersion", map[string]any{"text": "x", "baseVersion": 1}, "completed"},
		{"sources not array", map[string]any{"text": "x", "sources": "bad"}, "completed"},
	}
	for _, tc := range invalidFinishes {
		t.Run(tc.name, func(t *testing.T) {
			status, raw := env.finishTurn(tokenAlice, sid, q1.Turn.ID, deviceA, q1.Turn.Generation, tc.state, tc.extra)
			expectError(t, status, raw, http.StatusBadRequest, codeInvalidInput)
		})
	}
	// Missing/zero/negative generation and invalid deviceId.
	for _, body := range []any{
		map[string]any{"deviceId": deviceA, "state": "completed", "text": "x"},
		map[string]any{"deviceId": deviceA, "generation": 0, "state": "completed", "text": "x"},
		map[string]any{"deviceId": deviceA, "generation": -1, "state": "completed", "text": "x"},
		map[string]any{"deviceId": "short", "generation": 1, "state": "completed", "text": "x"},
	} {
		status, raw, _ := env.jsonRequest(http.MethodPost, "/v1/study/sessions/"+sid+"/turns/"+q1.Turn.ID+"/finish", tokenAlice, body)
		expectError(t, status, raw, http.StatusBadRequest, codeInvalidInput)
	}
	afterInvalid := env.getSession(tokenAlice, sid)
	if afterInvalid.Version != beforeInvalid.Version || len(afterInvalid.Messages) != len(beforeInvalid.Messages) ||
		afterInvalid.Turns[0].State != "running" {
		t.Fatalf("invalid finish changed session: %+v", afterInvalid)
	}

	// failed finish is terminal, appends no assistant message and activates q2.
	status, raw := env.finishTurn(tokenAlice, sid, q1.Turn.ID, deviceA, q1.Turn.Generation, "failed", map[string]any{})
	if status != http.StatusOK {
		t.Fatalf("failed finish status=%d body=%s", status, raw)
	}
	failed := decodeInto[turnResponse](t, raw)
	if failed.Turn.State != "failed" || failed.Turn.AssistantMessageID != "" || failed.Turn.FinishedAt == nil {
		t.Fatalf("failed finish response unexpected: %+v", failed)
	}
	state := env.getSession(tokenAlice, sid)
	if state.ActiveTurnID != q2.Turn.ID || state.Turns[1].State != "ready" || len(state.Messages) != 2 {
		t.Fatalf("failed finish did not activate queue cleanly: %+v", state)
	}
	q2Gen := state.Turns[1].Generation

	// stopped finish also appends no assistant message even with text/sources.
	status, _ = env.startTurn(tokenAlice, sid, q2.Turn.ID, deviceB, q2Gen)
	if status != http.StatusOK {
		t.Fatalf("q2 start status=%d", status)
	}
	status, raw = env.finishTurn(tokenAlice, sid, q2.Turn.ID, deviceB, q2Gen, "stopped", map[string]any{
		"text": "部分输出", "sources": validSourceList(),
	})
	if status != http.StatusOK {
		t.Fatalf("stopped finish status=%d body=%s", status, raw)
	}
	stopped := decodeInto[turnResponse](t, raw)
	if stopped.Turn.State != "stopped" || stopped.Turn.AssistantMessageID != "" {
		t.Fatalf("stopped finish response unexpected: %+v", stopped)
	}
	state = env.getSession(tokenAlice, sid)
	if state.ActiveTurnID != "" || len(state.Messages) != 2 {
		t.Fatalf("stopped finish appended message or left active: active=%q messages=%d", state.ActiveTurnID, len(state.Messages))
	}
	for _, msg := range state.Messages {
		if msg.Role == "assistant" {
			t.Fatalf("failed/stopped turns wrote assistant message: %+v", msg)
		}
	}

	// Finish without a start (ready active turn) is stale and writes nothing.
	_, q3, _ := env.createTurn(tokenAlice, sid, "req-finish-03", deviceA, "问题三")
	status, raw = env.finishTurn(tokenAlice, sid, q3.Turn.ID, deviceA, q3.Turn.Generation, "completed", map[string]any{"text": "未开始回答"})
	expectError(t, status, raw, http.StatusConflict, codeTurnStale)
	if check := env.getSession(tokenAlice, sid); len(check.Messages) != 3 || check.Turns[2].State != "ready" {
		t.Fatalf("finish on ready turn wrote message or changed state: %+v", check)
	}
}

func TestCrossUserCrossSessionIsolationAndBadIDs(t *testing.T) {
	env := newTestEnv(t)
	session1 := env.createSession(tokenAlice, "会话一")
	session2 := env.createSession(tokenAlice, "会话二")
	status, turn1, raw := env.createTurn(tokenAlice, session1.ID, "req-iso-0001", validDeviceA(), "隔离问题")
	if status != http.StatusAccepted {
		t.Fatalf("turn1 create status=%d body=%s", status, raw)
	}
	bobSession := env.createSession(tokenBob, "bob 会话")

	// Bob gets 404 for every alice session/turn route.
	for _, req := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/v1/study/sessions/" + session1.ID, nil},
		{http.MethodPost, "/v1/study/sessions/" + session1.ID + "/turns", map[string]any{
			"requestId": "req-bob-0001", "deviceId": validDeviceB(), "text": "越权",
		}},
		{http.MethodPost, "/v1/study/sessions/" + session1.ID + "/turns/" + turn1.Turn.ID + "/start", map[string]any{
			"deviceId": validDeviceB(), "generation": turn1.Turn.Generation,
		}},
		{http.MethodPost, "/v1/study/sessions/" + session1.ID + "/turns/" + turn1.Turn.ID + "/finish", map[string]any{
			"deviceId": validDeviceB(), "generation": turn1.Turn.Generation, "state": "completed", "text": "越权",
		}},
		{http.MethodPost, "/v1/study/sessions/" + session1.ID + "/turns/" + turn1.Turn.ID + "/stop", map[string]any{
			"deviceId": validDeviceB(), "generation": turn1.Turn.Generation,
		}},
		{http.MethodPost, "/v1/study/sessions/" + session1.ID + "/takeover", map[string]any{
			"requestId": "req-bob-take", "deviceId": validDeviceB(), "text": "越权接管",
		}},
	} {
		status, body, _ := env.jsonRequest(req.method, req.path, tokenBob, req.body)
		expectError(t, status, body, http.StatusNotFound, codeNotFound)
		if strings.Contains(string(body), env.dir) || strings.Contains(string(body), tokenBob) {
			t.Fatalf("isolation error leaked path/token: %s", body)
		}
	}

	// Bob's list sees only his own session.
	status, raw, _ = env.jsonRequest(http.MethodGet, "/v1/study/sessions", tokenBob, nil)
	if status != http.StatusOK {
		t.Fatalf("bob list status=%d body=%s", status, raw)
	}
	bobList := decodeInto[sessionListResponse](t, raw)
	if bobList.Sessions == nil || len(bobList.Sessions) != 1 || bobList.Sessions[0].ID != bobSession.ID {
		t.Fatalf("bob list leaked alice sessions: %+v", bobList)
	}

	// Bob cannot reference alice's turn from his own session.
	status, raw = env.startTurn(tokenBob, bobSession.ID, turn1.Turn.ID, validDeviceB(), 1)
	expectError(t, status, raw, http.StatusNotFound, codeNotFound)
	// Bob cannot see or use alice's session through cross-session IDs.
	_, bobQueued, _ := env.createTurn(tokenBob, bobSession.ID, "req-bob-active", validDeviceB(), "bob own question")
	status, bobTurn, raw := env.createTurn(tokenBob, bobSession.ID, "req-bob-queue", validDeviceB(), "bob queued")
	if status != http.StatusAccepted {
		t.Fatalf("bob queue status=%d body=%s", status, raw)
	}
	status, raw = env.startTurn(tokenBob, bobSession.ID, bobTurn.Turn.ID, validDeviceB(), 1)
	expectError(t, status, raw, http.StatusConflict, codeTurnStale)
	_ = bobQueued

	// Alice using turn from session1 inside session2 gets 404 on every turn action.
	for _, action := range []string{"start", "finish", "stop"} {
		body := map[string]any{"deviceId": validDeviceA(), "generation": turn1.Turn.Generation}
		if action == "finish" {
			body["state"] = "completed"
			body["text"] = "错会话"
		}
		status, raw, _ := env.jsonRequest(http.MethodPost, "/v1/study/sessions/"+session2.ID+"/turns/"+turn1.Turn.ID+"/"+action, tokenAlice, body)
		expectError(t, status, raw, http.StatusNotFound, codeNotFound)
	}
	// Malformed and nonexistent IDs return 404, never touch a path.
	badPaths := []struct {
		method, path string
		body         any
		wantCode     string
	}{
		{http.MethodGet, "/v1/study/sessions/bad", nil, codeNotFound},
		{http.MethodGet, "/v1/study/sessions/ses_", nil, codeNotFound},
		{http.MethodGet, "/v1/study/sessions/ses_" + strings.Repeat("0", 32), nil, codeNotFound},
		{http.MethodGet, "/v1/study/artifacts/bad", nil, codeArtifactNotFound},
		{http.MethodGet, "/v1/study/artifacts/art_" + strings.Repeat("0", 32), nil, codeArtifactNotFound},
		{http.MethodPost, "/v1/study/sessions/" + session2.ID + "/turns/bad/start", map[string]any{
			"deviceId": validDeviceA(), "generation": 1,
		}, codeNotFound},
		{http.MethodPost, "/v1/study/sessions/" + session2.ID + "/turns/turn_" + strings.Repeat("0", 32) + "/start", map[string]any{
			"deviceId": validDeviceA(), "generation": 1,
		}, codeNotFound},
		{http.MethodGet, "/v1/study/does-not-exist", nil, codeNotFound},
	}
	for _, tc := range badPaths {
		status, raw, _ := env.jsonRequest(tc.method, tc.path, tokenAlice, tc.body)
		expectError(t, status, raw, http.StatusNotFound, tc.wantCode)
		if strings.Contains(string(raw), env.dir) {
			t.Fatalf("404 leaked path: %s", raw)
		}
	}

	// Unauthenticated unknown API path still requires bearer first.
	status, raw, _ = env.jsonRequest(http.MethodGet, "/v1/study/does-not-exist", "", nil)
	expectError(t, status, raw, http.StatusUnauthorized, codeAuthRequired)
	// Wrong methods return fixed 405 JSON and no-store.
	status, raw, _ = env.jsonRequest(http.MethodDelete, "/v1/study/sessions", tokenAlice, nil)
	expectError(t, status, raw, http.StatusMethodNotAllowed, codeMethodNotAllowed)
	status, raw, _ = env.request(http.MethodPost, "/healthz", "", nil, "")
	expectError(t, status, raw, http.StatusMethodNotAllowed, codeMethodNotAllowed)
}

func TestSourcesContractAllKindsAndRejections(t *testing.T) {
	env := newTestEnv(t)
	sid := env.createSession(tokenAlice, "Sources 会话").ID
	device := validDeviceA()

	// Valid all four kinds preserved on assistant message.
	_, q1, _ := env.createTurn(tokenAlice, sid, "req-sources-01", device, "带来源的问题")
	status, _ := env.startTurn(tokenAlice, sid, q1.Turn.ID, device, q1.Turn.Generation)
	if status != http.StatusOK {
		t.Fatalf("start status=%d", status)
	}
	status, raw := env.finishTurn(tokenAlice, sid, q1.Turn.ID, device, q1.Turn.Generation, "completed", map[string]any{
		"text": "带来源的回答", "sources": validSourceList(),
	})
	if status != http.StatusOK {
		t.Fatalf("valid sources finish status=%d body=%s", status, raw)
	}
	status, raw, _ = env.jsonRequest(http.MethodGet, "/v1/study/sessions/"+sid, tokenAlice, nil)
	session := decodeInto[Session](t, raw)
	if status != http.StatusOK || len(session.Messages) != 2 {
		t.Fatalf("session with sources unexpected status=%d session=%+v", status, session)
	}
	userMsg, assistantMsg := session.Messages[0], session.Messages[1]
	if userMsg.Sources == nil || len(userMsg.Sources) != 0 || userMsg.Attachments == nil || len(userMsg.Attachments) != 0 {
		t.Fatalf("user message empty arrays unexpected: %+v", userMsg)
	}
	if len(assistantMsg.Sources) != 4 || assistantMsg.Sources[0].Kind != "web" ||
		assistantMsg.Sources[1].ResourceID != "1007" || assistantMsg.Sources[1].Href != "" ||
		assistantMsg.Sources[2].Kind != "catalog_ebook" || assistantMsg.Sources[3].DocumentID != strings.Repeat("b", 32) ||
		assistantMsg.Sources[3].Location == nil || *assistantMsg.Sources[3].Location != 2 ||
		assistantMsg.Sources[1].Revision != strings.Repeat("a", 64) {
		t.Fatalf("sources not preserved: %+v", assistantMsg.Sources)
	}
	for _, banned := range []string{`"body"`, `"quote"`, `"provider"`, `"apiKey"`, `"toolArgs"`} {
		if strings.Contains(string(raw), banned) {
			t.Fatalf("source output contains banned field %s: %s", banned, raw)
		}
	}

	// No retrieval => sources [] stable on assistant message (omitted and explicit).
	for i, extra := range []map[string]any{
		{"text": "无来源回答一"},
		{"text": "无来源回答二", "sources": []Source{}},
	} {
		reqID := fmt.Sprintf("req-sources-empty-%d", i)
		status, turn, raw := env.createTurn(tokenAlice, sid, reqID, device, "无来源问题")
		if status != http.StatusAccepted || turn.Turn.State != "ready" {
			t.Fatalf("empty source turn status=%d accepted=%+v body=%s", status, turn, raw)
		}
		status, _ = env.startTurn(tokenAlice, sid, turn.Turn.ID, device, turn.Turn.Generation)
		if status != http.StatusOK {
			t.Fatalf("empty source start status=%d", status)
		}
		status, raw = env.finishTurn(tokenAlice, sid, turn.Turn.ID, device, turn.Turn.Generation, "completed", extra)
		if status != http.StatusOK {
			t.Fatalf("empty source finish status=%d body=%s", status, raw)
		}
		got := env.getSession(tokenAlice, sid)
		last := got.Messages[len(got.Messages)-1]
		if last.Sources == nil || len(last.Sources) != 0 || last.Attachments == nil {
			t.Fatalf("empty sources not []: %+v", last)
		}
	}
	status, raw, _ = env.jsonRequest(http.MethodGet, "/v1/study/sessions/"+sid, tokenAlice, nil)
	if !strings.Contains(string(raw), `"sources":[]`) {
		t.Fatalf("session JSON missing stable empty sources array: %s", raw)
	}

	// Exactly 20 sources are allowed.
	twenty := make([]Source, 0, 20)
	for i := 1; i <= 20; i++ {
		twenty = append(twenty, Source{
			ID: fmt.Sprintf("s%d", i), Kind: "web", Title: fmt.Sprintf("来源%d", i),
			Href: fmt.Sprintf("https://example.invalid/doc/%d", i),
		})
	}
	status, q20, raw := env.createTurn(tokenAlice, sid, "req-sources-20", device, "二十条来源")
	if status != http.StatusAccepted || q20.Turn.State != "ready" {
		t.Fatalf("20 sources turn status=%d accepted=%+v body=%s", status, q20, raw)
	}
	status, _ = env.startTurn(tokenAlice, sid, q20.Turn.ID, device, q20.Turn.Generation)
	if status != http.StatusOK {
		t.Fatalf("start 20 sources status=%d", status)
	}
	status, raw = env.finishTurn(tokenAlice, sid, q20.Turn.ID, device, q20.Turn.Generation, "completed", map[string]any{
		"text": "二十条", "sources": twenty,
	})
	if status != http.StatusOK {
		t.Fatalf("20 sources finish status=%d body=%s", status, raw)
	}
	if got := env.getSession(tokenAlice, sid); len(got.Messages[len(got.Messages)-1].Sources) != 20 {
		t.Fatalf("20 sources not stored: %d", len(got.Messages[len(got.Messages)-1].Sources))
	}

	// Invalid source shapes must be rejected 400 and never write assistant message.
	runInvalid := func(t *testing.T, sources any) {
		t.Helper()
		fresh := env.createSession(tokenAlice, t.Name()).ID
		_, active, _ := env.createTurn(tokenAlice, fresh, "req-invalid-src-1", device, "问题")
		startStatus, _ := env.startTurn(tokenAlice, fresh, active.Turn.ID, device, active.Turn.Generation)
		if startStatus != http.StatusOK {
			t.Fatalf("start status=%d", startStatus)
		}
		status, raw := env.finishTurn(tokenAlice, fresh, active.Turn.ID, device, active.Turn.Generation, "completed", map[string]any{
			"text": "回答", "sources": sources,
		})
		expectError(t, status, raw, http.StatusBadRequest, codeInvalidInput)
		got := env.getSession(tokenAlice, fresh)
		if len(got.Messages) != 1 || got.Turns[0].AssistantMessageID != "" ||
			got.Turns[0].State != "running" || got.Version != 3 {
			t.Fatalf("invalid sources changed session: %+v", got)
		}
		if strings.Contains(string(raw), env.dir) || strings.Contains(string(raw), tokenAlice) {
			t.Fatalf("invalid source error leaked: %s", raw)
		}
	}

	base := func() map[string]any {
		return map[string]any{"id": "s1", "kind": "web", "title": "标题", "href": "https://example.invalid/a"}
	}
	invalidCases := map[string]any{
		"missing id":             map[string]any{"kind": "web", "title": "标题", "href": "https://example.invalid/a"},
		"empty id":               map[string]any{"id": "", "kind": "web", "title": "标题", "href": "https://example.invalid/a"},
		"unsafe id":              map[string]any{"id": "a/b", "kind": "web", "title": "标题", "href": "https://example.invalid/a"},
		"id too long":            map[string]any{"id": strings.Repeat("s", 41), "kind": "web", "title": "标题", "href": "https://example.invalid/a"},
		"missing title":          map[string]any{"id": "s1", "kind": "web", "href": "https://example.invalid/a"},
		"whitespace title":       map[string]any{"id": "s1", "kind": "web", "title": "  ", "href": "https://example.invalid/a"},
		"title too long":         map[string]any{"id": "s1", "kind": "web", "title": strings.Repeat("题", 101), "href": "https://example.invalid/a"},
		"missing kind":           map[string]any{"id": "s1", "title": "标题", "href": "https://example.invalid/a"},
		"unknown kind":           map[string]any{"id": "s1", "kind": "local", "title": "标题", "href": "https://example.invalid/a"},
		"web missing href":       map[string]any{"id": "s1", "kind": "web", "title": "标题"},
		"javascript href":        map[string]any{"id": "s1", "kind": "web", "title": "标题", "href": "javascript:alert(1)"},
		"data href":              map[string]any{"id": "s1", "kind": "web", "title": "标题", "href": "data:text/html,<b>x</b>"},
		"file href":              map[string]any{"id": "s1", "kind": "web", "title": "标题", "href": "file:///etc/passwd"},
		"ftp href":               map[string]any{"id": "s1", "kind": "web", "title": "标题", "href": "ftp://example.com/a"},
		"relative href":          map[string]any{"id": "s1", "kind": "web", "title": "标题", "href": "/relative/path"},
		"userinfo href":          map[string]any{"id": "s1", "kind": "web", "title": "标题", "href": "https://user:pass@example.com/a"},
		"token query href":       map[string]any{"id": "s1", "kind": "web", "title": "标题", "href": "https://example.com/a?token=abc"},
		"api key query href":     map[string]any{"id": "s1", "kind": "web", "title": "标题", "href": "https://example.com/a?api_key=xyz"},
		"bearer query href":      map[string]any{"id": "s1", "kind": "web", "title": "标题", "href": "https://example.com/a?q=Bearer%20abc"},
		"space in href":          map[string]any{"id": "s1", "kind": "web", "title": "标题", "href": "https://example.com/with space"},
		"catalog missing resId":  map[string]any{"id": "s1", "kind": "catalog_file", "title": "标题"},
		"catalog numeric resId":  map[string]any{"id": "s1", "kind": "catalog_file", "title": "标题", "resourceId": "abc"},
		"ebook negative resId":   map[string]any{"id": "s1", "kind": "catalog_ebook", "title": "标题", "resourceId": "-1"},
		"catalog resId number":   map[string]any{"id": "s1", "kind": "catalog_file", "title": "标题", "resourceId": 1007},
		"catalog resId too long": map[string]any{"id": "s1", "kind": "catalog_file", "title": "标题", "resourceId": strings.Repeat("1", 33)},
		"knowledge missing doc":  map[string]any{"id": "s1", "kind": "knowledge", "title": "标题"},
		"knowledge short docId":  map[string]any{"id": "s1", "kind": "knowledge", "title": "标题", "documentId": strings.Repeat("a", 31)},
		"knowledge upper docId":  map[string]any{"id": "s1", "kind": "knowledge", "title": "标题", "documentId": strings.Repeat("A", 32)},
		"knowledge nonhex docId": map[string]any{"id": "s1", "kind": "knowledge", "title": "标题", "documentId": strings.Repeat("g", 32)},
		"revision short":         map[string]any{"id": "s1", "kind": "catalog_file", "title": "标题", "resourceId": "1", "revision": strings.Repeat("a", 63)},
		"revision uppercase":     map[string]any{"id": "s1", "kind": "catalog_file", "title": "标题", "resourceId": "1", "revision": strings.Repeat("A", 64)},
		"location negative":      map[string]any{"id": "s1", "kind": "knowledge", "title": "标题", "documentId": strings.Repeat("a", 32), "location": -1},
		"unknown source field":   func() map[string]any { m := base(); m["body"] = "原文引用"; return m }(),
		"unknown provider field": func() map[string]any { m := base(); m["provider"] = "openai"; return m }(),
	}
	for name, src := range invalidCases {
		t.Run(name, func(t *testing.T) { runInvalid(t, []any{src}) })
	}
	t.Run("duplicate id", func(t *testing.T) {
		runInvalid(t, []any{base(), base()})
	})
	t.Run("more than 20", func(t *testing.T) {
		many := make([]any, 0, 21)
		for i := 1; i <= 21; i++ {
			many = append(many, map[string]any{
				"id": fmt.Sprintf("s%d", i), "kind": "web",
				"title": fmt.Sprintf("来源%d", i), "href": fmt.Sprintf("https://example.invalid/%d", i),
			})
		}
		runInvalid(t, many)
	})
}
