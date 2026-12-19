package studysync

import (
	"net/http"
	"testing"
)

func listSessionIDs(t *testing.T, env *testEnv) []string {
	t.Helper()
	status, raw, _ := env.jsonRequest(http.MethodGet, "/v1/study/sessions", tokenAlice, nil)
	if status != http.StatusOK {
		t.Fatalf("list sessions status=%d body=%s", status, raw)
	}
	list := decodeInto[sessionListResponse](t, raw)
	ids := make([]string, 0, len(list.Sessions))
	for _, session := range list.Sessions {
		ids = append(ids, session.ID)
	}
	return ids
}

func TestSessionRenameDeleteAndPersistentDragOrder(t *testing.T) {
	env := newTestEnv(t)
	s1 := env.createSession(tokenAlice, "第一会话")
	s2 := env.createSession(tokenAlice, "第二会话")
	s3 := env.createSession(tokenAlice, "第三会话")
	if got := listSessionIDs(t, env); len(got) != 3 || got[0] != s3.ID || got[1] != s2.ID || got[2] != s1.ID {
		t.Fatalf("new sessions should prepend in creation order: %v", got)
	}
	// Rename trims title, persists across devices and bumps only that session's version.
	status, raw, _ := env.jsonRequest(http.MethodPatch, "/v1/study/sessions/"+s1.ID, tokenAlice2, map[string]any{"title": "  线性代数复习  "})
	if status != http.StatusOK {
		t.Fatalf("rename status=%d body=%s", status, raw)
	}
	renamed := decodeInto[Session](t, raw)
	if renamed.Title != "线性代数复习" || renamed.Version != 2 || env.getSession(tokenAlice, s1.ID).Title != "线性代数复习" {
		t.Fatalf("rename unexpected: %+v", renamed)
	}
	for _, invalid := range []map[string]any{{}, {"title": "   "}, {"title": ""}, {"title": string(make([]byte, maxSessionTitleBytes+1))}} {
		status, raw, _ = env.jsonRequest(http.MethodPatch, "/v1/study/sessions/"+s1.ID, tokenAlice, invalid)
		expectError(t, status, raw, http.StatusBadRequest, codeInvalidInput)
	}
	status, raw, _ = env.jsonRequest(http.MethodPatch, "/v1/study/sessions/"+s1.ID, tokenBob, map[string]any{"title": "越权"})
	expectError(t, status, raw, http.StatusNotFound, codeNotFound)
	// Persisted manual order wins over recency, including after restart.
	order := []string{s2.ID, s3.ID, s1.ID}
	status, raw, _ = env.jsonRequest(http.MethodPut, "/v1/study/sessions/order", tokenAlice, map[string]any{"ids": order})
	if status != http.StatusOK {
		t.Fatalf("reorder status=%d body=%s", status, raw)
	}
	got := listSessionIDs(t, env)
	if len(got) != 3 || got[0] != s2.ID || got[1] != s3.ID || got[2] != s1.ID {
		t.Fatalf("order not applied: %v", got)
	}
	restarted := newTestEnvWithOptions(t, envOptions{dir: env.dir})
	got = listSessionIDs(t, restarted)
	if len(got) != 3 || got[0] != s2.ID || got[1] != s3.ID || got[2] != s1.ID {
		t.Fatalf("order not durable after restart: %v", got)
	}
	// Stale reorder cannot hide or invent a session; duplicate ids are invalid.
	status, raw, _ = restarted.jsonRequest(http.MethodPut, "/v1/study/sessions/order", tokenAlice, map[string]any{"ids": []string{s2.ID, s1.ID}})
	expectError(t, status, raw, http.StatusConflict, codeRevisionConflict)
	status, raw, _ = restarted.jsonRequest(http.MethodPut, "/v1/study/sessions/order", tokenAlice, map[string]any{"ids": []string{s2.ID, s2.ID, s1.ID}})
	expectError(t, status, raw, http.StatusBadRequest, codeInvalidInput)
	if now := listSessionIDs(t, restarted); now[0] != s2.ID || now[1] != s3.ID || now[2] != s1.ID {
		t.Fatalf("rejected reorder changed list: %v", now)
	}
	// Active sessions must be stopped before deletion; other users always see 404.
	status, raw, _ = restarted.jsonRequest(http.MethodDelete, "/v1/study/sessions/"+s2.ID, tokenBob, nil)
	expectError(t, status, raw, http.StatusNotFound, codeNotFound)
	_, q, _ := restarted.createTurn(tokenAlice, s2.ID, "req-manage-01", validDeviceA(), "活动回合")
	status, raw, _ = restarted.jsonRequest(http.MethodDelete, "/v1/study/sessions/"+s2.ID, tokenAlice, nil)
	expectError(t, status, raw, http.StatusConflict, codeTurnStale)
	if status, raw = restarted.stopTurn(tokenAlice, s2.ID, q.Turn.ID, validDeviceA(), q.Turn.Generation); status != http.StatusOK {
		t.Fatalf("stop before delete status=%d body=%s", status, raw)
	}
	status, raw, _ = restarted.jsonRequest(http.MethodDelete, "/v1/study/sessions/"+s2.ID, tokenAlice, nil)
	if status != http.StatusOK {
		t.Fatalf("delete terminal session status=%d body=%s", status, raw)
	}
	got = listSessionIDs(t, restarted)
	if len(got) != 2 || got[0] != s3.ID || got[1] != s1.ID {
		t.Fatalf("delete did not remove session and preserve remaining order: %v", got)
	}
	status, raw, _ = restarted.jsonRequest(http.MethodGet, "/v1/study/sessions/"+s2.ID, tokenAlice, nil)
	expectError(t, status, raw, http.StatusNotFound, codeNotFound)
}
