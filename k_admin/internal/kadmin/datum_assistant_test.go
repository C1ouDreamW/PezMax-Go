package kadmin

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/GoAdminGroup/go-admin/internal/kadmin/assistant"
	"github.com/GoAdminGroup/go-admin/internal/kadmin/assistantdsh"
	"github.com/GoAdminGroup/go-admin/modules/db"
	"github.com/gin-gonic/gin"
)

// The route tests deliberately separate three fixtures: real session issuance
// and Gin handlers, a bounded identity lookup, and an in-memory assistant
// backend. They do not claim a PostgreSQL or production-provider integration.
type assistantIdentityFixture struct {
	db.Connection
	users map[int64]map[string]any
}

func (f *assistantIdentityFixture) Name() string   { return db.DriverSqlite }
func (f *assistantIdentityFixture) Close() []error { return nil }
func (f *assistantIdentityFixture) BeginTx() *sql.Tx {
	panic("identity fixture does not support transactions")
}
func (f *assistantIdentityFixture) Exec(string, ...any) (sql.Result, error) {
	return nil, fmt.Errorf("identity fixture must not execute mutations")
}
func (f *assistantIdentityFixture) Query(query string, args ...any) ([]map[string]any, error) {
	if !strings.Contains(query, "FROM ptmj_user") || !strings.Contains(query, "id = ?") || len(args) != 1 {
		return nil, fmt.Errorf("unexpected identity query")
	}
	id, ok := args[0].(int64)
	if !ok {
		return nil, fmt.Errorf("identity id must be int64")
	}
	row, found := f.users[id]
	if !found {
		return nil, nil
	}
	return []map[string]any{row}, nil
}

type assistantRunnerCall struct {
	owner, generation int64
	conversation      string
}

type assistantRunnerFixture struct {
	starts []assistantRunnerCall
	stops  []assistantRunnerCall
	ready  bool
}

func (f *assistantRunnerFixture) Start(owner int64, conversation string, accepted assistant.TurnAccepted, _, _ string) error {
	f.starts = append(f.starts, assistantRunnerCall{owner: owner, generation: accepted.Generation, conversation: conversation})
	return nil
}
func (f *assistantRunnerFixture) Stop(owner int64, conversation string, generation int64) error {
	f.stops = append(f.stops, assistantRunnerCall{owner: owner, generation: generation, conversation: conversation})
	return nil
}
func (f *assistantRunnerFixture) Ready() bool { return f.ready }

type assistantHTTPBackend struct {
	profiles      map[int64]assistant.Profile
	models        map[int64]assistant.ModelSettings
	conversations map[string]assistant.Conversation
	owners        map[string]int64
	turns         map[string]assistant.TurnAccepted
	inputs        map[string]string
	events        []assistant.PublicEvent
	after         int64
	limit         int
}

func newAssistantHTTPBackend() *assistantHTTPBackend {
	return &assistantHTTPBackend{
		profiles: map[int64]assistant.Profile{}, models: map[int64]assistant.ModelSettings{},
		conversations: map[string]assistant.Conversation{}, owners: map[string]int64{},
		turns: map[string]assistant.TurnAccepted{}, inputs: map[string]string{},
	}
}
func (b *assistantHTTPBackend) GetProfile(owner int64) (assistant.Profile, error) {
	return b.profiles[owner], nil
}
func (b *assistantHTTPBackend) SaveProfile(owner int64, profile assistant.Profile) (assistant.Profile, error) {
	validated, err := assistant.ValidateProfile(profile)
	if err != nil {
		return assistant.Profile{}, err
	}
	validated.Revision = b.profiles[owner].Revision + 1
	b.profiles[owner] = validated
	return validated, nil
}
func (b *assistantHTTPBackend) GetModel(owner int64) (assistant.ModelSettings, error) {
	return b.models[owner], nil
}
func (b *assistantHTTPBackend) SaveModel(owner int64, input assistant.ModelSettingsUpdate) (assistant.ModelSettings, error) {
	baseURL, err := assistant.ValidateModelBaseURL(input.BaseURL, false)
	if err != nil {
		return assistant.ModelSettings{}, err
	}
	if strings.TrimSpace(input.APIKey) == "" {
		return assistant.ModelSettings{}, assistant.ErrInvalidModel
	}
	settings := assistant.ModelSettings{BaseURL: baseURL, Model: input.Model, HasAPIKey: true, APIKeySet: true, Remember: input.Remember, Major: input.Major, Grade: input.Grade}
	b.models[owner] = settings
	return settings, nil
}
func (b *assistantHTTPBackend) CreateConversation(owner int64, title string, workspace ...string) (assistant.Conversation, error) {
	group := assistant.GlobalWorkspace
	if len(workspace) == 1 && workspace[0] != "" {
		group = workspace[0]
	}
	conversation := assistant.Conversation{ID: fmt.Sprintf("conv-%d", owner), Title: title, Workspace: group, State: assistant.ConversationStateIdle, Version: 1}
	b.conversations[conversation.ID], b.owners[conversation.ID] = conversation, owner
	return conversation, nil
}
func (b *assistantHTTPBackend) ListConversations(owner int64) ([]assistant.Conversation, error) {
	rows := make([]assistant.Conversation, 0)
	for id, conversation := range b.conversations {
		if b.owners[id] == owner {
			rows = append(rows, conversation)
		}
	}
	return rows, nil
}
func (b *assistantHTTPBackend) GetConversation(owner int64, id string) (assistant.Conversation, error) {
	conversation, found := b.conversations[id]
	if !found || b.owners[id] != owner {
		return assistant.Conversation{}, assistant.ErrNotFound
	}
	return conversation, nil
}
func (b *assistantHTTPBackend) RenameConversation(owner int64, id, title string) (assistant.Conversation, error) {
	return b.UpdateConversation(owner, id, title, "")
}
func (b *assistantHTTPBackend) UpdateConversation(owner int64, id, title, workspace string) (assistant.Conversation, error) {
	conversation, err := b.GetConversation(owner, id)
	if err != nil {
		return assistant.Conversation{}, err
	}
	conversation.Title, conversation.Workspace = title, workspace
	conversation.Version++
	b.conversations[id] = conversation
	return conversation, nil
}
func (b *assistantHTTPBackend) ArchiveConversation(owner int64, id string) (assistant.Conversation, error) {
	conversation, err := b.GetConversation(owner, id)
	if err != nil {
		return assistant.Conversation{}, err
	}
	if conversation.State == assistant.ConversationStateArchived {
		return assistant.Conversation{}, assistant.ErrArchived
	}
	conversation.State = assistant.ConversationStateArchived
	conversation.ActiveRequestID = ""
	conversation.Version++
	b.conversations[id] = conversation
	return conversation, nil
}
func (b *assistantHTTPBackend) ListEvents(owner int64, id string, after int64, limit int) (assistant.EventPage, error) {
	if _, err := b.GetConversation(owner, id); err != nil {
		return assistant.EventPage{}, err
	}
	b.after, b.limit = after, limit
	return assistant.EventPage{Events: b.events, NextAfter: b.events[len(b.events)-1].Seq}, nil
}
func (b *assistantHTTPBackend) BeginTurn(owner int64, id string, input assistant.TurnRequest) (assistant.TurnAccepted, error) {
	conversation, err := b.GetConversation(owner, id)
	if err != nil {
		return assistant.TurnAccepted{}, err
	}
	key := id + ":" + input.RequestID
	if accepted, exists := b.turns[key]; exists {
		if b.inputs[key] != input.Text {
			return assistant.TurnAccepted{}, assistant.ErrRequestReused
		}
		accepted.Replayed = true
		b.turns[key] = accepted
		return accepted, nil
	}
	if conversation.State == assistant.ConversationStateRunning {
		return assistant.TurnAccepted{}, assistant.ErrBusy
	}
	if conversation.Version != input.BaseVersion {
		return assistant.TurnAccepted{}, assistant.ErrStale
	}
	conversation.State, conversation.Version, conversation.Generation = assistant.ConversationStateRunning, conversation.Version+1, conversation.Generation+1
	conversation.ActiveRequestID, conversation.LastSeq = input.RequestID, 1
	b.conversations[id] = conversation
	accepted := assistant.TurnAccepted{RequestID: input.RequestID, Generation: conversation.Generation, Version: conversation.Version, State: assistant.TurnStateAccepted,
		Events: []assistant.PublicEvent{{Seq: 1, Kind: assistant.EventKindMessage, Payload: map[string]any{"role": "user", "text": input.Text}, SourceEventID: "accepted:" + input.RequestID}}}
	b.turns[key], b.inputs[key] = accepted, input.Text
	return accepted, nil
}
func (b *assistantHTTPBackend) FinishTurn(owner int64, id, requestID string, generation int64, _ string) (assistant.PublicEvent, error) {
	return b.Stop(owner, id, requestID, generation)
}
func (b *assistantHTTPBackend) Stop(owner int64, id, requestID string, generation int64) (assistant.PublicEvent, error) {
	conversation, err := b.GetConversation(owner, id)
	if err != nil {
		return assistant.PublicEvent{}, err
	}
	if conversation.State != assistant.ConversationStateRunning || conversation.ActiveRequestID != requestID || conversation.Generation != generation {
		return assistant.PublicEvent{}, assistant.ErrStale
	}
	conversation.State, conversation.ActiveRequestID, conversation.LastSeq = assistant.ConversationStateIdle, "", conversation.LastSeq+1
	b.conversations[id] = conversation
	return assistant.PublicEvent{Seq: conversation.LastSeq, Kind: assistant.EventKindTurn, SourceEventID: "stop:" + requestID,
		Payload: map[string]any{"requestId": requestID, "generation": generation, "state": assistant.TurnStateStopped}}, nil
}

type assistantSubjectHTTPBackend struct {
	*assistantHTTPBackend
	calls    []assistantSubjectHTTPCall
	response assistant.SubjectManageResponse
	err      error
}

type assistantSubjectHTTPCall struct {
	owner   int64
	request assistant.SubjectManageRequest
}

func (b *assistantSubjectHTTPBackend) ManageSubjects(owner int64, request assistant.SubjectManageRequest) (assistant.SubjectManageResponse, error) {
	b.calls = append(b.calls, assistantSubjectHTTPCall{owner: owner, request: request})
	if b.err != nil {
		return assistant.SubjectManageResponse{}, b.err
	}
	if request.Action == assistant.SubjectActionList {
		profile := b.profiles[owner]
		if profile.Subjects == nil {
			profile.Subjects = []string{}
		}
		if profile.Preferences == nil {
			profile.Preferences = map[string]any{}
		}
		rows, err := b.ListConversations(owner)
		if err != nil {
			return assistant.SubjectManageResponse{}, err
		}
		return assistant.SubjectManageResponse{
			Profile: profile, Workspace: assistant.GlobalWorkspace, Conversations: rows, Changed: "", MovedConversations: 0,
		}, nil
	}
	return b.response, nil
}

func TestAssistantHTTPRoutesKeepIdentityLeasesAndPublicStateBounded(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const credential = "identity-fixture-password"
	identity := &assistantIdentityFixture{users: map[int64]map[string]any{}}
	for _, id := range []int64{7, 8} {
		identity.users[id] = map[string]any{"id": id, "status": "1", "password": credential}
	}
	store := &Store{conn: identity, datum: newDatumIdentity("assistant-http-fixture", newFakeSecurityRedis(), time.Hour)}
	tokens := map[int64]string{}
	for _, owner := range []int64{7, 8} {
		token, _, err := store.datum.IssueSession(owner, credential)
		if err != nil {
			t.Fatal(err)
		}
		tokens[owner] = token
	}
	backend, runner := newAssistantHTTPBackend(), &assistantRunnerFixture{ready: true}
	router := gin.New()
	store.registerAssistantRoutes(router.Group("/datum"), backend, runner, true)

	type response struct {
		Code    int             `json:"code"`
		Error   string          `json:"error"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	request := func(method, path, token string, body any) (int, response, string) {
		t.Helper()
		var payload *strings.Reader
		if body == nil {
			payload = strings.NewReader("")
		} else {
			encoded, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			payload = strings.NewReader(string(encoded))
		}
		req := httptest.NewRequest(method, path, payload)
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, req)
		var decoded response
		if err := json.Unmarshal(recorder.Body.Bytes(), &decoded); err != nil {
			t.Fatalf("decode %s %s: %v", method, path, err)
		}
		return recorder.Code, decoded, recorder.Body.String()
	}
	expect := func(method, path, token string, body any, status int, code string) response {
		t.Helper()
		actual, result, _ := request(method, path, token, body)
		if actual != status || result.Error != code {
			t.Fatalf("%s %s: status=%d error=%q want status=%d error=%q body=%+v", method, path, actual, result.Error, status, code, result)
		}
		return result
	}

	expect(http.MethodGet, "/datum/assistant/profile", "", nil, http.StatusUnauthorized, "")
	profile := expect(http.MethodPut, "/datum/assistant/profile", tokens[7], map[string]any{"major": "软件工程", "grade": "本科", "subjects": []string{"高等数学"}, "preferences": map[string]any{"language": "zh"}}, http.StatusOK, "")
	var savedProfile assistant.Profile
	if err := json.Unmarshal(profile.Data, &savedProfile); err != nil || savedProfile.Major != "软件工程" || savedProfile.Revision != 1 {
		t.Fatalf("profile not bound to request owner: %#v, %v", savedProfile, err)
	}
	var otherProfile assistant.Profile
	otherRaw := expect(http.MethodGet, "/datum/assistant/profile", tokens[8], nil, http.StatusOK, "")
	if err := json.Unmarshal(otherRaw.Data, &otherProfile); err != nil || otherProfile.Major != "" {
		t.Fatalf("cross-user profile lookup returned data: %#v, %v", otherProfile, err)
	}

	const fakeAPIKey = "fixture-only-secret-not-a-real-key"
	model := expect(http.MethodPut, "/datum/assistant/model", tokens[7], map[string]any{"baseUrl": "https://model.invalid/v1", "model": "fixture-model", "apiKey": fakeAPIKey}, http.StatusOK, "")
	if strings.Contains(string(model.Data), fakeAPIKey) || strings.Contains(string(model.Data), "apiKeyCiphertext") || strings.Contains(string(model.Data), "apiKeyNonce") {
		t.Fatalf("model response leaked credentials: %s", model.Data)
	}
	expect(http.MethodPut, "/datum/assistant/model", tokens[7], map[string]any{"baseUrl": "http://127.0.0.1/v1", "model": "fixture-model", "apiKey": fakeAPIKey}, http.StatusBadRequest, assistant.CodeInvalidModelURL)
	var otherModel assistant.ModelSettings
	otherRaw = expect(http.MethodGet, "/datum/assistant/model", tokens[8], nil, http.StatusOK, "")
	if err := json.Unmarshal(otherRaw.Data, &otherModel); err != nil || otherModel.HasAPIKey {
		t.Fatalf("model presence leaked across users: %#v, %v", otherModel, err)
	}

	created := expect(http.MethodPost, "/datum/assistant/conversations", tokens[7], map[string]any{"title": "高数复习", "workspace": "高等数学", "userId": 8, "dshSessionId": "client-must-not-bind-this"}, http.StatusOK, "")
	var conversation assistant.Conversation
	if err := json.Unmarshal(created.Data, &conversation); err != nil || conversation.Workspace != "高等数学" || strings.Contains(string(created.Data), "dshSessionId") {
		t.Fatalf("unsafe public conversation response: %s, %v", created.Data, err)
	}
	expect(http.MethodGet, "/datum/assistant/conversations/"+conversation.ID, tokens[8], nil, http.StatusNotFound, assistant.CodeNotFound)
	expect(http.MethodPatch, "/datum/assistant/conversations/"+conversation.ID, tokens[7], map[string]any{"title": "第二章复习", "workspace": "global"}, http.StatusOK, "")

	turn := map[string]any{"requestId": "fixture-request-1", "baseVersion": 2, "text": "查找本章目录"}
	accepted := expect(http.MethodPost, "/datum/assistant/conversations/"+conversation.ID+"/turns", tokens[7], turn, http.StatusAccepted, "")
	if !strings.Contains(string(accepted.Data), `"generation":1`) || len(runner.starts) != 1 || runner.starts[0].owner != 7 {
		t.Fatalf("turn was not accepted with the authenticated lease: %s %#v", accepted.Data, runner.starts)
	}
	replay := expect(http.MethodPost, "/datum/assistant/conversations/"+conversation.ID+"/turns", tokens[7], turn, http.StatusAccepted, "")
	if !strings.Contains(string(replay.Data), `"replayed":true`) || len(runner.starts) != 1 {
		t.Fatalf("duplicate turn started a second runner: %s %#v", replay.Data, runner.starts)
	}
	turn["text"] = "同一请求号的另一份输入"
	expect(http.MethodPost, "/datum/assistant/conversations/"+conversation.ID+"/turns", tokens[7], turn, http.StatusConflict, assistant.CodeRequestReused)
	expect(http.MethodPost, "/datum/assistant/conversations/"+conversation.ID+"/turns", tokens[7], map[string]any{"requestId": "while-running", "baseVersion": 2, "text": "忙碌"}, http.StatusConflict, assistant.CodeBusy)
	current, err := backend.GetConversation(7, conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	current.State = assistant.ConversationStateIdle
	backend.conversations[conversation.ID] = current
	expect(http.MethodPost, "/datum/assistant/conversations/"+conversation.ID+"/turns", tokens[7], map[string]any{"requestId": "stale", "baseVersion": 1, "text": "旧版本"}, http.StatusConflict, assistant.CodeStale)
	backend.conversations[conversation.ID] = current
	current.State = assistant.ConversationStateRunning
	backend.conversations[conversation.ID] = current
	expect(http.MethodPost, "/datum/assistant/conversations/"+conversation.ID+"/turns", tokens[8], turn, http.StatusNotFound, assistant.CodeNotFound)

	backend.events = []assistant.PublicEvent{{Seq: 2, Kind: assistant.EventKindProgress, Payload: map[string]any{"code": "searching", "label": "检索目录", "state": "running"}, SourceEventID: "fixture-source-2"}}
	page := expect(http.MethodGet, "/datum/assistant/conversations/"+conversation.ID+"/events?after=1&limit=25", tokens[7], nil, http.StatusOK, "")
	if backend.after != 1 || backend.limit != 25 || !strings.Contains(string(page.Data), `"nextAfter":2`) || strings.Contains(string(page.Data), "dsh") || strings.Contains(string(page.Data), tokens[7]) {
		t.Fatalf("event recovery cursor or public payload is wrong: after=%d limit=%d %s", backend.after, backend.limit, page.Data)
	}
	expect(http.MethodGet, "/datum/assistant/conversations/"+conversation.ID+"/events?after=-1", tokens[7], nil, http.StatusBadRequest, assistant.CodeInvalidInput)
	expect(http.MethodPost, "/datum/assistant/conversations/"+conversation.ID+"/stop", tokens[7], map[string]any{"requestId": "fixture-request-1", "generation": 99}, http.StatusConflict, assistant.CodeStale)
	if len(runner.stops) != 0 {
		t.Fatal("rejected stop must not cancel a different generation")
	}
	expect(http.MethodPost, "/datum/assistant/conversations/"+conversation.ID+"/stop", tokens[7], map[string]any{"requestId": "fixture-request-1", "generation": 1}, http.StatusOK, "")
	if len(runner.stops) != 1 || runner.stops[0].generation != 1 || runner.stops[0].owner != 7 {
		t.Fatalf("stop did not use the accepted generation and owner: %#v", runner.stops)
	}

	conversation.State = assistant.ConversationStateRunning
	conversation.Generation, conversation.ActiveRequestID = 1, "fixture-request-1"
	backend.conversations[conversation.ID] = conversation
	archived := expect(http.MethodPost, "/datum/assistant/conversations/"+conversation.ID+"/archive", tokens[7], nil, http.StatusOK, "")
	if !strings.Contains(string(archived.Data), `"state":"archived"`) || len(runner.stops) != 2 || runner.stops[1].generation != 1 {
		t.Fatalf("archive did not stop the current generation before archiving: %s %#v", archived.Data, runner.stops)
	}
	expect(http.MethodPost, "/datum/assistant/conversations/"+conversation.ID+"/archive", tokens[7], nil, http.StatusConflict, assistant.CodeArchived)
	if len(runner.stops) != 2 {
		t.Fatal("archiving an already archived conversation must not stop a worker again")
	}
	capabilities := expect(http.MethodGet, "/datum/assistant/capabilities", tokens[7], nil, http.StatusOK, "")
	if !strings.Contains(string(capabilities.Data), `"version":"`+assistantdsh.PinnedDSHVersion+`"`) || !strings.Contains(string(capabilities.Data), `"documents":false`) || !strings.Contains(string(capabilities.Data), `"ocr":false`) {
		t.Fatalf("capabilities exceed the phase-one contract: %s", capabilities.Data)
	}
}

func TestAssistantSubjectManageRouteAuthSchemaAndUnavailable(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const credential = "identity-fixture-password"
	identity := &assistantIdentityFixture{users: map[int64]map[string]any{}}
	for _, id := range []int64{7, 8} {
		identity.users[id] = map[string]any{"id": id, "status": "1", "password": credential}
	}
	store := &Store{conn: identity, datum: newDatumIdentity("assistant-subject-http-fixture", newFakeSecurityRedis(), time.Hour)}
	tokens := map[int64]string{}
	for _, owner := range []int64{7, 8} {
		token, _, err := store.datum.IssueSession(owner, credential)
		if err != nil {
			t.Fatal(err)
		}
		tokens[owner] = token
	}
	base := newAssistantHTTPBackend()
	base.profiles[7] = assistant.Profile{Major: "软件", Subjects: []string{"数学"}, Preferences: map[string]any{"language": "zh"}, Revision: 2}
	base.profiles[8] = assistant.Profile{Major: "物理", Subjects: []string{"力学"}, Revision: 1}
	base.conversations["conv-7"] = assistant.Conversation{
		ID: "conv-7", Title: "数学复习", Workspace: "数学", State: assistant.ConversationStateIdle, Version: 2, UpdatedAt: "2026-01-02T03:04:05Z",
	}
	base.owners["conv-7"] = 7
	subjectBackend := &assistantSubjectHTTPBackend{
		assistantHTTPBackend: base,
		response: assistant.SubjectManageResponse{
			Profile: base.profiles[7], Workspace: "高等数学",
			Conversations: []assistant.Conversation{base.conversations["conv-7"]}, Changed: "高等数学", MovedConversations: 1,
		},
	}
	router := gin.New()
	store.registerAssistantRoutes(router.Group("/datum"), subjectBackend, &assistantRunnerFixture{ready: true}, true)
	legacyRouter := gin.New()
	store.registerAssistantRoutes(legacyRouter.Group("/datum"), newAssistantHTTPBackend(), &assistantRunnerFixture{ready: true}, true)

	type response struct {
		Error   string          `json:"error"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	send := func(engine *gin.Engine, path, token string, body any) (int, response, string) {
		t.Helper()
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(encoded)))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, req)
		var decoded response
		if err := json.Unmarshal(recorder.Body.Bytes(), &decoded); err != nil {
			t.Fatalf("decode subject route: %v body=%s", err, recorder.Body.String())
		}
		return recorder.Code, decoded, recorder.Body.String()
	}

	const path = "/datum/assistant/subjects/manage"
	status, result, body := send(legacyRouter, path, tokens[7], map[string]any{"action": "list"})
	if status != http.StatusServiceUnavailable || result.Error != "ASSISTANT_UNAVAILABLE" {
		t.Fatalf("unwired subject backend status=%d error=%q body=%s", status, result.Error, body)
	}
	status, result, body = send(legacyRouter, path, "", map[string]any{"action": "list"})
	if status != http.StatusUnauthorized {
		t.Fatalf("subject route auth status=%d error=%q body=%s", status, result.Error, body)
	}

	status, result, body = send(router, path, tokens[7], map[string]any{"action": "list"})
	if status != http.StatusOK || result.Error != "" {
		t.Fatalf("list status=%d error=%q body=%s", status, result.Error, body)
	}
	var listed assistant.SubjectManageResponse
	if err := json.Unmarshal(result.Data, &listed); err != nil {
		t.Fatal(err)
	}
	if listed.Profile.Major != "软件" || listed.Workspace != assistant.GlobalWorkspace || listed.Changed != "" ||
		listed.MovedConversations != 0 || len(listed.Profile.Subjects) != 1 || len(listed.Conversations) != 1 ||
		listed.Conversations[0].Workspace != "数学" || len(subjectBackend.calls) != 1 ||
		subjectBackend.calls[0].owner != 7 || subjectBackend.calls[0].request.Action != assistant.SubjectActionList {
		t.Fatalf("list response/call wrong: %#v calls=%#v", listed, subjectBackend.calls)
	}
	for _, forbidden := range []string{"dsh_session", "dshSession", "apiKey", "token", "url", "path"} {
		if strings.Contains(string(result.Data), forbidden) {
			t.Fatalf("subject response leaked %q: %s", forbidden, result.Data)
		}
	}

	status, result, body = send(router, path, tokens[8], map[string]any{"action": "list"})
	if status != http.StatusOK || len(subjectBackend.calls) != 2 || subjectBackend.calls[1].owner != 8 {
		t.Fatalf("owner8 list status=%d calls=%#v body=%s", status, subjectBackend.calls, body)
	}
	var otherListed assistant.SubjectManageResponse
	if err := json.Unmarshal(result.Data, &otherListed); err != nil || otherListed.Profile.Major != "物理" ||
		len(otherListed.Conversations) != 0 {
		t.Fatalf("owner8 list leaked data: %#v err=%v", otherListed, err)
	}

	moveBody := map[string]any{
		"action": "move", "conversationId": "conv-7", "target": "DEFAULT WORKSPACE",
	}
	beforeCalls := len(subjectBackend.calls)
	for _, forbiddenField := range []string{"userId", "url", "token", "method", "dshPath", "dshSessionId"} {
		payload := map[string]any{"action": "list"}
		payload[forbiddenField] = "forbidden"
		status, result, body = send(router, path, tokens[7], payload)
		if status != http.StatusBadRequest || result.Error != assistant.CodeInvalidInput {
			t.Fatalf("unknown field %s status=%d error=%q body=%s", forbiddenField, status, result.Error, body)
		}
	}
	if len(subjectBackend.calls) != beforeCalls {
		t.Fatalf("invalid schema reached backend: calls=%#v", subjectBackend.calls)
	}
	status, result, body = send(router, path, tokens[7], map[string]any{"action": "create", "name": "数学", "newName": "其他"})
	if status != http.StatusBadRequest || result.Error != assistant.CodeInvalidInput || len(subjectBackend.calls) != beforeCalls {
		t.Fatalf("disallowed create field status=%d error=%q calls=%d body=%s", status, result.Error, len(subjectBackend.calls), body)
	}
	status, result, body = send(router, path, tokens[7], map[string]any{"action": "move", "target": "数学"})
	if status != http.StatusBadRequest || result.Error != assistant.CodeInvalidInput || len(subjectBackend.calls) != beforeCalls {
		t.Fatalf("missing conversationId status=%d error=%q calls=%d body=%s", status, result.Error, len(subjectBackend.calls), body)
	}
	status, result, body = send(router, path, tokens[7], moveBody)
	if status != http.StatusOK || result.Error != "" {
		t.Fatalf("valid move status=%d error=%q body=%s", status, result.Error, body)
	}
	lastCall := subjectBackend.calls[len(subjectBackend.calls)-1]
	if lastCall.owner != 7 || lastCall.request.Target != assistant.GlobalWorkspace || lastCall.request.ConversationID != "conv-7" {
		t.Fatalf("move was not normalized/owner-scoped: %#v body=%s", lastCall, body)
	}
	var moved assistant.SubjectManageResponse
	if err := json.Unmarshal(result.Data, &moved); err != nil || moved.Changed != "高等数学" || moved.MovedConversations != 1 ||
		len(moved.Conversations) != 1 || moved.Workspace != "高等数学" {
		t.Fatalf("move response shape wrong: %#v err=%v", moved, err)
	}
}
