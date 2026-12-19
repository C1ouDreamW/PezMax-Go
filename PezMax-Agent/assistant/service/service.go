// Package service implements the standalone assistant HTTP surface. It is a
// thin contract layer over the migrated assistant.Store and runtime worker; it
// does not duplicate conversation, generation, or ownership business logic.
package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant"
	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant/identity"
	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant/runtime"
	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistantdsh"
)

const (
	APIPrefix        = "/v1/assistant"
	maxBearerBytes   = 8192
	maxJSONBodyBytes = 1 << 20
)

// Stable HTTP error codes beyond assistant.ErrorCode's storage codes. They are
// the only error detail returned to clients; upstream, SQL, token and raw model
// diagnostics never enter a response.
const (
	CodeAuth               = "ASSISTANT_AUTH"
	CodeIdentityInvalid    = "ASSISTANT_IDENTITY_INVALID"
	CodeUnavailable        = "ASSISTANT_UNAVAILABLE"
	CodeRuntimeUnavailable = "ASSISTANT_RUNTIME_UNAVAILABLE"
	CodeInternal           = "ASSISTANT_INTERNAL"
)

// Backend mirrors the migrated assistant store contract except Archive:
// Store.ArchiveConversation returns the full Conversation (required by the
// standalone archive contract) while shared contracts.Backend predates that
// return shape. The service therefore declares the exact usable surface and
// adapts archive by type assertion without touching shared contracts.
type Backend interface {
	GetProfile(int64) (assistant.Profile, error)
	SaveProfile(int64, assistant.Profile) (assistant.Profile, error)
	GetModel(int64) (assistant.ModelSettings, error)
	SaveModel(int64, assistant.ModelSettingsUpdate) (assistant.ModelSettings, error)
	CreateConversation(int64, string, ...string) (assistant.Conversation, error)
	ListConversations(int64) ([]assistant.Conversation, error)
	GetConversation(int64, string) (assistant.Conversation, error)
	RenameConversation(int64, string, string) (assistant.Conversation, error)
	UpdateConversation(int64, string, string, string) (assistant.Conversation, error)
	ListEvents(int64, string, int64, int) (assistant.EventPage, error)
	BeginTurn(int64, string, assistant.TurnRequest) (assistant.TurnAccepted, error)
	FinishTurn(int64, string, string, int64, string) (assistant.PublicEvent, error)
	Stop(int64, string, string, int64) (assistant.PublicEvent, error)
}

type archiveConversationBackend interface {
	ArchiveConversation(int64, string) (assistant.Conversation, error)
}

type legacyArchiveBackend interface {
	ArchiveConversation(int64, string) error
}

// Options are all injectable dependencies. Backend/Subjects/Runner are the
// migrated assistant layers; Resolver/OwnerMapper are the identity chain;
// Probe supplies readiness state. Enabled false keeps every dependency optional
// and ensures the OFF process never opens DB or worker resources.
type Options struct {
	Backend     Backend
	Subjects    assistant.SubjectBackend
	Runner      assistant.Runner
	Resolver    assistant.IdentityResolver
	OwnerMapper assistant.OwnerMapper
	Enabled     bool
	Probe       runtime.Checker
}

type Service struct {
	options Options
	handler http.Handler
}

func New(options Options) (*Service, error) {
	if options.Enabled {
		if options.Backend == nil || options.Resolver == nil || options.OwnerMapper == nil {
			return nil, fmt.Errorf("assistant service: enabled service requires backend, resolver and owner mapper")
		}
	}
	s := &Service{options: options}
	s.handler = s.routes()
	return s, nil
}

func (s *Service) Handler() http.Handler {
	if s == nil || s.handler == nil {
		return http.NotFoundHandler()
	}
	return s.handler
}

func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.Handler().ServeHTTP(w, r)
}

func (s *Service) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /readyz", s.readyz)
	mux.HandleFunc("GET "+APIPrefix+"/capabilities", s.capabilities)
	mux.HandleFunc("GET "+APIPrefix+"/profile", s.getProfile)
	mux.HandleFunc("PUT "+APIPrefix+"/profile", s.saveProfile)
	mux.HandleFunc("POST "+APIPrefix+"/subjects/manage", s.manageSubjects)
	mux.HandleFunc("GET "+APIPrefix+"/model", s.getModel)
	mux.HandleFunc("PUT "+APIPrefix+"/model", s.saveModel)
	mux.HandleFunc("GET "+APIPrefix+"/conversations", s.listConversations)
	mux.HandleFunc("POST "+APIPrefix+"/conversations", s.createConversation)
	mux.HandleFunc("GET "+APIPrefix+"/conversations/{id}", s.getConversation)
	mux.HandleFunc("PATCH "+APIPrefix+"/conversations/{id}", s.renameConversation)
	mux.HandleFunc("POST "+APIPrefix+"/conversations/{id}/archive", s.archiveConversation)
	mux.HandleFunc("GET "+APIPrefix+"/conversations/{id}/events", s.events)
	mux.HandleFunc("POST "+APIPrefix+"/conversations/{id}/turns", s.turn)
	mux.HandleFunc("POST "+APIPrefix+"/conversations/{id}/stop", s.stop)
	return mux
}

type authResult struct {
	ownerID int64
	token   string
}

func (s *Service) healthz(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"alive": true})
}

func (s *Service) readyz(w http.ResponseWriter, r *http.Request) {
	report := runtime.Report{Enabled: false, Ready: false, Code: runtime.CodeDisabled}
	if s.options.Enabled {
		if s.options.Probe == nil {
			report = runtime.Report{Enabled: true, Ready: false, Code: runtime.CodeUnavailable}
		} else {
			report = s.options.Probe.Check(r.Context())
		}
	}
	writeJSON(w, report.HTTPStatus(), report)
}

// authenticate implements the only identity path: bounded Authorization Bearer
// -> configured platform resolver -> internal issuer+subject -> private owner
// ID. Request bodies, query parameters and X-Owner-ID are never consulted.
func (s *Service) authenticate(w http.ResponseWriter, r *http.Request) (authResult, bool) {
	token, ok := bearerToken(r)
	if !ok {
		failure(w, http.StatusUnauthorized, CodeAuth, "请先登录")
		return authResult{}, false
	}
	if !s.options.Enabled {
		// OFF mode validates syntax only and never contacts the platform.
		return authResult{token: token}, true
	}
	if s.options.Resolver == nil || s.options.OwnerMapper == nil {
		failure(w, http.StatusServiceUnavailable, CodeUnavailable, "助手服务暂不可用")
		return authResult{}, false
	}
	identityValue, err := s.options.Resolver.Resolve(r.Context(), token)
	if err != nil {
		writeIdentityError(w, err)
		return authResult{}, false
	}
	ownerID, err := s.options.OwnerMapper.EnsureOwner(r.Context(), identityValue)
	if err != nil {
		writeIdentityError(w, err)
		return authResult{}, false
	}
	if ownerID <= 0 {
		failure(w, http.StatusForbidden, CodeIdentityInvalid, "身份信息无效")
		return authResult{}, false
	}
	return authResult{ownerID: ownerID, token: token}, true
}

func bearerToken(r *http.Request) (string, bool) {
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return "", false
	}
	const prefix = "Bearer "
	value := values[0]
	if !strings.HasPrefix(value, prefix) {
		return "", false
	}
	token := value[len(prefix):]
	if token == "" || len(token) > maxBearerBytes {
		return "", false
	}
	for index := 0; index < len(token); index++ {
		if token[index] < 0x21 || token[index] > 0x7e {
			return "", false
		}
	}
	return token, true
}

func (s *Service) capabilities(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authenticate(w, r); !ok {
		return
	}
	enabled := s.options.Enabled && s.options.Backend != nil && s.options.Runner != nil && s.options.Runner.Ready()
	success(w, map[string]any{
		"enabled": enabled,
		"runtime": map[string]any{
			"name":     "deepseek-harness",
			"version":  assistantdsh.PinnedDSHVersion,
			"protocol": "sdk-v1",
		},
		"features": map[string]bool{
			"profile":       true,
			"conversations": true,
			"catalog":       true,
			"documents":     false,
			"ocr":           false,
		},
	})
}

func (s *Service) getProfile(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if !s.available(w) {
		return
	}
	profile, err := s.options.Backend.GetProfile(auth.ownerID)
	if err != nil {
		writeAssistantError(w, err)
		return
	}
	success(w, profile)
}

func (s *Service) saveProfile(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if !s.available(w) {
		return
	}
	var input assistant.Profile
	if err := decodeJSONBody(w, r, &input, false); err != nil {
		failure(w, http.StatusBadRequest, assistant.CodeInvalidInput, "资料请求格式不正确")
		return
	}
	if _, err := assistant.ValidateProfile(input); err != nil {
		writeAssistantError(w, err)
		return
	}
	profile, err := s.options.Backend.SaveProfile(auth.ownerID, input)
	if err != nil {
		writeAssistantError(w, err)
		return
	}
	success(w, profile)
}

func (s *Service) manageSubjects(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if !s.available(w) {
		return
	}
	var input assistant.SubjectManageRequest
	if err := decodeJSONBody(w, r, &input, false); err != nil {
		failure(w, http.StatusBadRequest, assistant.CodeInvalidInput, "科目请求格式不正确")
		return
	}
	validated, err := assistant.ValidateSubjectManageRequest(input)
	if err != nil {
		writeAssistantError(w, err)
		return
	}
	subjects := s.subjectBackend()
	if subjects == nil {
		failure(w, http.StatusServiceUnavailable, CodeUnavailable, "助手服务暂不可用")
		return
	}
	result, err := subjects.ManageSubjects(auth.ownerID, validated)
	if err != nil {
		writeAssistantError(w, err)
		return
	}
	success(w, result)
}

func (s *Service) subjectBackend() assistant.SubjectBackend {
	if s.options.Subjects != nil {
		return s.options.Subjects
	}
	if backend, ok := s.options.Backend.(assistant.SubjectBackend); ok {
		return backend
	}
	return nil
}

func (s *Service) getModel(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if !s.available(w) {
		return
	}
	model, err := s.options.Backend.GetModel(auth.ownerID)
	if err != nil {
		writeAssistantError(w, err)
		return
	}
	success(w, model)
}

func (s *Service) saveModel(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if !s.available(w) {
		return
	}
	var input assistant.ModelSettingsUpdate
	if err := decodeJSONBody(w, r, &input, false); err != nil {
		failure(w, http.StatusBadRequest, assistant.CodeInvalidInput, "模型请求格式不正确")
		return
	}
	model, err := s.options.Backend.SaveModel(auth.ownerID, input)
	if err != nil {
		writeAssistantError(w, err)
		return
	}
	success(w, model)
}

func (s *Service) listConversations(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if !s.available(w) {
		return
	}
	rows, err := s.options.Backend.ListConversations(auth.ownerID)
	if err != nil {
		writeAssistantError(w, err)
		return
	}
	if rows == nil {
		rows = []assistant.Conversation{}
	}
	success(w, map[string]any{"rows": rows, "total": len(rows)})
}

func (s *Service) createConversation(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if !s.available(w) {
		return
	}
	var input struct {
		Title     string `json:"title"`
		Workspace string `json:"workspace"`
	}
	if err := decodeJSONBody(w, r, &input, true); err != nil {
		failure(w, http.StatusBadRequest, assistant.CodeInvalidInput, "会话请求格式不正确")
		return
	}
	conversation, err := s.options.Backend.CreateConversation(auth.ownerID, input.Title, input.Workspace)
	if err != nil {
		writeAssistantError(w, err)
		return
	}
	success(w, conversation)
}

func (s *Service) getConversation(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if !s.available(w) {
		return
	}
	conversation, err := s.options.Backend.GetConversation(auth.ownerID, r.PathValue("id"))
	if err != nil {
		writeAssistantError(w, err)
		return
	}
	success(w, conversation)
}

func (s *Service) renameConversation(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if !s.available(w) {
		return
	}
	var input struct {
		Title     string `json:"title"`
		Workspace string `json:"workspace"`
	}
	if err := decodeJSONBody(w, r, &input, false); err != nil {
		failure(w, http.StatusBadRequest, assistant.CodeInvalidInput, "会话请求格式不正确")
		return
	}
	conversation, err := s.options.Backend.UpdateConversation(auth.ownerID, r.PathValue("id"), input.Title, input.Workspace)
	if err != nil {
		writeAssistantError(w, err)
		return
	}
	success(w, conversation)
}

func (s *Service) archiveConversation(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if !s.available(w) {
		return
	}
	id := r.PathValue("id")
	conversation, err := s.options.Backend.GetConversation(auth.ownerID, id)
	if err != nil {
		writeAssistantError(w, err)
		return
	}
	if conversation.State == assistant.ConversationStateRunning && s.options.Runner != nil {
		if err := s.options.Runner.Stop(auth.ownerID, conversation.ID, conversation.Generation); err != nil {
			writeAssistantError(w, err)
			return
		}
	}
	if archiver, ok := s.options.Backend.(archiveConversationBackend); ok {
		archived, err := archiver.ArchiveConversation(auth.ownerID, id)
		if err != nil {
			writeAssistantError(w, err)
			return
		}
		success(w, archived)
		return
	}
	if legacy, ok := s.options.Backend.(legacyArchiveBackend); ok {
		if err := legacy.ArchiveConversation(auth.ownerID, id); err != nil {
			writeAssistantError(w, err)
			return
		}
		archived, err := s.options.Backend.GetConversation(auth.ownerID, id)
		if err != nil {
			writeAssistantError(w, err)
			return
		}
		success(w, archived)
		return
	}
	failure(w, http.StatusServiceUnavailable, CodeUnavailable, "助手服务暂不可用")
}

func (s *Service) events(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if !s.available(w) {
		return
	}
	after := int64(0)
	if raw := r.URL.Query().Get("after"); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed < 0 {
			failure(w, http.StatusBadRequest, assistant.CodeInvalidInput, "事件查询参数无效")
			return
		}
		after = parsed
	}
	limit := 0
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			failure(w, http.StatusBadRequest, assistant.CodeInvalidInput, "事件查询参数无效")
			return
		}
		limit = parsed
	}
	page, err := s.options.Backend.ListEvents(auth.ownerID, r.PathValue("id"), after, limit)
	if err != nil {
		writeAssistantError(w, err)
		return
	}
	page.Events = sanitizeEvents(page.Events)
	if page.Events == nil {
		page.Events = []assistant.PublicEvent{}
	}
	success(w, page)
}

func sanitizeEvents(events []assistant.PublicEvent) []assistant.PublicEvent {
	// Read projection is intentionally whitelist-only: even a corrupt backend
	// row cannot smuggle provider text, reasoning, paths or tool payloads.
	result := make([]assistant.PublicEvent, 0, len(events))
	for _, event := range events {
		filtered := filterPublicPayload(event.Kind, event.Payload)
		if filtered == nil {
			continue
		}
		projected, err := assistant.ProjectPublicEvent(event.Kind, filtered)
		if err != nil {
			continue
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(projected), &payload); err != nil {
			continue
		}
		result = append(result, assistant.PublicEvent{
			Seq:           event.Seq,
			Kind:          event.Kind,
			Payload:       payload,
			SourceEventID: event.SourceEventID,
			CreatedAt:     event.CreatedAt,
		})
	}
	return result
}

func filterPublicPayload(kind string, payload map[string]any) map[string]any {
	if payload == nil {
		return nil
	}
	filtered := map[string]any{}
	switch kind {
	case assistant.EventKindMessage:
		copyStringField(filtered, payload, "role")
		copyStringField(filtered, payload, "text")
	case assistant.EventKindProgress:
		copyStringField(filtered, payload, "code")
		copyStringField(filtered, payload, "label")
		copyStringField(filtered, payload, "state")
	case assistant.EventKindTurn:
		copyStringField(filtered, payload, "requestId")
		switch generation := payload["generation"].(type) {
		case float64:
			if generation == float64(int64(generation)) {
				filtered["generation"] = int64(generation)
			}
		case int:
			filtered["generation"] = int64(generation)
		case int32:
			filtered["generation"] = int64(generation)
		case int64:
			filtered["generation"] = generation
		case uint:
			filtered["generation"] = int64(generation)
		case uint32:
			filtered["generation"] = int64(generation)
		case uint64:
			if generation <= uint64(^uint64(0)>>1) {
				filtered["generation"] = int64(generation)
			}
		}
		copyStringField(filtered, payload, "state")
	default:
		return nil
	}
	return filtered
}

func copyStringField(target, source map[string]any, key string) {
	if value, ok := source[key].(string); ok {
		target[key] = value
	}
}

func (s *Service) turn(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if !s.available(w) {
		return
	}
	var input assistant.TurnRequest
	if err := decodeJSONBody(w, r, &input, false); err != nil {
		failure(w, http.StatusBadRequest, assistant.CodeInvalidInput, "对话请求格式不正确")
		return
	}
	if s.options.Runner == nil {
		failure(w, http.StatusServiceUnavailable, CodeRuntimeUnavailable, "助手执行服务暂时不可用")
		return
	}
	accepted, err := s.options.Backend.BeginTurn(auth.ownerID, r.PathValue("id"), input)
	if err != nil {
		writeAssistantError(w, err)
		return
	}
	if !accepted.Replayed {
		if err := s.options.Runner.Start(auth.ownerID, r.PathValue("id"), accepted, strings.TrimSpace(input.Text), auth.token); err != nil {
			_, _ = s.options.Backend.FinishTurn(auth.ownerID, r.PathValue("id"), accepted.RequestID, accepted.Generation, assistant.TurnStateFailed)
			failure(w, http.StatusServiceUnavailable, CodeRuntimeUnavailable, "助手执行服务暂时不可用")
			return
		}
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"code": 0, "message": "ok", "msg": "ok", "data": accepted})
}

func (s *Service) stop(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if !s.available(w) {
		return
	}
	var input struct {
		RequestID  string `json:"requestId"`
		Generation int64  `json:"generation"`
	}
	if err := decodeJSONBody(w, r, &input, false); err != nil {
		failure(w, http.StatusBadRequest, assistant.CodeInvalidInput, "停止请求格式不正确")
		return
	}
	event, err := s.options.Backend.Stop(auth.ownerID, r.PathValue("id"), input.RequestID, input.Generation)
	if err != nil {
		writeAssistantError(w, err)
		return
	}
	// Only the exact generation accepted by Store.Stop may be stopped in the
	// runner; stale/replayed stops return an error above and never reach here.
	if s.options.Runner != nil {
		_ = s.options.Runner.Stop(auth.ownerID, r.PathValue("id"), input.Generation)
	}
	success(w, event)
}

func (s *Service) available(w http.ResponseWriter) bool {
	if !s.options.Enabled || s.options.Backend == nil {
		failure(w, http.StatusServiceUnavailable, CodeUnavailable, "助手服务暂不可用")
		return false
	}
	return true
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, destination any, allowEmpty bool) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		if allowEmpty && errors.Is(err, io.EOF) {
			return nil
		}
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("trailing JSON data")
	}
	return nil
}

func writeIdentityError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, identity.ErrUnauthenticated):
		failure(w, http.StatusUnauthorized, CodeAuth, "请先登录")
	case errors.Is(err, identity.ErrInvalidIdentity):
		failure(w, http.StatusForbidden, CodeIdentityInvalid, "身份信息无效")
	case errors.Is(err, identity.ErrUnavailable), errors.Is(err, identity.ErrInvalidConfig):
		failure(w, http.StatusServiceUnavailable, CodeUnavailable, "助手服务暂不可用")
	default:
		failure(w, http.StatusInternalServerError, CodeInternal, "助手服务内部错误")
	}
}

func writeAssistantError(w http.ResponseWriter, err error) {
	switch code := assistant.ErrorCode(err); code {
	case assistant.CodeBusy:
		failure(w, http.StatusConflict, code, "该会话正在生成，请先停止或刷新")
	case assistant.CodeStale:
		failure(w, http.StatusConflict, code, "会话已在其他设备更新，请刷新后继续")
	case assistant.CodeRequestReused:
		failure(w, http.StatusConflict, code, "请求标识已用于另一项请求")
	case assistant.CodeEventReused:
		failure(w, http.StatusBadRequest, code, "事件标识已用于另一项内容")
	case assistant.CodeArchived:
		failure(w, http.StatusConflict, code, "该会话已归档")
	case assistant.CodeNotFound:
		failure(w, http.StatusNotFound, code, "会话不存在")
	case assistant.CodeModelRequired:
		failure(w, http.StatusConflict, code, "请先配置模型服务")
	case assistant.CodeMasterKey:
		failure(w, http.StatusServiceUnavailable, code, "服务端凭据配置未就绪")
	case assistant.CodeInvalidModelURL:
		failure(w, http.StatusBadRequest, code, "模型地址不符合安全要求")
	case assistant.CodeInvalidInput:
		failure(w, http.StatusBadRequest, code, "请求参数不正确")
	default:
		// Deliberately discard the underlying error text (SQL, upstream body,
		// provider response, paths) and report only a stable code.
		failure(w, http.StatusInternalServerError, CodeInternal, "助手服务内部错误")
	}
}

func success(w http.ResponseWriter, data any) {
	writeJSON(w, http.StatusOK, map[string]any{"code": 0, "message": "ok", "msg": "ok", "data": data})
}

func failure(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{
		"code":    status,
		"message": message,
		"msg":     message,
		"data":    nil,
		"error":   code,
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		// Avoid leaking encoder errors and never write a second body.
		log.Printf("assistant service response encode failed")
	}
}
