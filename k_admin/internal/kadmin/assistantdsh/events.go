// Package assistantdsh contains the private DSH SDK transport and its public-event projection.
package assistantdsh

import (
	"encoding/json"
	"fmt"
	"strings"
)

// PublicEvent deliberately allows no raw tool arguments, reasoning, or provider errors.
type PublicEvent struct {
	SourceEventID string `json:"sourceEventId"`
	Kind          string `json:"kind"`
	Role          string `json:"role,omitempty"`
	Text          string `json:"text,omitempty"`
	Code          string `json:"code,omitempty"`
	Label         string `json:"label,omitempty"`
	State         string `json:"state"`
}

type notification struct {
	Method string `json:"method"`
	Params struct {
		SessionID string      `json:"sessionId"`
		Event     eventRecord `json:"event"`
		Status    string      `json:"status"`
	} `json:"params"`
}

type eventRecord struct {
	Type string          `json:"type"`
	Seq  int64           `json:"seq"`
	Data json.RawMessage `json:"data"`
}

type messageData struct {
	Message struct {
		Source struct {
			Kind string `json:"kind"`
		} `json:"source"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"message"`
}

type callData struct {
	CallID string `json:"callId"`
	Name   string `json:"name"`
}

type resultData struct {
	Message struct {
		ToolCallID string `json:"toolCallId"`
		IsError    bool   `json:"isError"`
	} `json:"message"`
	Error json.RawMessage `json:"error"`
}

type turnData struct {
	Reason struct {
		Kind string `json:"kind"`
	} `json:"reason"`
}

// Projector keeps only tiny correlation state needed to finish visible search phases.
type Projector struct {
	calls   map[string]string
	secrets []string
}

func NewProjector(secrets ...string) *Projector {
	var sensitive []string
	for _, secret := range secrets {
		if secret != "" {
			sensitive = append(sensitive, secret)
		}
	}
	return &Projector{calls: make(map[string]string), secrets: sensitive}
}

func (p *Projector) redact(value string) string {
	for _, secret := range p.secrets {
		value = strings.ReplaceAll(value, secret, "[已隐藏密钥]")
	}
	return value
}

func publicEvent(session string, event eventRecord, kind, state string) PublicEvent {
	return PublicEvent{SourceEventID: fmt.Sprintf("%s:%d:%s", session, event.Seq, kind), Kind: kind, State: state}
}

// Project turns a notification into at most one user-visible event. Unknown or
// private session events are intentionally ignored instead of being reflected upward.
func (p *Projector) Project(raw []byte, ownSession string) (PublicEvent, bool, error) {
	var notice notification
	if err := json.Unmarshal(raw, &notice); err != nil {
		return PublicEvent{}, false, fmt.Errorf("invalid DSH notification")
	}
	event := notice.Params.Event
	if notice.Method != "session.event" || notice.Params.SessionID != ownSession || event.Seq <= 0 {
		return PublicEvent{}, false, nil
	}
	switch event.Type {
	case "assistant/message":
		var data messageData
		if err := json.Unmarshal(event.Data, &data); err != nil {
			return PublicEvent{}, false, fmt.Errorf("invalid DSH assistant message")
		}
		var content strings.Builder
		for _, block := range data.Message.Content {
			if block.Type == "text" {
				content.WriteString(block.Text)
			}
		}
		if content.Len() == 0 {
			return PublicEvent{}, false, nil
		}
		result := publicEvent(ownSession, event, "message", "completed")
		result.Role, result.Text = "assistant", p.redact(content.String())
		return result, true, nil
	case "tool/call":
		var data callData
		if err := json.Unmarshal(event.Data, &data); err != nil {
			return PublicEvent{}, false, fmt.Errorf("invalid DSH tool call")
		}
		if data.Name != "search_resources" && data.Name != "pezmax_search_resources" {
			return PublicEvent{}, false, nil
		}
		p.calls[data.CallID] = data.Name
		result := publicEvent(ownSession, event, "progress", "running")
		result.Code, result.Label = "searching", "正在查找试卷、电子书和网课书签"
		return result, true, nil
	case "tool/result":
		var data resultData
		if err := json.Unmarshal(event.Data, &data); err != nil {
			return PublicEvent{}, false, fmt.Errorf("invalid DSH tool result")
		}
		if _, ok := p.calls[data.Message.ToolCallID]; !ok {
			return PublicEvent{}, false, nil
		}
		delete(p.calls, data.Message.ToolCallID)
		state := "done"
		if data.Message.IsError || len(data.Error) > 0 && string(data.Error) != "null" {
			state = "failed"
		}
		result := publicEvent(ownSession, event, "progress", state)
		result.Code = "searching"
		if state == "done" {
			result.Label = "已查找资料，正在整理回答"
		} else {
			result.Label = "查找资料失败"
		}
		return result, true, nil
	case "turn/end":
		var data turnData
		if err := json.Unmarshal(event.Data, &data); err != nil {
			return PublicEvent{}, false, fmt.Errorf("invalid DSH turn result")
		}
		state := "failed"
		if data.Reason.Kind == "completed" {
			state = "completed"
		}
		return publicEvent(ownSession, event, "turn", state), true, nil
	default:
		return PublicEvent{}, false, nil
	}
}
