package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant"
	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant/identity"
	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant/runtime"
	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistantdsh"
)

const (
	issuerA = "https://platform-a.example"
	issuerB = "https://platform-b.example"
)

type responseEnvelope struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Msg     string          `json:"msg"`
	Error   string          `json:"error"`
	Data    json.RawMessage `json:"data"`
}

type serviceFixture struct {
	service  *Service
	backend  *backendFixture
	resolver *resolverFixture
	ownerDB  *ownerStoreFixture
	runner   *runnerFixture
	subjects *subjectFixture
	probe    *probeFixture
}

func newServiceFixture(t *testing.T) serviceFixture {
	t.Helper()
	backend := newBackendFixture()
	resolver := &resolverFixture{
		identities: map[string]assistant.Identity{
			"tok-a":               {Issuer: issuerA, Subject: "7"},
			"tok-a2":              {Issuer: issuerA, Subject: "7"},
			"tok-b":               {Issuer: issuerB, Subject: "7"},
			"tok-invalid-subject": {Issuer: issuerA, Subject: "abc"},
		},
		errors: map[string]error{
			"tok-bad":       identity.ErrUnauthenticated,
			"tok-forbidden": identity.ErrInvalidIdentity,
			"tok-down":      identity.ErrUnavailable,
			"tok-config":    identity.ErrInvalidConfig,
		},
	}
	ownerDB := newOwnerStoreFixture()
	mapper, err := identity.NewOwnerMapper(ownerDB)
	if err != nil {
		t.Fatal(err)
	}
	runner := &runnerFixture{ready: true}
	subjects := &subjectFixture{responses: map[int64]assistant.SubjectManageResponse{}}
	probe := &probeFixture{report: runtime.Report{Enabled: true, Ready: true, Code: runtime.CodeReady}}
	svc, err := New(Options{
		Backend: backend, Subjects: subjects, Runner: runner,
		Resolver: resolver, OwnerMapper: mapper, Enabled: true, Probe: probe,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return serviceFixture{service: svc, backend: backend, resolver: resolver, ownerDB: ownerDB, runner: runner, subjects: subjects, probe: probe}
}

func (f serviceFixture) owner(t *testing.T, issuer, subject string) int64 {
	t.Helper()
	ownerID, ok := f.ownerDB.owners[issuer+"\x00"+subject]
	if !ok {
		t.Fatalf("owner for %s/%s was not allocated", issuer, subject)
	}
	return ownerID
}

func sendRequest(t *testing.T, handler http.Handler, method, path, token string, body any, headers map[string]string) (int, responseEnvelope, string) {
	t.Helper()
	var payload *strings.Reader
	if body == nil {
		payload = strings.NewReader("")
	} else if raw, ok := body.(string); ok {
		payload = strings.NewReader(raw)
	} else {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		payload = strings.NewReader(string(encoded))
	}
	req := httptest.NewRequest(method, path, payload)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	var envelope responseEnvelope
	if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("%s %s: decode response: %v body=%s", method, path, err, recorder.Body.String())
	}
	return recorder.Code, envelope, recorder.Body.String()
}

func expectResponse(t *testing.T, handler http.Handler, method, path, token string, body any, status int, code string) responseEnvelope {
	t.Helper()
	actual, envelope, raw := sendRequest(t, handler, method, path, token, body, nil)
	if actual != status || envelope.Error != code {
		t.Fatalf("%s %s: status=%d error=%q want status=%d error=%q body=%s", method, path, actual, envelope.Error, status, code, raw)
	}
	for _, field := range []string{"message", "msg"} {
		if field == "message" && envelope.Message == "" || field == "msg" && envelope.Msg == "" {
			t.Fatalf("%s %s: missing friendly %s: %s", method, path, field, raw)
		}
	}
	return envelope
}

func TestServiceRequiresBoundedBearerAndMapsIdentityErrors(t *testing.T) {
	fixture := newServiceFixture(t)
	handler := fixture.service.Handler()

	for _, test := range []struct {
		name       string
		token      string
		headers    map[string]string
		path       string
		wantStatus int
	}{
		{"missing", "", nil, "/v1/assistant/profile", http.StatusUnauthorized},
		{"oversized", strings.Repeat("a", maxBearerBytes+1), nil, "/v1/assistant/profile", http.StatusUnauthorized},
		{"header whitespace", "fixture token", nil, "/v1/assistant/profile", http.StatusUnauthorized},
		{"query token ignored", "", nil, "/v1/assistant/profile?token=tok-a&access_token=tok-a", http.StatusUnauthorized},
		{"basic scheme", "", map[string]string{"Authorization": "Basic dXNlcjpwYXNz"}, "/v1/assistant/profile", http.StatusUnauthorized},
		{"empty bearer", "", map[string]string{"Authorization": "Bearer "}, "/v1/assistant/profile", http.StatusUnauthorized},
	} {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, test.path, nil)
			if test.token != "" {
				req.Header.Set("Authorization", "Bearer "+test.token)
			}
			for key, value := range test.headers {
				req.Header.Set(key, value)
			}
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, req)
			if recorder.Code != test.wantStatus || !strings.Contains(recorder.Body.String(), CodeAuth) {
				t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
			}
		})
	}
	if len(fixture.resolver.calls) != 0 {
		t.Fatalf("malformed bearer reached resolver: %#v", fixture.resolver.calls)
	}

	expectResponse(t, handler, http.MethodGet, "/v1/assistant/profile", "tok-bad", nil, http.StatusUnauthorized, CodeAuth)
	expectResponse(t, handler, http.MethodGet, "/v1/assistant/profile", "tok-forbidden", nil, http.StatusForbidden, CodeIdentityInvalid)
	envelope := expectResponse(t, handler, http.MethodGet, "/v1/assistant/profile", "tok-down", nil, http.StatusServiceUnavailable, CodeUnavailable)
	if strings.Contains(string(envelope.Data), "identity") {
		t.Fatalf("error response leaked resolver detail: %+v", envelope)
	}
	expectResponse(t, handler, http.MethodGet, "/v1/assistant/profile", "tok-config", nil, http.StatusServiceUnavailable, CodeUnavailable)
	expectResponse(t, handler, http.MethodGet, "/v1/assistant/profile", "tok-invalid-subject", nil, http.StatusForbidden, CodeIdentityInvalid)
	for _, key := range fixture.ownerDB.calls {
		if strings.HasSuffix(key, "\x00abc") {
			t.Fatalf("invalid subject reached owner store: %#v", fixture.ownerDB.calls)
		}
	}
	for _, token := range []string{"tok-forbidden", "tok-down", "tok-config"} {
		_, _, raw := sendRequest(t, handler, http.MethodGet, "/v1/assistant/profile", token, nil, nil)
		if strings.Contains(raw, token) || strings.Contains(raw, "assistant identity:") {
			t.Fatalf("response leaked token or raw error: %s", raw)
		}
	}
}

func TestServiceOwnerMappingIsolationProfileModelAndUnknownFields(t *testing.T) {
	fixture := newServiceFixture(t)
	handler := fixture.service.Handler()

	saved := expectResponse(t, handler, http.MethodPut, "/v1/assistant/profile", "tok-a", map[string]any{
		"major": "软件工程", "grade": "本科", "subjects": []string{"高等数学"}, "preferences": map[string]any{"language": "zh"},
	}, http.StatusOK, "")
	ownerA := fixture.owner(t, issuerA, "7")
	ownerA2 := fixture.owner(t, issuerA, "7")
	if ownerA != ownerA2 {
		t.Fatalf("same issuer+subject did not map to stable owner: %d vs %d", ownerA, ownerA2)
	}
	var profile assistant.Profile
	if err := json.Unmarshal(saved.Data, &profile); err != nil || profile.Major != "软件工程" || profile.Revision != 1 {
		t.Fatalf("saved profile = %#v err=%v", profile, err)
	}

	// Same numeric subject on a different issuer must be a different owner.
	other := expectResponse(t, handler, http.MethodGet, "/v1/assistant/profile", "tok-b", nil, http.StatusOK, "")
	ownerB := fixture.owner(t, issuerB, "7")
	if ownerA == ownerB {
		t.Fatalf("issuer collision merged owner %d", ownerA)
	}
	var otherProfile assistant.Profile
	if err := json.Unmarshal(other.Data, &otherProfile); err != nil || otherProfile.Major != "" {
		t.Fatalf("cross-owner profile leaked: %#v err=%v", otherProfile, err)
	}
	// X-Owner-ID cannot select another owner's profile.
	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/assistant/profile", nil)
	req.Header.Set("Authorization", "Bearer tok-b")
	req.Header.Set("X-Owner-ID", fmt.Sprintf("%d", ownerA))
	handler.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK || strings.Contains(recorder.Body.String(), "软件工程") {
		t.Fatalf("X-Owner-ID influenced owner: status=%d body=%s", recorder.Code, recorder.Body.String())
	}

	// Unknown JSON fields fail closed before backend mutation.
	beforeRevisions := fixture.backend.profiles[ownerA].Revision
	expectResponse(t, handler, http.MethodPut, "/v1/assistant/profile", "tok-a", map[string]any{"userId": ownerB, "major": "越权"}, http.StatusBadRequest, assistant.CodeInvalidInput)
	expectResponse(t, handler, http.MethodPut, "/v1/assistant/profile", "tok-a", map[string]any{"unknownField": true}, http.StatusBadRequest, assistant.CodeInvalidInput)
	if fixture.backend.profiles[ownerA].Revision != beforeRevisions || fixture.backend.profiles[ownerA].Major == "越权" {
		t.Fatalf("unknown profile field reached backend: %#v", fixture.backend.profiles[ownerA])
	}

	const fakeAPIKey = "fixture-only-secret-not-a-real-key"
	model := expectResponse(t, handler, http.MethodPut, "/v1/assistant/model", "tok-a", map[string]any{
		"baseUrl": "https://model.invalid/v1", "model": "fixture-model", "apiKey": fakeAPIKey, "remember": true,
	}, http.StatusOK, "")
	for _, forbidden := range []string{fakeAPIKey, "apiKeyCiphertext", "apiKeyNonce", "ciphertext", "nonce"} {
		if strings.Contains(string(model.Data), forbidden) || strings.Contains(model.Message, forbidden) {
			t.Fatalf("model write response leaked %q: %s", forbidden, model.Data)
		}
	}
	var settings assistant.ModelSettings
	if err := json.Unmarshal(model.Data, &settings); err != nil || !settings.HasAPIKey || !settings.APIKeySet {
		t.Fatalf("model settings = %#v err=%v", settings, err)
	}
	otherModel := expectResponse(t, handler, http.MethodGet, "/v1/assistant/model", "tok-b", nil, http.StatusOK, "")
	if strings.Contains(string(otherModel.Data), fakeAPIKey) || strings.Contains(string(otherModel.Data), `"hasApiKey":true`) {
		t.Fatalf("model presence leaked across owners: %s", otherModel.Data)
	}
	expectResponse(t, handler, http.MethodPut, "/v1/assistant/model", "tok-a", map[string]any{"userId": ownerB, "baseUrl": "https://model.invalid/v1", "model": "m"}, http.StatusBadRequest, assistant.CodeInvalidInput)
	expectResponse(t, handler, http.MethodPut, "/v1/assistant/model", "tok-a", map[string]any{"baseUrl": "http://127.0.0.1/v1", "model": "m", "apiKey": fakeAPIKey}, http.StatusBadRequest, assistant.CodeInvalidModelURL)

	created := expectResponse(t, handler, http.MethodPost, "/v1/assistant/conversations", "tok-a", map[string]any{"title": "高数复习", "workspace": "高等数学"}, http.StatusOK, "")
	var conversation assistant.Conversation
	if err := json.Unmarshal(created.Data, &conversation); err != nil || conversation.Workspace != "高等数学" || strings.Contains(string(created.Data), "dshSessionId") {
		t.Fatalf("conversation response = %s err=%v", created.Data, err)
	}
	expectResponse(t, handler, http.MethodPost, "/v1/assistant/conversations", "tok-a", map[string]any{"title": "越权", "userId": ownerB, "dshSessionId": "client-supplied"}, http.StatusBadRequest, assistant.CodeInvalidInput)
	expectResponse(t, handler, http.MethodGet, "/v1/assistant/conversations/"+conversation.ID, "tok-b", nil, http.StatusNotFound, assistant.CodeNotFound)
	expectResponse(t, handler, http.MethodGet, "/v1/assistant/conversations/"+conversation.ID, "tok-a", nil, http.StatusOK, "")
	expectResponse(t, handler, http.MethodPatch, "/v1/assistant/conversations/"+conversation.ID, "tok-a", map[string]any{"title": "第二章复习", "workspace": "global"}, http.StatusOK, "")

	// Subject action: unknown field and forbidden action combinations fail before backend.
	beforeCalls := len(fixture.subjects.calls)
	expectResponse(t, handler, http.MethodPost, "/v1/assistant/subjects/manage", "tok-a", map[string]any{"action": "list", "userId": ownerB}, http.StatusBadRequest, assistant.CodeInvalidInput)
	expectResponse(t, handler, http.MethodPost, "/v1/assistant/subjects/manage", "tok-a", map[string]any{"action": "create", "name": "数学", "newName": "其他"}, http.StatusBadRequest, assistant.CodeInvalidInput)
	expectResponse(t, handler, http.MethodPost, "/v1/assistant/subjects/manage", "tok-a", map[string]any{"action": "move", "target": "数学"}, http.StatusBadRequest, assistant.CodeInvalidInput)
	if len(fixture.subjects.calls) != beforeCalls {
		t.Fatalf("invalid subject input reached backend: %#v", fixture.subjects.calls)
	}
	expectResponse(t, handler, http.MethodPost, "/v1/assistant/subjects/manage", "tok-a", map[string]any{"action": "move", "conversationId": conversation.ID, "target": "DEFAULT WORKSPACE"}, http.StatusOK, "")
	last := fixture.subjects.calls[len(fixture.subjects.calls)-1]
	if last.owner != ownerA || last.request.Target != assistant.GlobalWorkspace {
		t.Fatalf("subject action not owner scoped/normalized: %#v", last)
	}
}

func TestServiceHidesBackendSQLAndProviderErrors(t *testing.T) {
	backend := newBackendFixture()
	backend.rawErr = errors.New("SQL syntax error: SELECT secret FROM upstream; Authorization Bearer tok-a; model said RAW_PROVIDER_RESPONSE")
	resolver := &resolverFixture{identities: map[string]assistant.Identity{"tok-a": {Issuer: issuerA, Subject: "7"}}}
	ownerDB := newOwnerStoreFixture()
	mapper, _ := identity.NewOwnerMapper(ownerDB)
	svc, err := New(Options{Backend: backend, Resolver: resolver, Runner: &runnerFixture{ready: true}, OwnerMapper: mapper, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	envelope := expectResponse(t, svc.Handler(), http.MethodPut, "/v1/assistant/profile", "tok-a", map[string]any{"major": "x"}, http.StatusInternalServerError, CodeInternal)
	raw, _ := json.Marshal(envelope)
	for _, forbidden := range []string{"SELECT", "SQL", "secret", "upstream", "tok-a", "RAW_PROVIDER_RESPONSE"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("response leaked %q: %s", forbidden, raw)
		}
	}
}

func TestServiceTurn202ReplayAndStartFailure(t *testing.T) {
	fixture := newServiceFixture(t)
	handler := fixture.service.Handler()
	created := expectResponse(t, handler, http.MethodPost, "/v1/assistant/conversations", "tok-a", map[string]any{"title": "学习会话"}, http.StatusOK, "")
	var conversation assistant.Conversation
	if err := json.Unmarshal(created.Data, &conversation); err != nil {
		t.Fatal(err)
	}
	turnBody := map[string]any{"requestId": "req-1", "baseVersion": conversation.Version, "text": "查找本章目录"}
	accepted := expectResponse(t, handler, http.MethodPost, "/v1/assistant/conversations/"+conversation.ID+"/turns", "tok-a", turnBody, http.StatusAccepted, "")
	var first assistant.TurnAccepted
	if err := json.Unmarshal(accepted.Data, &first); err != nil || first.Replayed || first.Generation != 1 || len(fixture.runner.starts) != 1 {
		t.Fatalf("first accepted=%#v err=%v starts=%#v", first, err, fixture.runner.starts)
	}
	if fixture.runner.starts[0].Token != "tok-a" || fixture.runner.starts[0].Generation != first.Generation {
		t.Fatalf("runner start did not receive same generation/token: %#v", fixture.runner.starts[0])
	}

	replay := expectResponse(t, handler, http.MethodPost, "/v1/assistant/conversations/"+conversation.ID+"/turns", "tok-a", turnBody, http.StatusAccepted, "")
	var repeated assistant.TurnAccepted
	if err := json.Unmarshal(replay.Data, &repeated); err != nil || !repeated.Replayed || repeated.Generation != first.Generation {
		t.Fatalf("replay accepted=%#v err=%v", repeated, err)
	}
	if len(fixture.runner.starts) != 1 {
		t.Fatalf("replayed turn started a second worker: %#v", fixture.runner.starts)
	}
	expectResponse(t, handler, http.MethodPost, "/v1/assistant/conversations/"+conversation.ID+"/turns", "tok-a", map[string]any{
		"requestId": "req-1", "baseVersion": conversation.Version, "text": "different text",
	}, http.StatusConflict, assistant.CodeRequestReused)

	// Start failure marks the accepted turn failed and returns a stable code.
	created = expectResponse(t, handler, http.MethodPost, "/v1/assistant/conversations", "tok-a", map[string]any{"title": "失败会话"}, http.StatusOK, "")
	var secondConversation assistant.Conversation
	if err := json.Unmarshal(created.Data, &secondConversation); err != nil {
		t.Fatal(err)
	}
	fixture.runner.startErr = errors.New("dial model upstream secret sk-upstream")
	beforeStarts := len(fixture.runner.starts)
	envelope := expectResponse(t, handler, http.MethodPost, "/v1/assistant/conversations/"+secondConversation.ID+"/turns", "tok-a", map[string]any{
		"requestId": "req-fail", "baseVersion": 1, "text": "会失败",
	}, http.StatusServiceUnavailable, CodeRuntimeUnavailable)
	if strings.Contains(envelope.Message, "sk-upstream") || strings.Contains(envelope.Msg, "dial model") {
		t.Fatalf("start failure leaked upstream error: %+v", envelope)
	}
	if len(fixture.runner.starts) != beforeStarts+1 || len(fixture.backend.finishCalls) != 1 {
		t.Fatalf("start failure starts=%#v finish=%#v", fixture.runner.starts, fixture.backend.finishCalls)
	}
	finish := fixture.backend.finishCalls[0]
	if finish.state != assistant.TurnStateFailed || finish.requestID != "req-fail" || finish.generation != 1 {
		t.Fatalf("FinishTurn failure marker = %#v", finish)
	}
}

func TestServiceStopAndArchiveUseExactGenerationAndReturnConversation(t *testing.T) {
	fixture := newServiceFixture(t)
	handler := fixture.service.Handler()
	created := expectResponse(t, handler, http.MethodPost, "/v1/assistant/conversations", "tok-a", map[string]any{"title": "停止测试", "workspace": "数学"}, http.StatusOK, "")
	var conversation assistant.Conversation
	if err := json.Unmarshal(created.Data, &conversation); err != nil {
		t.Fatal(err)
	}
	expectResponse(t, handler, http.MethodPost, "/v1/assistant/conversations/"+conversation.ID+"/turns", "tok-a", map[string]any{
		"requestId": "req-1", "baseVersion": 1, "text": "第一轮",
	}, http.StatusAccepted, "")

	// Old/wrong generation stop is rejected and must not touch the runner.
	expectResponse(t, handler, http.MethodPost, "/v1/assistant/conversations/"+conversation.ID+"/stop", "tok-a", map[string]any{
		"requestId": "req-1", "generation": 99,
	}, http.StatusConflict, assistant.CodeStale)
	if len(fixture.runner.stops) != 0 {
		t.Fatalf("stale stop reached runner: %#v", fixture.runner.stops)
	}

	stopped := expectResponse(t, handler, http.MethodPost, "/v1/assistant/conversations/"+conversation.ID+"/stop", "tok-a", map[string]any{
		"requestId": "req-1", "generation": 1,
	}, http.StatusOK, "")
	if len(fixture.runner.stops) != 1 || fixture.runner.stops[0].Generation != 1 || fixture.runner.stops[0].Owner != fixture.owner(t, issuerA, "7") {
		t.Fatalf("stop runner call = %#v backend stop=%#v", fixture.runner.stops, fixture.backend.stopCalls)
	}
	if len(fixture.backend.stopCalls) != 1 || stopped.Error != "" {
		t.Fatalf("backend stop not called: %#v", fixture.backend.stopCalls)
	}

	// Replay after stop is replayed without starting another worker.
	beforeStarts := len(fixture.runner.starts)
	expectResponse(t, handler, http.MethodPost, "/v1/assistant/conversations/"+conversation.ID+"/turns", "tok-a", map[string]any{
		"requestId": "req-1", "baseVersion": 1, "text": "第一轮",
	}, http.StatusAccepted, "")
	if len(fixture.runner.starts) != beforeStarts {
		t.Fatalf("replay after stop started a worker: %#v", fixture.runner.starts)
	}

	// Start a new generation, then an old-generation stop must not kill it.
	current, _ := fixture.backend.GetConversation(fixture.owner(t, issuerA, "7"), conversation.ID)
	expectResponse(t, handler, http.MethodPost, "/v1/assistant/conversations/"+conversation.ID+"/turns", "tok-a", map[string]any{
		"requestId": "req-2", "baseVersion": current.Version, "text": "第二轮",
	}, http.StatusAccepted, "")
	expectResponse(t, handler, http.MethodPost, "/v1/assistant/conversations/"+conversation.ID+"/stop", "tok-a", map[string]any{
		"requestId": "req-1", "generation": 1,
	}, http.StatusConflict, assistant.CodeStale)
	if len(fixture.runner.stops) != 1 {
		t.Fatalf("old generation stop killed current worker: %#v", fixture.runner.stops)
	}
	live, _ := fixture.backend.GetConversation(fixture.owner(t, issuerA, "7"), conversation.ID)
	if live.State != assistant.ConversationStateRunning || live.Generation != 2 {
		t.Fatalf("current generation was disturbed: %#v", live)
	}

	// Archive must stop the active worker at its current generation and return
	// the complete archived Conversation.
	archivedResponse := expectResponse(t, handler, http.MethodPost, "/v1/assistant/conversations/"+conversation.ID+"/archive", "tok-a", nil, http.StatusOK, "")
	var archived assistant.Conversation
	if err := json.Unmarshal(archivedResponse.Data, &archived); err != nil {
		t.Fatal(err)
	}
	if archived.State != assistant.ConversationStateArchived || archived.ID != conversation.ID || archived.Title != "停止测试" || archived.Workspace != "数学" ||
		archived.Version == 0 || archived.Generation != 2 || archived.LastSeq < 0 || archived.UpdatedAt == "" {
		t.Fatalf("archive response incomplete: %#v", archived)
	}
	if len(fixture.runner.stops) != 2 || fixture.runner.stops[1].Generation != 2 {
		t.Fatalf("archive did not stop active generation: %#v", fixture.runner.stops)
	}
}

func TestServiceCapabilitiesEventsProjectionAndReadOnlyCatalog(t *testing.T) {
	fixture := newServiceFixture(t)
	handler := fixture.service.Handler()

	capabilities := expectResponse(t, handler, http.MethodGet, "/v1/assistant/capabilities", "tok-a", nil, http.StatusOK, "")
	ownerA := fixture.owner(t, issuerA, "7")
	for _, required := range []string{`"version":"` + assistantdsh.PinnedDSHVersion + `"`, `"documents":false`, `"ocr":false`, `"catalog":true`, `"enabled":true`} {
		if !strings.Contains(string(capabilities.Data), required) {
			t.Fatalf("capabilities missing %q: %s", required, capabilities.Data)
		}
	}
	expectResponse(t, handler, http.MethodGet, "/v1/assistant/capabilities", "", nil, http.StatusUnauthorized, CodeAuth)

	created := expectResponse(t, handler, http.MethodPost, "/v1/assistant/conversations", "tok-a", map[string]any{"title": "事件"}, http.StatusOK, "")
	var conversation assistant.Conversation
	if err := json.Unmarshal(created.Data, &conversation); err != nil {
		t.Fatal(err)
	}
	fixture.backend.events[ownerA] = map[string][]assistant.PublicEvent{
		conversation.ID: {
			{Seq: 1, Kind: assistant.EventKindMessage, Payload: map[string]any{"role": "assistant", "text": "公开文本", "rawProviderResponse": "SECRET_RAW"}, SourceEventID: "src-1", CreatedAt: "t1"},
			{Seq: 2, Kind: assistant.EventKindProgress, Payload: map[string]any{"code": "searching", "label": "查找", "state": "running", "filesystemPath": "/secret/path"}, SourceEventID: "src-2", CreatedAt: "t2"},
			{Seq: 3, Kind: assistant.EventKindTurn, Payload: map[string]any{"requestId": "req-1", "generation": int64(2), "state": "completed", "reasoning": "SECRET_THINKING"}, SourceEventID: "src-3", CreatedAt: "t3"},
			{Seq: 4, Kind: "debug", Payload: map[string]any{"text": "SECRET_DEBUG"}, SourceEventID: "src-4", CreatedAt: "t4"},
		},
	}
	events := expectResponse(t, handler, http.MethodGet, "/v1/assistant/conversations/"+conversation.ID+"/events?after=0&limit=25", "tok-a", nil, http.StatusOK, "")
	body := string(events.Data)
	for _, required := range []string{"公开文本", `"code":"searching"`, `"requestId":"req-1"`, `"generation":2`, `"state":"completed"`} {
		if !strings.Contains(body, required) {
			t.Fatalf("events missing public field %q: %s", required, body)
		}
	}
	for _, forbidden := range []string{"SECRET_RAW", "SECRET_THINKING", "SECRET_DEBUG", "/secret/path", "filesystemPath", "reasoning", "rawProviderResponse"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("events leaked %q: %s", forbidden, body)
		}
	}
	expectResponse(t, handler, http.MethodGet, "/v1/assistant/conversations/"+conversation.ID+"/events?after=-1", "tok-a", nil, http.StatusBadRequest, assistant.CodeInvalidInput)

	// Ordinary catalog remains a read-only feature; no arbitrary upload/write
	// route exists and DSH's minimal policy pins workspace read-only.
	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/assistant/catalog/upload", strings.NewReader(`{"path":"/etc/passwd"}`))
	req.Header.Set("Authorization", "Bearer tok-a")
	handler.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("unexpected writable catalog route status=%d", recorder.Code)
	}
	policy, err := assistantdsh.MinimalPolicy(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	policyText := string(policy)
	if !strings.Contains(policyText, `"mode": "read-only"`) || !strings.Contains(policyText, `"id": "tool-fs"`) && !strings.Contains(policyText, `"tool-fs"`) {
		t.Fatalf("minimal policy did not keep workspace read-only / tool-fs bounded: %s", policyText)
	}
}

func TestServiceHealthReadinessHTTPContractAndBooleanHelper(t *testing.T) {
	fixture := newServiceFixture(t)
	handler := fixture.service.Handler()

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"alive":true`) {
		t.Fatalf("healthz status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("healthz cache header=%q", rec.Header().Get("Cache-Control"))
	}

	readyReq := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	readyRec := httptest.NewRecorder()
	handler.ServeHTTP(readyRec, readyReq)
	if readyRec.Code != http.StatusOK {
		t.Fatalf("readyz status=%d body=%s", readyRec.Code, readyRec.Body.String())
	}
	report, keys, err := decodeReadyz(readyRec.Body.Bytes())
	if err != nil || !report.ReadyStatus() || len(keys) != 3 || report.Enabled != true || report.Ready != true || report.Code != runtime.CodeReady {
		t.Fatalf("readyz report=%#v keys=%v err=%v", report, keys, err)
	}

	fixture.probe.report = runtime.Report{Enabled: true, Ready: false, Code: runtime.CodeDBUnavailable}
	readyRec = httptest.NewRecorder()
	handler.ServeHTTP(readyRec, readyReq)
	report, _, _ = decodeReadyz(readyRec.Body.Bytes())
	if readyRec.Code != http.StatusServiceUnavailable || report.ReadyStatus() || report.Code != runtime.CodeDBUnavailable {
		t.Fatalf("not-ready status=%d report=%#v", readyRec.Code, report)
	}

	// Disabled service must never invoke the probe/resolver/backend.
	disabledProbe := &probeFixture{report: runtime.Report{Enabled: true, Ready: true, Code: runtime.CodeReady}}
	disabledResolver := &resolverFixture{}
	disabled, err := New(Options{Enabled: false, Probe: disabledProbe, Resolver: disabledResolver})
	if err != nil {
		t.Fatal(err)
	}
	readyRec = httptest.NewRecorder()
	disabled.Handler().ServeHTTP(readyRec, readyReq)
	report, keys, _ = decodeReadyz(readyRec.Body.Bytes())
	if readyRec.Code != http.StatusServiceUnavailable || report.Enabled || report.Ready || report.ReadyStatus() || report.Code != runtime.CodeDisabled || len(keys) != 3 {
		t.Fatalf("disabled readyz status=%d report=%#v keys=%v", readyRec.Code, report, keys)
	}
	if disabledProbe.calls != 0 || len(disabledResolver.calls) != 0 {
		t.Fatalf("disabled service did work: probe=%d resolver=%d", disabledProbe.calls, len(disabledResolver.calls))
	}
	disabledCaps := expectResponse(t, disabled.Handler(), http.MethodGet, "/v1/assistant/capabilities", "fixture-token", nil, http.StatusOK, "")
	if !strings.Contains(string(disabledCaps.Data), `"enabled":false`) || len(disabledResolver.calls) != 0 {
		t.Fatalf("disabled capabilities=%s resolver=%d", disabledCaps.Data, len(disabledResolver.calls))
	}
	expectResponse(t, disabled.Handler(), http.MethodGet, "/v1/assistant/profile", "fixture-token", nil, http.StatusServiceUnavailable, CodeUnavailable)

	enabledNoProbe, err := New(Options{Backend: fixture.backend, Runner: fixture.runner, Resolver: fixture.resolver, OwnerMapper: fixture.service.options.OwnerMapper, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	readyRec = httptest.NewRecorder()
	enabledNoProbe.Handler().ServeHTTP(readyRec, readyReq)
	report, _, _ = decodeReadyz(readyRec.Body.Bytes())
	if readyRec.Code != http.StatusServiceUnavailable || report.Enabled != true || report.Ready || report.Code != runtime.CodeUnavailable {
		t.Fatalf("missing probe status=%d report=%#v", readyRec.Code, report)
	}
}

func decodeReadyz(body []byte) (runtime.Report, map[string]any, error) {
	var report runtime.Report
	var fields map[string]any
	if err := json.Unmarshal(body, &fields); err != nil {
		return report, nil, err
	}
	if err := json.Unmarshal(body, &report); err != nil {
		return report, nil, err
	}
	return report, fields, nil
}
