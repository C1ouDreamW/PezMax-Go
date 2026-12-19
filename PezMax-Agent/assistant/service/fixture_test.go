package service

import (
	"context"
	"sort"
	"strings"

	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant"
	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant/identity"
	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant/runtime"
)

type resolverFixture struct {
	identities map[string]assistant.Identity
	errors     map[string]error
	calls      []string
}

func (r *resolverFixture) Resolve(ctx context.Context, token string) (assistant.Identity, error) {
	r.calls = append(r.calls, token)
	if err := r.errors[token]; err != nil {
		return assistant.Identity{}, err
	}
	if value, ok := r.identities[token]; ok {
		return value, nil
	}
	return assistant.Identity{}, identity.ErrUnauthenticated
}

type ownerStoreFixture struct {
	next   int64
	owners map[string]int64
	calls  []string
}

func newOwnerStoreFixture() *ownerStoreFixture {
	return &ownerStoreFixture{next: 100, owners: map[string]int64{}}
}

func (s *ownerStoreFixture) EnsureOwner(ctx context.Context, issuer, subject string) (int64, error) {
	key := issuer + "\x00" + subject
	s.calls = append(s.calls, key)
	if owner, ok := s.owners[key]; ok {
		return owner, nil
	}
	s.next++
	s.owners[key] = s.next
	return s.next, nil
}

type runnerFixture struct {
	starts     []runnerCall
	stops      []runnerCall
	startErr   error
	stopErr    error
	ready      bool
	startCalls int
}

type runnerCall struct {
	Owner        int64
	Conversation string
	Generation   int64
	Text         string
	Token        string
}

func (r *runnerFixture) Start(ownerID int64, conversationID string, accepted assistant.TurnAccepted, text, platformToken string) error {
	r.startCalls++
	r.starts = append(r.starts, runnerCall{Owner: ownerID, Conversation: conversationID, Generation: accepted.Generation, Text: text, Token: platformToken})
	return r.startErr
}

func (r *runnerFixture) Stop(ownerID int64, conversationID string, generation int64) error {
	r.stops = append(r.stops, runnerCall{Owner: ownerID, Conversation: conversationID, Generation: generation})
	return r.stopErr
}

func (r *runnerFixture) Ready() bool { return r.ready }

type subjectFixture struct {
	calls     []subjectCall
	responses map[int64]assistant.SubjectManageResponse
	err       error
}

type subjectCall struct {
	owner   int64
	request assistant.SubjectManageRequest
}

func (s *subjectFixture) ManageSubjects(ownerID int64, request assistant.SubjectManageRequest) (assistant.SubjectManageResponse, error) {
	s.calls = append(s.calls, subjectCall{owner: ownerID, request: request})
	if s.err != nil {
		return assistant.SubjectManageResponse{}, s.err
	}
	if response, ok := s.responses[ownerID]; ok {
		return response, nil
	}
	return assistant.SubjectManageResponse{Profile: assistant.Profile{Subjects: []string{}}, Conversations: []assistant.Conversation{}}, nil
}

type turnRecord struct {
	accepted assistant.TurnAccepted
	text     string
	state    string
}

type backendFixture struct {
	profiles      map[int64]assistant.Profile
	models        map[int64]assistant.ModelSettings
	secrets       map[int64]string
	conversations map[int64]map[string]assistant.Conversation
	requests      map[string]turnRecord
	events        map[int64]map[string][]assistant.PublicEvent
	finishCalls   []finishCall
	stopCalls     []stopCall
	listEventsFn  func(ownerID int64, conversationID string) (assistant.EventPage, error)
	rawErr        error
}

func newBackendFixture() *backendFixture {
	return &backendFixture{
		profiles:      map[int64]assistant.Profile{},
		models:        map[int64]assistant.ModelSettings{},
		secrets:       map[int64]string{},
		conversations: map[int64]map[string]assistant.Conversation{},
		requests:      map[string]turnRecord{},
		events:        map[int64]map[string][]assistant.PublicEvent{},
	}
}

type finishCall struct {
	owner, generation              int64
	conversation, requestID, state string
}

type stopCall struct {
	owner, generation       int64
	conversation, requestID string
}

func (b *backendFixture) GetProfile(ownerID int64) (assistant.Profile, error) {
	if b.rawErr != nil {
		return assistant.Profile{}, b.rawErr
	}
	if profile, ok := b.profiles[ownerID]; ok {
		return profile, nil
	}
	return assistant.Profile{Subjects: []string{}, Preferences: map[string]any{}}, nil
}

func (b *backendFixture) SaveProfile(ownerID int64, profile assistant.Profile) (assistant.Profile, error) {
	if b.rawErr != nil {
		return assistant.Profile{}, b.rawErr
	}
	normalized, err := assistant.ValidateProfile(profile)
	if err != nil {
		return assistant.Profile{}, err
	}
	normalized.Revision = b.profiles[ownerID].Revision + 1
	normalized.UpdatedAt = "2026-01-02T03:04:05Z"
	b.profiles[ownerID] = normalized
	return normalized, nil
}

func (b *backendFixture) GetModel(ownerID int64) (assistant.ModelSettings, error) {
	if b.rawErr != nil {
		return assistant.ModelSettings{}, b.rawErr
	}
	return b.models[ownerID], nil
}

func (b *backendFixture) SaveModel(ownerID int64, input assistant.ModelSettingsUpdate) (assistant.ModelSettings, error) {
	if b.rawErr != nil {
		return assistant.ModelSettings{}, b.rawErr
	}
	baseURL, err := assistant.ValidateModelBaseURL(input.BaseURL, false)
	if err != nil {
		return assistant.ModelSettings{}, err
	}
	if strings.TrimSpace(input.Model) == "" {
		return assistant.ModelSettings{}, assistant.ErrInvalidModel
	}
	settings := b.models[ownerID]
	settings.BaseURL = baseURL
	settings.Model = strings.TrimSpace(input.Model)
	settings.Remember = input.Remember
	settings.Major = strings.TrimSpace(input.Major)
	settings.Grade = strings.TrimSpace(input.Grade)
	if strings.TrimSpace(input.APIKey) != "" {
		settings.HasAPIKey = true
		settings.APIKeySet = true
		b.secrets[ownerID] = strings.TrimSpace(input.APIKey)
	} else if input.ClearAPIKey {
		settings.HasAPIKey = false
		settings.APIKeySet = false
		delete(b.secrets, ownerID)
	}
	settings.UpdatedAt = "2026-01-02T03:04:05Z"
	b.models[ownerID] = settings
	return settings, nil
}

func (b *backendFixture) CreateConversation(ownerID int64, title string, workspaceGroup ...string) (assistant.Conversation, error) {
	if b.rawErr != nil {
		return assistant.Conversation{}, b.rawErr
	}
	if b.conversations[ownerID] == nil {
		b.conversations[ownerID] = map[string]assistant.Conversation{}
	}
	var workspace string
	if len(workspaceGroup) > 0 {
		workspace = strings.TrimSpace(workspaceGroup[0])
	}
	if workspace == "" {
		workspace = assistant.GlobalWorkspace
	}
	title = strings.TrimSpace(title)
	if title == "" {
		title = assistant.DefaultConversationTitle
	}
	id := "conv_owner" + strings.Repeat("x", len(b.conversations[ownerID])) + "_" + title
	b.conversations[ownerID][id] = assistant.Conversation{
		ID: id, Title: title, Workspace: workspace, State: assistant.ConversationStateIdle,
		Version: 1, UpdatedAt: "2026-01-02T03:04:05Z",
	}
	return b.conversations[ownerID][id], nil
}

func (b *backendFixture) ListConversations(ownerID int64) ([]assistant.Conversation, error) {
	rows := make([]assistant.Conversation, 0, len(b.conversations[ownerID]))
	for _, conversation := range b.conversations[ownerID] {
		rows = append(rows, conversation)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	return rows, nil
}

func (b *backendFixture) GetConversation(ownerID int64, conversationID string) (assistant.Conversation, error) {
	conversation, ok := b.conversations[ownerID][conversationID]
	if !ok {
		return assistant.Conversation{}, assistant.ErrNotFound
	}
	return conversation, nil
}

func (b *backendFixture) RenameConversation(ownerID int64, conversationID, title string) (assistant.Conversation, error) {
	return b.UpdateConversation(ownerID, conversationID, title, "")
}

func (b *backendFixture) UpdateConversation(ownerID int64, conversationID, title, workspace string) (assistant.Conversation, error) {
	conversation, err := b.GetConversation(ownerID, conversationID)
	if err != nil {
		return assistant.Conversation{}, err
	}
	if conversation.State == assistant.ConversationStateArchived {
		return assistant.Conversation{}, assistant.ErrArchived
	}
	if trimmed := strings.TrimSpace(title); trimmed != "" {
		conversation.Title = trimmed
	}
	if trimmed := strings.TrimSpace(workspace); trimmed != "" {
		conversation.Workspace = trimmed
	}
	conversation.Version++
	b.conversations[ownerID][conversationID] = conversation
	return conversation, nil
}

func (b *backendFixture) ArchiveConversation(ownerID int64, conversationID string) (assistant.Conversation, error) {
	conversation, err := b.GetConversation(ownerID, conversationID)
	if err != nil {
		return assistant.Conversation{}, err
	}
	if conversation.State == assistant.ConversationStateArchived {
		return conversation, nil
	}
	conversation.State = assistant.ConversationStateArchived
	conversation.ActiveRequestID = ""
	conversation.Version++
	b.conversations[ownerID][conversationID] = conversation
	return conversation, nil
}

func (b *backendFixture) ListEvents(ownerID int64, conversationID string, after int64, limit int) (assistant.EventPage, error) {
	if b.listEventsFn != nil {
		return b.listEventsFn(ownerID, conversationID)
	}
	all := b.events[ownerID][conversationID]
	page := assistant.EventPage{Events: []assistant.PublicEvent{}, NextAfter: after}
	for _, event := range all {
		if event.Seq > after {
			page.Events = append(page.Events, event)
			page.NextAfter = event.Seq
		}
	}
	return page, nil
}

func (b *backendFixture) BeginTurn(ownerID int64, conversationID string, input assistant.TurnRequest) (assistant.TurnAccepted, error) {
	if b.rawErr != nil {
		return assistant.TurnAccepted{}, b.rawErr
	}
	conversation, err := b.GetConversation(ownerID, conversationID)
	if err != nil {
		return assistant.TurnAccepted{}, err
	}
	if conversation.State == assistant.ConversationStateArchived {
		return assistant.TurnAccepted{}, assistant.ErrArchived
	}
	key := conversationID + "\x00" + input.RequestID
	text := strings.TrimSpace(input.Text)
	if existing, ok := b.requests[key]; ok {
		if existing.text != text {
			return assistant.TurnAccepted{}, assistant.ErrRequestReused
		}
		replayed := existing.accepted
		replayed.Replayed = true
		return replayed, nil
	}
	if conversation.State == assistant.ConversationStateRunning {
		return assistant.TurnAccepted{}, assistant.ErrBusy
	}
	if input.BaseVersion != conversation.Version {
		return assistant.TurnAccepted{}, assistant.ErrStale
	}
	conversation.Version++
	conversation.Generation++
	conversation.State = assistant.ConversationStateRunning
	conversation.ActiveRequestID = input.RequestID
	b.conversations[ownerID][conversationID] = conversation
	accepted := assistant.TurnAccepted{
		RequestID: input.RequestID, Generation: conversation.Generation,
		Version: conversation.Version, State: assistant.TurnStateAccepted,
	}
	b.requests[key] = turnRecord{accepted: accepted, text: text, state: assistant.TurnStateAccepted}
	return accepted, nil
}

func (b *backendFixture) FinishTurn(ownerID int64, conversationID, requestID string, generation int64, state string) (assistant.PublicEvent, error) {
	b.finishCalls = append(b.finishCalls, finishCall{owner: ownerID, conversation: conversationID, requestID: requestID, generation: generation, state: state})
	key := conversationID + "\x00" + requestID
	if record, ok := b.requests[key]; ok {
		record.state = state
		b.requests[key] = record
	}
	if conversation, ok := b.conversations[ownerID][conversationID]; ok && conversation.ActiveRequestID == requestID {
		conversation.State = assistant.ConversationStateIdle
		b.conversations[ownerID][conversationID] = conversation
	}
	return assistant.PublicEvent{Seq: 1, Kind: assistant.EventKindTurn, Payload: map[string]any{"requestId": requestID, "generation": generation, "state": state}}, nil
}

func (b *backendFixture) Stop(ownerID int64, conversationID, requestID string, generation int64) (assistant.PublicEvent, error) {
	if b.rawErr != nil {
		return assistant.PublicEvent{}, b.rawErr
	}
	conversation, err := b.GetConversation(ownerID, conversationID)
	if err != nil {
		return assistant.PublicEvent{}, err
	}
	if conversation.State == assistant.ConversationStateArchived {
		return assistant.PublicEvent{}, assistant.ErrArchived
	}
	if conversation.State != assistant.ConversationStateRunning || conversation.ActiveRequestID != requestID || conversation.Generation != generation {
		return assistant.PublicEvent{}, assistant.ErrStale
	}
	b.stopCalls = append(b.stopCalls, stopCall{owner: ownerID, conversation: conversationID, requestID: requestID, generation: generation})
	key := conversationID + "\x00" + requestID
	if record, ok := b.requests[key]; ok {
		record.state = assistant.TurnStateStopped
		b.requests[key] = record
	}
	conversation.State = assistant.ConversationStateIdle
	conversation.Version++
	b.conversations[ownerID][conversationID] = conversation
	return assistant.PublicEvent{Seq: 1, Kind: assistant.EventKindTurn, Payload: map[string]any{"requestId": requestID, "generation": generation, "state": assistant.TurnStateStopped}}, nil
}

// Compile-time checks for the service seams used by tests.
var _ Backend = (*backendFixture)(nil)
var _ archiveConversationBackend = (*backendFixture)(nil)
var _ assistant.SubjectBackend = (*subjectFixture)(nil)
var _ assistant.IdentityResolver = (*resolverFixture)(nil)
var _ runtime.Checker = (*probeFixture)(nil)

type probeFixture struct {
	report runtime.Report
	calls  int
}

func (p *probeFixture) Check(context.Context) runtime.Report {
	p.calls++
	return p.report
}
