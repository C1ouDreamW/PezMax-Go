package studysync

import (
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"
)

func completeTurn(t *testing.T, env *testEnv, sid, tid, device, answer string) {
	t.Helper()
	state := env.getSession(tokenAlice, sid)
	idx := findTurnIndex(&state, tid)
	if idx < 0 {
		t.Fatalf("turn %s missing before start", tid)
	}
	generation := state.Turns[idx].Generation
	if status, raw := env.startTurn(tokenAlice, sid, tid, device, generation); status != http.StatusOK {
		t.Fatalf("start turn status=%d body=%s", status, raw)
	}
	if status, raw := env.finishTurn(tokenAlice, sid, tid, device, generation, "completed", map[string]any{"text": answer}); status != http.StatusOK {
		t.Fatalf("finish turn status=%d body=%s", status, raw)
	}
}

func TestRewriteReplacesLatestTurnAndPreservesConsistency(t *testing.T) {
	env := newTestEnv(t)
	deviceA, deviceB := validDeviceA(), validDeviceB()
	session := env.createSession(tokenAlice, "新会话")
	sid := session.ID
	_, first, raw := env.createTurn(tokenAlice, sid, "req-rewrite-01", deviceA, "请帮我梳理离散数学期末复习重点")
	if first.Turn.State != "ready" || first.Version != 2 {
		t.Fatalf("first turn unexpected: %+v", first)
	}
	// First request on a default session gets a useful persisted title.
	if got := env.getSession(tokenAlice, sid); got.Title != "请帮我梳理离散数学期末复习重点" {
		t.Fatalf("default session was not titled from first request: %q", got.Title)
	}
	completeTurn(t, env, sid, first.Turn.ID, deviceA, "第一版回答")
	beforeRewrite := env.getSession(tokenAlice, sid)
	if len(beforeRewrite.Turns) != 1 || len(beforeRewrite.Messages) != 2 {
		t.Fatalf("completed first turn unexpected: %+v", beforeRewrite)
	}

	// Assistant rewrite: omit text, replace the latest terminal turn with a new ready turn.
	status, raw, _ := env.jsonRequest(http.MethodPost, "/v1/study/sessions/"+sid+"/turns/"+first.Turn.ID+"/rewrite", tokenBob, map[string]any{"requestId": "req-rewrite-02", "deviceId": deviceB})
	expectError(t, status, raw, http.StatusNotFound, codeNotFound)
	status, raw, _ = env.jsonRequest(http.MethodPost, "/v1/study/sessions/"+sid+"/turns/"+first.Turn.ID+"/rewrite", tokenAlice, map[string]any{"requestId": "req-rewrite-02", "deviceId": deviceB})
	if status != http.StatusAccepted {
		t.Fatalf("rewrite status=%d body=%s", status, raw)
	}
	rewritten := decodeInto[turnAcceptedResponse](t, raw)
	if rewritten.Turn.ID == first.Turn.ID || rewritten.Turn.State != "ready" || rewritten.Turn.OriginDeviceID != deviceB || rewritten.Version != beforeRewrite.Version+1 {
		t.Fatalf("rewrite response unexpected: %+v", rewritten)
	}
	state := env.getSession(tokenAlice, sid)
	if len(state.Turns) != 1 || state.Turns[0].ID != rewritten.Turn.ID || state.ActiveTurnID != rewritten.Turn.ID ||
		len(state.Messages) != 1 || state.Messages[0].TurnID != rewritten.Turn.ID || state.Messages[0].Text != "请帮我梳理离散数学期末复习重点" ||
		state.Messages[0].ID == beforeRewrite.Messages[0].ID || state.Title != "请帮我梳理离散数学期末复习重点" {
		t.Fatalf("rewrite state unexpected: %+v", state)
	}
	// Replaying the rewrite request id is idempotent.
	status, raw, _ = env.jsonRequest(http.MethodPost, "/v1/study/sessions/"+sid+"/turns/"+first.Turn.ID+"/rewrite", tokenAlice, map[string]any{"requestId": "req-rewrite-02", "deviceId": deviceB})
	expectError(t, status, raw, http.StatusNotFound, codeNotFound)
	status, raw, _ = env.jsonRequest(http.MethodPost, "/v1/study/sessions/"+sid+"/turns/"+rewritten.Turn.ID+"/rewrite", tokenAlice, map[string]any{"requestId": "req-rewrite-02", "deviceId": deviceB})
	replay := decodeInto[turnAcceptedResponse](t, raw)
	if status != http.StatusAccepted || !replay.Replayed || replay.Version != state.Version {
		t.Fatalf("rewrite replay status=%d body=%s", status, raw)
	}
	// A ready/running turn cannot be rewritten in place.
	status, raw, _ = env.jsonRequest(http.MethodPost, "/v1/study/sessions/"+sid+"/turns/"+rewritten.Turn.ID+"/rewrite", tokenAlice, map[string]any{"requestId": "req-rewrite-03", "deviceId": deviceA})
	expectError(t, status, raw, http.StatusConflict, codeTurnStale)

	// Edit-and-resend: replace user's request with modified text in the same first turn.
	completeTurn(t, env, sid, rewritten.Turn.ID, deviceB, "第二版回答")
	status, raw, _ = env.jsonRequest(http.MethodPost, "/v1/study/sessions/"+sid+"/turns/"+rewritten.Turn.ID+"/rewrite", tokenAlice, map[string]any{
		"requestId": "req-rewrite-04", "deviceId": deviceA, "text": "  请只梳理概率论重点  ",
	})
	if status != http.StatusAccepted {
		t.Fatalf("edited resend status=%d body=%s", status, raw)
	}
	edited := decodeInto[turnAcceptedResponse](t, raw)
	state = env.getSession(tokenAlice, sid)
	if len(state.Turns) != 1 || len(state.Messages) != 1 || state.Messages[0].Text != "  请只梳理概率论重点  " ||
		state.Title != "请只梳理概率论重点" || state.Turns[0].Generation < 1 {
		t.Fatalf("edited resend state unexpected: %+v", state)
	}
	// Earlier turns become immutable once another turn exists.
	completeTurn(t, env, sid, edited.Turn.ID, deviceA, "修改后的回答")
	_, second, _ := env.createTurn(tokenAlice, sid, "req-rewrite-05", deviceB, "追加问题")
	status, raw, _ = env.jsonRequest(http.MethodPost, "/v1/study/sessions/"+sid+"/turns/"+edited.Turn.ID+"/rewrite", tokenAlice, map[string]any{"requestId": "req-rewrite-06", "deviceId": deviceA})
	expectError(t, status, raw, http.StatusConflict, codeTurnStale)
	if len(env.getSession(tokenAlice, sid).Turns) != 2 || env.getSession(tokenAlice, sid).ActiveTurnID != second.Turn.ID {
		t.Fatalf("rejected rewrite changed session")
	}
}

func TestSessionTitleFromTextBoundsAndWhitespace(t *testing.T) {
	if got := sessionTitleFromText("  # 请帮我\n 梳理  离散数学  "); got != "请帮我 梳理 离散数学" {
		t.Fatalf("title normalization unexpected: %q", got)
	}
	if got := sessionTitleFromText(" \n # "); got != "新的学习会话" {
		t.Fatalf("empty title fallback unexpected: %q", got)
	}
	long := sessionTitleFromText(strings.Repeat("📐", 50))
	if utf8.RuneCountInString(long) != 28 || !strings.HasSuffix(long, "…") {
		t.Fatalf("long unicode title not bounded: %q", long)
	}
}
