package studysync

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestRestartRecoversMemorySessionsTurnsAndArtifacts(t *testing.T) {
	first := newTestEnv(t)
	aliceDir := userDirForKey(t, first, issuerPlatform, "101")

	courses, prefs := sampleCourseAndPrefs()
	payload := memoryPayload(0, "重启恢复专业", courses, prefs)
	payload["grade"] = map[string]any{"value": "大三", "asOfTerm": "2027春"}
	status, raw, _ := first.jsonRequest(http.MethodPut, "/v1/study/memory", tokenAlice, payload)
	if status != http.StatusOK {
		t.Fatalf("seed memory status=%d body=%s", status, raw)
	}
	memoryBefore := decodeInto[MemoryDocument](t, raw)

	status, artRaw, _ := first.uploadArtifact(tokenAlice, "persist.txt", "持久附件", []byte("persistent artifact bytes 123"))
	if status != http.StatusCreated {
		t.Fatalf("seed artifact status=%d body=%s", status, artRaw)
	}
	artifact := decodeInto[ArtifactMetadata](t, artRaw)

	session := first.createSession(tokenAlice, "持久会话")
	sid := session.ID
	_, q1, _ := first.createTurn(tokenAlice, sid, "req-persist-01", validDeviceA(), "重启前已回答")
	status, _ = first.startTurn(tokenAlice, sid, q1.Turn.ID, validDeviceA(), q1.Turn.Generation)
	if status != http.StatusOK {
		t.Fatalf("q1 start status=%d", status)
	}
	status, raw = first.finishTurn(tokenAlice, sid, q1.Turn.ID, validDeviceA(), q1.Turn.Generation, "completed", map[string]any{
		"text": "重启前回答", "sources": validSourceList(), "attachments": []string{artifact.ID},
	})
	if status != http.StatusOK {
		t.Fatalf("q1 finish status=%d body=%s", status, raw)
	}
	_, q2, _ := first.createTurn(tokenAlice, sid, "req-persist-02", validDeviceA(), "重启后待执行")
	_, q3, _ := first.createTurn(tokenAlice, sid, "req-persist-03", validDeviceB(), "重启后排队")
	if q2.Turn.State != "ready" || q3.Turn.State != "queued" {
		t.Fatalf("pre-restart active/queued unexpected: q2=%+v q3=%+v", q2.Turn, q3.Turn)
	}
	sessionBefore := first.getSession(tokenAlice, sid)

	// Remove memory.md to prove recovery regenerates it from JSON on restart.
	if err := os.Remove(filepath.Join(aliceDir, "memory.md")); err != nil {
		t.Fatalf("remove memory.md: %v", err)
	}
	if _, err := os.Stat(filepath.Join(aliceDir, "memory.md")); !os.IsNotExist(err) {
		t.Fatalf("memory.md still exists after remove")
	}

	// New process/server instance on the same single-writer data directory.
	second := newTestEnvWithOptions(t, envOptions{dir: first.dir})
	afterMemory := second.memoryState(tokenAlice)
	if afterMemory.Revision != memoryBefore.Revision || afterMemory.Major != memoryBefore.Major ||
		afterMemory.Grade == nil || afterMemory.Grade.Value != "大三" || len(afterMemory.Courses) != 1 ||
		afterMemory.Preferences[0].Value != memoryBefore.Preferences[0].Value || !afterMemory.Enabled {
		t.Fatalf("memory not recovered: %+v", afterMemory)
	}
	// Markdown projection recovered from JSON.
	status, mdRaw, _ := second.request(http.MethodGet, "/v1/study/memory.md", tokenAlice, nil, "")
	if status != http.StatusOK || !containsAll(string(mdRaw), "重启恢复专业", "大三", "2027春", "高等数学", "修订：1") {
		t.Fatalf("markdown not recovered status=%d body=%s", status, mdRaw)
	}
	if data, err := os.ReadFile(filepath.Join(aliceDir, "memory.md")); err != nil || string(data) != string(mdRaw) {
		t.Fatalf("memory.md not rewritten on recovery err=%v", err)
	}
	status, ctxRaw, _ := second.jsonRequest(http.MethodGet, "/v1/study/memory/context", tokenAlice, nil)
	if status != http.StatusOK {
		t.Fatalf("context after restart status=%d body=%s", status, ctxRaw)
	}
	ctx := decodeInto[memoryContextEnabled](t, ctxRaw)
	if !ctx.Enabled || ctx.Memory.Major != "重启恢复专业" || ctx.Markdown != string(mdRaw) {
		t.Fatalf("context not recovered: %+v", ctx)
	}

	sessionAfter := second.getSession(tokenAlice, sid)
	if sessionAfter.Version != sessionBefore.Version || len(sessionAfter.Messages) != len(sessionBefore.Messages) ||
		len(sessionAfter.Turns) != len(sessionBefore.Turns) || sessionAfter.ActiveTurnID != q2.Turn.ID {
		t.Fatalf("session not recovered: before=%+v after=%+v", sessionBefore, sessionAfter)
	}
	var assistant *Message
	for i := range sessionAfter.Messages {
		if sessionAfter.Messages[i].Role == "assistant" {
			assistant = &sessionAfter.Messages[i]
			break
		}
	}
	if assistant == nil || assistant.Text != "重启前回答" || len(assistant.Sources) != 4 ||
		len(assistant.Attachments) != 1 || assistant.Attachments[0] != artifact {
		t.Fatalf("assistant/sources/attachments not recovered: %+v", assistant)
	}
	if sessionAfter.Turns[1].ID != q2.Turn.ID || sessionAfter.Turns[1].State != "ready" ||
		sessionAfter.Turns[2].ID != q3.Turn.ID || sessionAfter.Turns[2].State != "queued" {
		t.Fatalf("turns not recovered: %+v", sessionAfter.Turns)
	}
	status, listRaw, _ := second.jsonRequest(http.MethodGet, "/v1/study/sessions", tokenAlice, nil)
	if status != http.StatusOK {
		t.Fatalf("session list after restart status=%d body=%s", status, listRaw)
	}
	list := decodeInto[sessionListResponse](t, listRaw)
	if len(list.Sessions) != 1 || list.Sessions[0].ID != sid || list.Sessions[0].ActiveTurnID != q2.Turn.ID {
		t.Fatalf("session list not recovered: %+v", list)
	}

	status, dlBytes, headers := second.downloadArtifact(tokenAlice, artifact.ID)
	if status != http.StatusOK || !bytes.Equal(dlBytes, []byte("persistent artifact bytes 123")) ||
		headers.Get("Content-Type") != artifact.MediaType {
		t.Fatalf("artifact not recovered status=%d bytes=%q headers=%v", status, dlBytes, headers)
	}
	if meta, _, err := second.server.readArtifactMeta(userKeyForIdentity(t, issuerPlatform, "101"), artifact.ID); err != nil || meta != artifact {
		t.Fatalf("artifact sidecar not recovered: meta=%+v err=%v", meta, err)
	}

	// Operations continue after restart with revision/generation continuity.
	status, raw, _ = second.jsonRequest(http.MethodPut, "/v1/study/memory", tokenAlice, memoryPayload(memoryBefore.Revision, "重启后更新", nil, nil))
	if status != http.StatusOK {
		t.Fatalf("post-restart memory update status=%d body=%s", status, raw)
	}
	if updated := decodeInto[MemoryDocument](t, raw); updated.Revision != memoryBefore.Revision+1 || updated.Major != "重启后更新" {
		t.Fatalf("post-restart memory update unexpected: %+v", updated)
	}
	status, _ = second.startTurn(tokenAlice, sid, q2.Turn.ID, validDeviceA(), q2.Turn.Generation)
	if status != http.StatusOK {
		t.Fatalf("q2 start after restart status=%d", status)
	}
	status, raw = second.finishTurn(tokenAlice, sid, q2.Turn.ID, validDeviceA(), q2.Turn.Generation, "completed", map[string]any{"text": "重启后第一答"})
	if status != http.StatusOK {
		t.Fatalf("q2 finish after restart status=%d body=%s", status, raw)
	}
	state := second.getSession(tokenAlice, sid)
	if state.ActiveTurnID != q3.Turn.ID || state.Turns[2].State != "ready" || state.Turns[2].Generation <= q2.Turn.Generation {
		t.Fatalf("queue did not activate with monotonic generation after restart: %+v", state.Turns)
	}
}

func userKeyForIdentity(t *testing.T, issuer, subject string) string {
	t.Helper()
	key, ok := userKeyForMust(issuer, subject)
	if !ok {
		t.Fatal("userKeyFor failed")
	}
	return key
}

func containsAll(haystack string, needles ...string) bool {
	for _, needle := range needles {
		found := false
		for i := 0; i+len(needle) <= len(haystack); i++ {
			if haystack[i:i+len(needle)] == needle {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
