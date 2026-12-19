package kadmin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/GoAdminGroup/go-admin/internal/kadmin/assistant"
)

// assistantServiceBackend is only an authenticated transport. It contains no
// assistant SQL store, schema migration, worker, or model key storage.
type assistantServiceBackend struct {
	base   *url.URL
	client *http.Client
	mu     sync.Mutex
	ready  bool
	probed time.Time
}

// Enabling the optional proxy is separate from enabling the standalone Agent.
// It never enables the legacy inline store, schema migration or DSH worker.
func assistantEnabled() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("KADMIN_ASSISTANT_ENABLED")), "true")
}

func newAssistantServiceGateway(enabled bool) (assistantBackend, assistantRunner, func()) {
	if !enabled {
		return nil, nil, nil
	}
	backend, err := newAssistantServiceBackend(os.Getenv("KADMIN_ASSISTANT_SERVICE_URL"))
	if err != nil {
		// Configuration values and upstream bodies never enter this diagnostic.
		log.Printf("assistant service is not configured (%T)", err)
		return nil, nil, nil
	}
	// The request adapter delegates ForRequest back to its shared parent,
	// so the route always replaces this empty default with its real bearer.
	return backend.ForRequest(context.Background(), ""), &assistantServiceRunner{backend: backend}, backend.Close
}

type assistantServiceRunner struct{ backend *assistantServiceBackend }

// Agent owns the real worker lifecycle. These proxy lifecycle methods prevent
// the main backend from launching or stopping a second worker for the same turn.
func (r *assistantServiceRunner) Start(int64, string, assistant.TurnAccepted, string, string) error {
	return nil
}
func (r *assistantServiceRunner) Stop(int64, string, int64) error { return nil }
func (r *assistantServiceRunner) Ready() bool                     { return r.backend.Ready() }

type assistantServiceRequest struct {
	parent *assistantServiceBackend
	ctx    context.Context
	token  string
}

var _ assistantBackend = (*assistantServiceRequest)(nil)
var _ assistantSubjectBackend = (*assistantServiceRequest)(nil)
var _ assistantRunner = (*assistantServiceRunner)(nil)

type assistantServiceError struct {
	StatusCode int
	Code       string
}

func (e *assistantServiceError) Error() string {
	return fmt.Sprintf("assistant service returned status %d", e.StatusCode)
}

func newAssistantServiceBackend(raw string) (*assistantServiceBackend, error) {
	public, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || public.Host == "" || public.User != nil || public.RawQuery != "" || public.Fragment != "" {
		return nil, errors.New("invalid assistant service endpoint")
	}
	if public.Scheme != "https" && !(public.Scheme == "http" && strings.EqualFold(strings.TrimSpace(os.Getenv("KADMIN_ASSISTANT_INSECURE_HTTP")), "true")) {
		return nil, errors.New("assistant service requires HTTPS unless internal HTTP is explicitly enabled")
	}
	public.Path = strings.TrimRight(public.Path, "/") + "/v1/assistant"
	public.RawPath = ""
	return &assistantServiceBackend{
		base: public,
		client: &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		}, Transport: &http.Transport{
			Proxy: nil, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 20 * time.Second,
		}},
	}, nil
}

func (s *assistantServiceBackend) ForRequest(ctx context.Context, token string) assistantBackend {
	return &assistantServiceRequest{parent: s, ctx: ctx, token: strings.TrimSpace(token)}
}

// ForRequest delegates through the adapter to the shared HTTP parent. This
// keeps the backend interface intact and lets the route bind the current bearer.
func (r *assistantServiceRequest) ForRequest(ctx context.Context, token string) assistantBackend {
	return r.parent.ForRequest(ctx, token)
}

func (s *assistantServiceBackend) Close() {
	if transport, ok := s.client.Transport.(*http.Transport); ok {
		transport.CloseIdleConnections()
	}
}

func (s *assistantServiceBackend) Ready() bool {
	s.mu.Lock()
	if !s.probed.IsZero() && time.Since(s.probed) < 3*time.Second {
		ready := s.ready
		s.mu.Unlock()
		return ready
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	endpoint := *s.base
	endpoint.Path = strings.TrimSuffix(endpoint.Path, "/v1/assistant") + "/readyz"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err == nil {
		_, result, requestErr := s.request(req)
		err = requestErr
		if err == nil {
			if data, ok := result["data"].(map[string]any); ok {
				result = data
			}
			enabled, ok := result["enabled"].(bool)
			err = nil
			s.ready = ok && enabled
			s.probed = time.Now()
			s.mu.Unlock()
			return s.ready
		}
	}
	s.ready = false
	s.probed = time.Now()
	s.mu.Unlock()
	return false
}

func (s *assistantServiceRequest) do(method, route string, body, result any) error {
	if route == "" {
		return fmt.Errorf("%w: invalid conversation id", assistant.ErrInvalidInput)
	}
	if strings.Contains(route, "__invalid_conversation_id__") {
		return fmt.Errorf("%w: invalid conversation id", assistant.ErrInvalidInput)
	}
	routePath, rawQuery, _ := strings.Cut(route, "?")
	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		return fmt.Errorf("assistant service route: %w", err)
	}
	scoped := *s.parent.base
	scoped.Path = path.Join(scoped.Path, routePath)
	scoped.RawQuery = query.Encode()
	var requestBody io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		requestBody = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(s.ctx, method, scoped.String(), requestBody)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if s.token != "" {
		req.Header.Set("Authorization", "Bearer "+s.token)
	}
	status, content, err := s.parent.request(req)
	if err != nil {
		return err
	}
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		code := "ASSISTANT_UNAVAILABLE"
		if public, ok := content["error"].(string); ok && publicCode(public) {
			code = public
		}
		return &assistantServiceError{StatusCode: publicStatus(status), Code: code}
	}
	if result == nil {
		return nil
	}
	responsePayload := content["data"]
	if responsePayload == nil {
		responsePayload = content
	}
	encoded, err := json.Marshal(responsePayload)
	if err != nil {
		return err
	}
	return json.Unmarshal(encoded, result)
}

func publicStatus(status int) int {
	switch status {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusTooManyRequests, http.StatusServiceUnavailable:
		return status
	default:
		return http.StatusBadGateway
	}
}

func publicCode(value string) bool {
	if value == "" || len(value) > 80 || !strings.HasPrefix(value, "ASSISTANT_") {
		return false
	}
	for _, r := range value {
		if !(r == '_' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

func (s *assistantServiceBackend) request(req *http.Request) (int, map[string]any, error) {
	if req.Header.Get("Authorization") == "" {
		// Health is intentionally public and carries only global readiness, not
		// any user or DSH identifiers.
		if req.URL.Path != strings.TrimSuffix(s.base.Path, "/v1/assistant")+"/readyz" {
			return 0, nil, &assistantServiceError{StatusCode: http.StatusUnauthorized, Code: "ASSISTANT_AUTH"}
		}
	}
	response, err := s.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, (4<<20)+1))
	if err != nil || len(raw) > 4<<20 {
		return 0, nil, errors.New("assistant service exceeded its response bound")
	}
	var content map[string]any
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &content); err != nil {
			return response.StatusCode, nil, errors.New("invalid assistant service response")
		}
	}
	return response.StatusCode, content, nil
}

func (r *assistantServiceRequest) profile(owner int64) (assistant.Profile, error) {
	var result assistant.Profile
	err := r.do(http.MethodGet, "/profile", nil, &result)
	return result, err
}
func (r *assistantServiceRequest) GetProfile(owner int64) (assistant.Profile, error) {
	return r.profile(owner)
}
func (r *assistantServiceRequest) SaveProfile(_ int64, value assistant.Profile) (assistant.Profile, error) {
	var result assistant.Profile
	err := r.do(http.MethodPut, "/profile", value, &result)
	return result, err
}
func (r *assistantServiceRequest) GetModel(_ int64) (assistant.ModelSettings, error) {
	var result assistant.ModelSettings
	err := r.do(http.MethodGet, "/model", nil, &result)
	return result, err
}
func (r *assistantServiceRequest) SaveModel(_ int64, value assistant.ModelSettingsUpdate) (assistant.ModelSettings, error) {
	var result assistant.ModelSettings
	err := r.do(http.MethodPut, "/model", value, &result)
	return result, err
}
func (r *assistantServiceRequest) CreateConversation(_ int64, title string, workspace ...string) (assistant.Conversation, error) {
	value := ""
	if len(workspace) > 0 {
		value = workspace[0]
	}
	var result assistant.Conversation
	err := r.do(http.MethodPost, "/conversations", map[string]string{"title": title, "workspace": value}, &result)
	return result, err
}
func (r *assistantServiceRequest) ListConversations(_ int64) ([]assistant.Conversation, error) {
	var result struct {
		Rows []assistant.Conversation `json:"rows"`
	}
	err := r.do(http.MethodGet, "/conversations", nil, &result)
	if result.Rows == nil {
		result.Rows = []assistant.Conversation{}
	}
	return result.Rows, err
}
func (r *assistantServiceRequest) GetConversation(_ int64, id string) (assistant.Conversation, error) {
	var result assistant.Conversation
	err := r.do(http.MethodGet, "/conversations/"+assistantConversationPath(id), nil, &result)
	return result, err
}
func (r *assistantServiceRequest) RenameConversation(_ int64, id, title string) (assistant.Conversation, error) {
	var result assistant.Conversation
	err := r.do(http.MethodPatch, "/conversations/"+assistantConversationPath(id), map[string]string{"title": title}, &result)
	return result, err
}
func (r *assistantServiceRequest) UpdateConversation(_ int64, id, title, workspace string) (assistant.Conversation, error) {
	var result assistant.Conversation
	err := r.do(http.MethodPatch, "/conversations/"+assistantConversationPath(id), map[string]string{"title": title, "workspace": workspace}, &result)
	return result, err
}
func (r *assistantServiceRequest) ArchiveConversation(_ int64, id string) (assistant.Conversation, error) {
	var result assistant.Conversation
	err := r.do(http.MethodPost, "/conversations/"+assistantConversationPath(id)+"/archive", map[string]any{}, &result)
	return result, err
}

func assistantConversationPath(id string) string {
	if len(id) == 0 || len(id) > 64 {
		return "__invalid_conversation_id__"
	}
	for _, r := range id {
		if r == '_' || r == '-' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			continue
		}
		return "__invalid_conversation_id__"
	}
	return url.PathEscape(id)
}
func (r *assistantServiceRequest) ListEvents(_ int64, id string, after int64, limit int) (assistant.EventPage, error) {
	var result assistant.EventPage
	route := fmt.Sprintf("/conversations/%s/events?after=%s&limit=%d", assistantConversationPath(id), strconv.FormatInt(after, 10), limit)
	err := r.do(http.MethodGet, route, nil, &result)
	return result, err
}
func (r *assistantServiceRequest) BeginTurn(_ int64, id string, input assistant.TurnRequest) (assistant.TurnAccepted, error) {
	var result assistant.TurnAccepted
	err := r.do(http.MethodPost, "/conversations/"+assistantConversationPath(id)+"/turns", input, &result)
	return result, err
}
func (r *assistantServiceRequest) FinishTurn(int64, string, string, int64, string) (assistant.PublicEvent, error) {
	return assistant.PublicEvent{}, errors.New("assistant worker lifecycle belongs to the agent service")
}
func (r *assistantServiceRequest) Stop(_ int64, id, request string, generation int64) (assistant.PublicEvent, error) {
	var result assistant.PublicEvent
	err := r.do(http.MethodPost, "/conversations/"+assistantConversationPath(id)+"/stop", map[string]any{"requestId": request, "generation": generation}, &result)
	return result, err
}
func (r *assistantServiceRequest) ManageSubjects(_ int64, value assistant.SubjectManageRequest) (assistant.SubjectManageResponse, error) {
	var result assistant.SubjectManageResponse
	err := r.do(http.MethodPost, "/subjects/manage", value, &result)
	return result, err
}
