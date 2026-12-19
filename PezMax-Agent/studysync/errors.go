package studysync

import (
	"encoding/json"
	"net/http"
)

// Fixed public error codes from docs/study-sync.md. Never add upstream
// diagnostics, paths or token text to these responses.
const (
	codeInvalidInput     = "INVALID_INPUT"
	codeRevisionConflict = "REVISION_CONFLICT"
	codeMemoryHibernated = "MEMORY_HIBERNATED"
	codeRequestReused    = "REQUEST_REUSED"
	codeTurnStale        = "TURN_STALE"
	codeTurnOwner        = "TURN_OWNER"
	codeNoActiveTurn     = "NO_ACTIVE_TURN"
	codeArtifactNotFound = "ARTIFACT_NOT_FOUND"
	codeArtifactTooLarge = "ARTIFACT_TOO_LARGE"
	codeStorageLimit     = "STORAGE_LIMIT"
	codeNotFound         = "NOT_FOUND"
	codeAuthRequired     = "AUTH_REQUIRED"
	codeAuthInvalid      = "AUTH_INVALID"
	codeAuthUnavailable  = "AUTH_UNAVAILABLE"
	codeServiceDisabled  = "SERVICE_DISABLED"
	codeDLCUnavailable   = "DLC_UNAVAILABLE"
	codeDLCNotFound      = "DLC_NOT_FOUND"
	codeMethodNotAllowed = "METHOD_NOT_ALLOWED"
	codeInternal         = "INTERNAL_ERROR"
)

var fixedMessages = map[string]string{
	codeInvalidInput:     "请求格式无效",
	codeRevisionConflict: "修订号冲突",
	codeMemoryHibernated: "记忆功能已关闭",
	codeRequestReused:    "请求标识已被其他内容使用",
	codeTurnStale:        "回合已过期或不在当前状态",
	codeTurnOwner:        "仅创建该回合的设备可执行",
	codeNoActiveTurn:     "当前没有活动回合",
	codeArtifactNotFound: "附件不存在",
	codeArtifactTooLarge: "附件超过单文件大小上限",
	codeStorageLimit:     "用户存储空间不足",
	codeNotFound:         "资源不存在",
	codeAuthRequired:     "需要登录身份",
	codeAuthInvalid:      "身份验证失败",
	codeAuthUnavailable:  "身份服务暂时不可用",
	codeServiceDisabled:  "服务未启用",
	codeDLCUnavailable:   "DLC 内容暂时不可用",
	codeDLCNotFound:      "DLC 内容不存在",
	codeMethodNotAllowed: "请求方法不支持",
	codeInternal:         "服务暂时不可用",
}

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type errorResponse struct {
	Error           apiError `json:"error"`
	CurrentRevision *int64   `json:"currentRevision,omitempty"`
}

func writeError(w http.ResponseWriter, status int, code string, currentRevision *int64) {
	message, ok := fixedMessages[code]
	if !ok {
		message = fixedMessages[codeInternal]
		code = codeInternal
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(errorResponse{
		Error:           apiError{Code: code, Message: message},
		CurrentRevision: currentRevision,
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
