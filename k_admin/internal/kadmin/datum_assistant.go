package kadmin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/GoAdminGroup/go-admin/internal/kadmin/assistant"
	"github.com/GoAdminGroup/go-admin/internal/kadmin/assistantdsh"
	"github.com/gin-gonic/gin"
)

// assistantBackend is the Go/HTTP seam, not a second business implementation.
// Generation and owner rules remain in assistant.Store and its SQL transactions.
type assistantBackend interface {
	GetProfile(int64) (assistant.Profile, error)
	SaveProfile(int64, assistant.Profile) (assistant.Profile, error)
	GetModel(int64) (assistant.ModelSettings, error)
	SaveModel(int64, assistant.ModelSettingsUpdate) (assistant.ModelSettings, error)
	CreateConversation(int64, string, ...string) (assistant.Conversation, error)
	ListConversations(int64) ([]assistant.Conversation, error)
	GetConversation(int64, string) (assistant.Conversation, error)
	RenameConversation(int64, string, string) (assistant.Conversation, error)
	UpdateConversation(int64, string, string, string) (assistant.Conversation, error)
	ArchiveConversation(int64, string) (assistant.Conversation, error)
	ListEvents(int64, string, int64, int) (assistant.EventPage, error)
	BeginTurn(int64, string, assistant.TurnRequest) (assistant.TurnAccepted, error)
	FinishTurn(int64, string, string, int64, string) (assistant.PublicEvent, error)
	Stop(int64, string, string, int64) (assistant.PublicEvent, error)
}

// assistantSubjectBackend is optional for older fixtures and deployments. The
// route type-asserts it instead of widening assistantBackend, so an unwired
// backend still answers a bounded unavailable error.
type assistantSubjectBackend interface {
	ManageSubjects(int64, assistant.SubjectManageRequest) (assistant.SubjectManageResponse, error)
}

type assistantRunner interface {
	Start(ownerID int64, conversationID string, accepted assistant.TurnAccepted, text, platformToken string) error
	Stop(ownerID int64, conversationID string, generation int64) error
	Ready() bool
}

type assistantHTTP struct {
	backend assistantBackend
	runner  assistantRunner
	enabled bool
}

const assistantServiceBackendKey = "assistant_service_request_backend"

func (h *assistantHTTP) backendFor(c *gin.Context) assistantBackend {
	if value, exists := c.Get(assistantServiceBackendKey); exists {
		if backend, ok := value.(assistantBackend); ok {
			return backend
		}
	}
	return h.backend
}

func (s *Store) registerAssistantRoutes(datum *gin.RouterGroup, backend assistantBackend, runner assistantRunner, enabled bool) {
	api := &assistantHTTP{backend: backend, runner: runner, enabled: enabled}
	group := datum.Group("/assistant", s.requireDatumAuth())
	group.Use(func(c *gin.Context) {
		if backend == nil {
			c.Next()
			return
		}
		if provider, ok := backend.(interface {
			ForRequest(context.Context, string) assistantBackend
		}); ok {
			c.Set(assistantServiceBackendKey, provider.ForRequest(c.Request.Context(), tokenFromRequest(c)))
		}
		c.Next()
	})
	group.GET("/capabilities", api.capabilities)
	group.GET("/profile", api.getProfile)
	group.PUT("/profile", api.saveProfile)
	group.POST("/subjects/manage", api.manageSubjects)
	group.GET("/model", api.getModel)
	group.PUT("/model", api.saveModel)
	group.GET("/conversations", api.listConversations)
	group.POST("/conversations", api.createConversation)
	group.GET("/conversations/:id", api.getConversation)
	group.PATCH("/conversations/:id", api.renameConversation)
	group.POST("/conversations/:id/archive", api.archiveConversation)
	group.GET("/conversations/:id/events", api.events)
	group.POST("/conversations/:id/turns", api.turn)
	group.POST("/conversations/:id/stop", api.stop)
}

func assistantFailure(c *gin.Context, status int, code, message string) {
	c.AbortWithStatusJSON(status, gin.H{"code": status, "message": message, "msg": message, "data": nil, "error": code})
}

func assistantError(c *gin.Context, err error) {
	var serviceErr *assistantServiceError
	if errors.As(err, &serviceErr) {
		message := "助手服务暂时不可用"
		switch serviceErr.StatusCode {
		case http.StatusUnauthorized:
			message = "请先登录"
		case http.StatusNotFound:
			message = "助手资源不存在"
		case http.StatusConflict:
			message = "会话状态已变化，请刷新后重试"
		case http.StatusBadRequest:
			message = "助手请求参数不正确"
		case http.StatusServiceUnavailable:
			message = "服务端凭据或助手服务未就绪"
		}
		assistantFailure(c, serviceErr.StatusCode, serviceErr.Code, message)
		return
	}
	switch code := assistant.ErrorCode(err); code {
	case assistant.CodeBusy:
		assistantFailure(c, http.StatusConflict, code, "该会话正在生成，请先停止或刷新")
	case assistant.CodeStale:
		assistantFailure(c, http.StatusConflict, code, "会话已在其他设备更新，请刷新后继续")
	case assistant.CodeRequestReused:
		assistantFailure(c, http.StatusConflict, code, "请求标识已用于另一项请求")
	case assistant.CodeArchived:
		assistantFailure(c, http.StatusConflict, code, "该会话已归档")
	case assistant.CodeNotFound:
		assistantFailure(c, http.StatusNotFound, code, "会话不存在")
	case assistant.CodeModelRequired:
		assistantFailure(c, http.StatusConflict, code, "请先配置模型服务")
	case assistant.CodeMasterKey:
		assistantFailure(c, http.StatusServiceUnavailable, code, "服务端凭据配置未就绪")
	case assistant.CodeInvalidInput, assistant.CodeInvalidModelURL, assistant.CodeEventReused:
		assistantFailure(c, http.StatusBadRequest, code, "助手请求参数不正确")
	default:
		assistantFailure(c, http.StatusInternalServerError, "ASSISTANT_INTERNAL", "助手服务暂不可用")
	}
}

func assistantOwner(c *gin.Context) (int64, bool) {
	owner, ok := datumUserIDFrom(c)
	if !ok {
		assistantFailure(c, http.StatusUnauthorized, "ASSISTANT_AUTH", "请先登录")
		return 0, false
	}
	return owner, true
}

func assistantConversationsOnly(backend assistantBackend, c *gin.Context) bool {
	if backend == nil {
		assistantFailure(c, http.StatusServiceUnavailable, "ASSISTANT_UNAVAILABLE", "助手功能未启用")
		return false
	}
	return true
}

func (h *assistantHTTP) capabilities(c *gin.Context) {
	success(c, gin.H{
		"enabled":  h.enabled && h.backend != nil && h.runner != nil && h.runner.Ready(),
		"runtime":  gin.H{"name": "deepseek-harness", "version": assistantdsh.PinnedDSHVersion, "protocol": "sdk-v1"},
		"features": gin.H{"profile": true, "conversations": true, "catalog": true, "documents": false, "ocr": false},
	})
}

func (h *assistantHTTP) getProfile(c *gin.Context) {
	owner, ok := assistantOwner(c)
	if !ok || !assistantConversationsOnly(h.backend, c) {
		return
	}
	profile, err := h.backendFor(c).GetProfile(owner)
	if err != nil {
		assistantError(c, err)
		return
	}
	success(c, profile)
}

func (h *assistantHTTP) saveProfile(c *gin.Context) {
	owner, ok := assistantOwner(c)
	if !ok || !assistantConversationsOnly(h.backend, c) {
		return
	}
	var input assistant.Profile
	if err := c.ShouldBindJSON(&input); err != nil {
		assistantFailure(c, http.StatusBadRequest, "ASSISTANT_INVALID_INPUT", "学习画像格式不正确")
		return
	}
	updated, err := h.backendFor(c).SaveProfile(owner, input)
	if err != nil {
		assistantError(c, err)
		return
	}
	success(c, updated)
}

func (h *assistantHTTP) manageSubjects(c *gin.Context) {
	owner, ok := assistantOwner(c)
	if !ok || !assistantConversationsOnly(h.backend, c) {
		return
	}
	backend, supported := h.backendFor(c).(assistantSubjectBackend)
	if !supported {
		assistantFailure(c, http.StatusServiceUnavailable, "ASSISTANT_UNAVAILABLE", "科目管理服务未启用")
		return
	}
	var input assistant.SubjectManageRequest
	decoder := json.NewDecoder(c.Request.Body)
	// The subject action contract has no room for userId, URL, token, method
	// or DSH paths; reject unknown keys before any backend call.
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		assistantFailure(c, http.StatusBadRequest, assistant.CodeInvalidInput, "科目管理请求格式不正确")
		return
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		assistantFailure(c, http.StatusBadRequest, assistant.CodeInvalidInput, "科目管理请求格式不正确")
		return
	}
	normalized, err := assistant.ValidateSubjectManageRequest(input)
	if err != nil {
		assistantError(c, err)
		return
	}
	result, err := backend.ManageSubjects(owner, normalized)
	if err != nil {
		assistantError(c, err)
		return
	}
	success(c, result)
}

func (h *assistantHTTP) getModel(c *gin.Context) {
	owner, ok := assistantOwner(c)
	if !ok || !assistantConversationsOnly(h.backend, c) {
		return
	}
	model, err := h.backendFor(c).GetModel(owner)
	if err != nil {
		assistantError(c, err)
		return
	}
	success(c, model)
}

func (h *assistantHTTP) saveModel(c *gin.Context) {
	owner, ok := assistantOwner(c)
	if !ok || !assistantConversationsOnly(h.backend, c) {
		return
	}
	var input assistant.ModelSettingsUpdate
	if err := c.ShouldBindJSON(&input); err != nil {
		assistantFailure(c, http.StatusBadRequest, "ASSISTANT_INVALID_INPUT", "模型设置格式不正确")
		return
	}
	updated, err := h.backendFor(c).SaveModel(owner, input)
	if err != nil {
		assistantError(c, err)
		return
	}
	success(c, updated)
}

func (h *assistantHTTP) listConversations(c *gin.Context) {
	owner, ok := assistantOwner(c)
	if !ok || !assistantConversationsOnly(h.backend, c) {
		return
	}
	rows, err := h.backendFor(c).ListConversations(owner)
	if err != nil {
		assistantError(c, err)
		return
	}
	success(c, gin.H{"rows": rows, "total": len(rows)})
}

func (h *assistantHTTP) createConversation(c *gin.Context) {
	owner, ok := assistantOwner(c)
	if !ok || !assistantConversationsOnly(h.backend, c) {
		return
	}
	var input struct {
		Title     string `json:"title"`
		Workspace string `json:"workspace"`
	}
	if err := c.ShouldBindJSON(&input); err != nil && !errors.Is(err, io.EOF) {
		assistantFailure(c, http.StatusBadRequest, "ASSISTANT_INVALID_INPUT", "会话标题格式不正确")
		return
	}
	conversation, err := h.backendFor(c).CreateConversation(owner, input.Title, input.Workspace)
	if err != nil {
		assistantError(c, err)
		return
	}
	success(c, conversation)
}

func (h *assistantHTTP) getConversation(c *gin.Context) {
	owner, ok := assistantOwner(c)
	if !ok || !assistantConversationsOnly(h.backend, c) {
		return
	}
	conversation, err := h.backendFor(c).GetConversation(owner, c.Param("id"))
	if err != nil {
		assistantError(c, err)
		return
	}
	success(c, conversation)
}

func (h *assistantHTTP) renameConversation(c *gin.Context) {
	owner, ok := assistantOwner(c)
	if !ok || !assistantConversationsOnly(h.backend, c) {
		return
	}
	var input struct {
		Title     string `json:"title"`
		Workspace string `json:"workspace"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		assistantFailure(c, http.StatusBadRequest, "ASSISTANT_INVALID_INPUT", "会话标题格式不正确")
		return
	}
	conversation, err := h.backendFor(c).UpdateConversation(owner, c.Param("id"), input.Title, input.Workspace)
	if err != nil {
		assistantError(c, err)
		return
	}
	success(c, conversation)
}

func (h *assistantHTTP) archiveConversation(c *gin.Context) {
	owner, ok := assistantOwner(c)
	if !ok || !assistantConversationsOnly(h.backend, c) {
		return
	}
	conversation, err := h.backendFor(c).GetConversation(owner, c.Param("id"))
	if err == nil && conversation.State == assistant.ConversationStateRunning && h.runner != nil {
		// Archive also stops its worker. Publication must still pass the archived guard.
		err = h.runner.Stop(owner, conversation.ID, conversation.Generation)
	}
	if err != nil {
		assistantError(c, err)
		return
	}
	conversation, err = h.backendFor(c).ArchiveConversation(owner, c.Param("id"))
	if err != nil {
		assistantError(c, err)
		return
	}
	success(c, conversation)
}

func (h *assistantHTTP) events(c *gin.Context) {
	owner, ok := assistantOwner(c)
	if !ok || !assistantConversationsOnly(h.backend, c) {
		return
	}
	after, limit := int64(0), 50
	if raw := c.Query("after"); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed < 0 {
			assistantFailure(c, http.StatusBadRequest, "ASSISTANT_INVALID_INPUT", "事件游标不正确")
			return
		}
		after = parsed
	}
	if raw := c.Query("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			assistantFailure(c, http.StatusBadRequest, "ASSISTANT_INVALID_INPUT", "事件条数不正确")
			return
		}
		limit = parsed
	}
	page, err := h.backendFor(c).ListEvents(owner, c.Param("id"), after, limit)
	if err != nil {
		assistantError(c, err)
		return
	}
	success(c, page)
}

type stopAssistantRequest struct {
	RequestID  string `json:"requestId"`
	Generation int64  `json:"generation"`
}

func (h *assistantHTTP) turn(c *gin.Context) {
	if !h.enabled {
		assistantFailure(c, http.StatusServiceUnavailable, "ASSISTANT_UNAVAILABLE", "助手功能未启用")
		return
	}
	owner, ok := assistantOwner(c)
	if !ok || !assistantConversationsOnly(h.backend, c) || h.runner == nil {
		if c.IsAborted() {
			return
		}
		assistantFailure(c, http.StatusServiceUnavailable, "ASSISTANT_UNAVAILABLE", "助手执行服务未启用")
		return
	}
	var input assistant.TurnRequest
	if err := c.ShouldBindJSON(&input); err != nil {
		assistantFailure(c, http.StatusBadRequest, "ASSISTANT_INVALID_INPUT", "提问格式不正确")
		return
	}
	accepted, err := h.backendFor(c).BeginTurn(owner, c.Param("id"), input)
	if err != nil {
		assistantError(c, err)
		return
	}
	if !accepted.Replayed {
		if err := h.runner.Start(owner, c.Param("id"), accepted, strings.TrimSpace(input.Text), tokenFromRequest(c)); err != nil {
			_, _ = h.backendFor(c).FinishTurn(owner, c.Param("id"), accepted.RequestID, accepted.Generation, assistant.TurnStateFailed)
			assistantFailure(c, http.StatusServiceUnavailable, "ASSISTANT_RUNTIME_UNAVAILABLE", "助手执行服务暂时不可用")
			return
		}
	}
	c.JSON(http.StatusAccepted, gin.H{"code": 0, "message": "ok", "msg": "ok", "data": accepted})
}

func (h *assistantHTTP) stop(c *gin.Context) {
	owner, ok := assistantOwner(c)
	if !ok || !assistantConversationsOnly(h.backend, c) {
		return
	}
	var input stopAssistantRequest
	if err := c.ShouldBindJSON(&input); err != nil {
		assistantFailure(c, http.StatusBadRequest, "ASSISTANT_INVALID_INPUT", "停止请求格式不正确")
		return
	}
	event, err := h.backendFor(c).Stop(owner, c.Param("id"), input.RequestID, input.Generation)
	if err != nil {
		assistantError(c, err)
		return
	}
	if h.runner != nil {
		_ = h.runner.Stop(owner, c.Param("id"), input.Generation)
	}
	success(c, event)
}
