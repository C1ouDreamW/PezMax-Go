package studysync

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant"
)

func userKeyForMust(issuer, subject string) (string, bool) {
	return userKeyFor(assistant.Identity{Issuer: issuer, Subject: subject})
}

type httpResult struct {
	status int
	body   []byte
}

func concurrentJSONRequests(t *testing.T, env *testEnv, method, path, token string, payloads [][]byte) []httpResult {
	t.Helper()
	results := make([]httpResult, len(payloads))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range payloads {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			req, err := http.NewRequestWithContext(context.Background(), method, env.httpSrv.URL+path, strings.NewReader(string(payloads[idx])))
			if err != nil {
				results[idx] = httpResult{status: -1, body: []byte(err.Error())}
				return
			}
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", "application/json")
			resp, err := env.httpSrv.Client().Do(req)
			if err != nil {
				results[idx] = httpResult{status: -2, body: []byte(err.Error())}
				return
			}
			defer resp.Body.Close()
			data := make([]byte, 0, 256)
			buf := make([]byte, 1024)
			for {
				n, err := resp.Body.Read(buf)
				if n > 0 {
					data = append(data, buf[:n]...)
				}
				if err != nil {
					break
				}
			}
			results[idx] = httpResult{status: resp.StatusCode, body: data}
		}(i)
	}
	close(start)
	wg.Wait()
	return results
}

func TestConcurrentMemoryRevisionLock(t *testing.T) {
	env := newTestEnv(t)
	const workers = 8
	payloads := make([][]byte, workers)
	for i := 0; i < workers; i++ {
		data, err := json.Marshal(memoryPayload(0, "并发专业-"+string(rune('A'+i)), nil, nil))
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		payloads[i] = data
	}
	results := concurrentJSONRequests(t, env, http.MethodPut, "/v1/study/memory", tokenAlice, payloads)
	successIndex := -1
	for i, res := range results {
		switch res.status {
		case http.StatusOK:
			if successIndex >= 0 {
				t.Fatalf("multiple concurrent writes succeeded: %d and %d", successIndex, i)
			}
			successIndex = i
			doc := decodeInto[MemoryDocument](t, res.body)
			if doc.Revision != 1 {
				t.Fatalf("successful concurrent write revision=%d", doc.Revision)
			}
		case http.StatusConflict:
			rev := expectError(t, res.status, res.body, http.StatusConflict, codeRevisionConflict)
			if rev == nil || *rev != 1 {
				t.Fatalf("conflict currentRevision=%v want 1", rev)
			}
		default:
			t.Fatalf("unexpected concurrent status=%d body=%s", res.status, res.body)
		}
	}
	if successIndex < 0 {
		t.Fatalf("no concurrent write succeeded: %+v", results)
	}
	final := env.memoryState(tokenAlice)
	if final.Revision != 1 || final.Major != "并发专业-"+string(rune('A'+successIndex)) {
		t.Fatalf("final memory does not match winning write: %+v success=%d", final, successIndex)
	}
	// On-disk JSON is a complete valid document, never torn by concurrency.
	jsonBytes, err := os.ReadFile(filepath.Join(userDirForKey(t, env, issuerPlatform, "101"), "memory.json"))
	if err != nil {
		t.Fatalf("read memory.json: %v", err)
	}
	if onDisk := decodeInto[MemoryDocument](t, jsonBytes); onDisk.Revision != 1 || onDisk.Major != final.Major {
		t.Fatalf("on-disk memory differs after concurrent writes: %+v", onDisk)
	}
}

func TestConcurrentTurnRequestIdempotencyAndSequence(t *testing.T) {
	env := newTestEnv(t)

	// Same requestId concurrently: exactly one creates, all others replay.
	session := env.createSession(tokenAlice, "并发幂等")
	sid := session.ID
	payload, _ := json.Marshal(map[string]any{
		"requestId": "req-concurrent-01", "deviceId": validDeviceA(), "text": "并发同请求",
	})
	payloads := make([][]byte, 8)
	for i := range payloads {
		payloads[i] = payload
	}
	results := concurrentJSONRequests(t, env, http.MethodPost, "/v1/study/sessions/"+sid+"/turns", tokenAlice, payloads)
	createdCount, replayCount := 0, 0
	var turnID string
	for _, res := range results {
		if res.status != http.StatusAccepted {
			t.Fatalf("concurrent same request status=%d body=%s", res.status, res.body)
		}
		accepted := decodeInto[turnAcceptedResponse](t, res.body)
		if turnID == "" {
			turnID = accepted.Turn.ID
		} else if accepted.Turn.ID != turnID {
			t.Fatalf("concurrent idempotent requests produced different turn IDs: %s vs %s", turnID, accepted.Turn.ID)
		}
		if accepted.Version != 2 {
			t.Fatalf("concurrent idempotent version=%d want 2", accepted.Version)
		}
		if accepted.Replayed {
			replayCount++
		} else {
			createdCount++
		}
	}
	if createdCount != 1 || replayCount != 7 {
		t.Fatalf("created=%d replay=%d want 1/7", createdCount, replayCount)
	}
	state := env.getSession(tokenAlice, sid)
	if state.Version != 2 || len(state.Turns) != 1 || len(state.Messages) != 1 {
		t.Fatalf("concurrent idempotent requests duplicated data: %+v", state)
	}

	// Different requestIds concurrently: all accepted, one active ready, others
	// queued, server-assigned sequence numbers unique and contiguous.
	session2 := env.createSession(tokenAlice, "并发顺序")
	sid2 := session2.ID
	distinct := make([][]byte, 6)
	for i := range distinct {
		data, _ := json.Marshal(map[string]any{
			"requestId": "req-concurrent-seq-" + string(rune('a'+i)),
			"deviceId":  validDeviceA(),
			"text":      "并发问题-" + string(rune('a'+i)),
		})
		distinct[i] = data
	}
	results = concurrentJSONRequests(t, env, http.MethodPost, "/v1/study/sessions/"+sid2+"/turns", tokenAlice, distinct)
	readyCount, queuedCount := 0, 0
	for _, res := range results {
		if res.status != http.StatusAccepted {
			t.Fatalf("concurrent distinct status=%d body=%s", res.status, res.body)
		}
		accepted := decodeInto[turnAcceptedResponse](t, res.body)
		switch accepted.Turn.State {
		case "ready":
			readyCount++
		case "queued":
			queuedCount++
		default:
			t.Fatalf("unexpected concurrent turn state: %s", accepted.Turn.State)
		}
	}
	if readyCount != 1 || queuedCount != 5 {
		t.Fatalf("ready=%d queued=%d want 1/5", readyCount, queuedCount)
	}
	ordered := env.getSession(tokenAlice, sid2)
	if ordered.ActiveTurnID == "" || len(ordered.Turns) != 6 || len(ordered.Messages) != 6 || ordered.Version != 7 {
		t.Fatalf("concurrent turn session unexpected: %+v", ordered)
	}
	seenSeq := make(map[int64]bool)
	for _, msg := range ordered.Messages {
		if seenSeq[msg.Seq] || msg.Seq < 1 || msg.Seq > 6 {
			t.Fatalf("duplicate/invalid sequence under concurrency: %+v", ordered.Messages)
		}
		seenSeq[msg.Seq] = true
	}
	activeTurns := 0
	for _, turn := range ordered.Turns {
		if turn.ID == ordered.ActiveTurnID {
			if turn.State != "ready" || turn.Generation != 1 {
				t.Fatalf("active turn unexpected: %+v", turn)
			}
			activeTurns++
		} else if turn.State != "queued" || turn.Generation != 0 {
			t.Fatalf("non-active concurrent turn unexpected: %+v", turn)
		}
	}
	if activeTurns != 1 {
		t.Fatalf("expected exactly one active turn, got %d", activeTurns)
	}
}
