package kadmin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/GoAdminGroup/go-admin/internal/kadmin/assistant"
)

func TestAssistantServiceGatewayPreservesBearerRoutesAndDTOs(t *testing.T) {
	t.Setenv("KADMIN_ASSISTANT_INSECURE_HTTP", "true")
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path == "/readyz" {
			writeTestJSON(t, w, http.StatusOK, map[string]any{"enabled": true})
			return
		}
		if r.Header.Get("Authorization") != "Bearer synthetic-platform-token" {
			t.Errorf("original platform bearer was not forwarded")
		}
		if r.Header.Get("X-Owner-Id") != "" || r.Header.Get("X-User-Id") != "" {
			t.Errorf("caller-controlled owner headers must not be forwarded")
		}
		switch r.URL.Path {
		case "/v1/assistant/profile":
			writeTestJSON(t, w, http.StatusOK, map[string]any{"data": map[string]any{"major": "程序设计", "subjects": []string{"程序设计"}, "revision": 1}})
		case "/v1/assistant/model":
			if r.Method == http.MethodPut {
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if body["apiKey"] != "synthetic-model-key" {
					t.Errorf("model write payload changed: %#v", body)
				}
			}
			writeTestJSON(t, w, http.StatusOK, map[string]any{"data": map[string]any{"model": "deepseek/deepseek-v4.1-flash", "hasApiKey": true, "apiKeySet": true, "remember": true}})
		case "/v1/assistant/conversations":
			writeTestJSON(t, w, http.StatusOK, map[string]any{"data": map[string]any{"id": "conv_test123", "title": "实验助手", "workspace": "程序设计", "state": "idle", "version": 1}})
		case "/v1/assistant/conversations/conv_test123/turns":
			writeTestJSON(t, w, http.StatusAccepted, map[string]any{"data": map[string]any{"requestId": "synthetic-turn", "generation": 1, "version": 3, "state": "accepted", "replayed": false}})
		case "/v1/assistant/conversations/conv_test123/archive":
			writeTestJSON(t, w, http.StatusOK, map[string]any{"data": map[string]any{"id": "conv_test123", "state": "archived", "version": 4}})
		default:
			writeTestJSON(t, w, http.StatusNotFound, map[string]any{"error": "ASSISTANT_NOT_FOUND"})
		}
	}))
	defer server.Close()
	gateway, err := newAssistantServiceBackend(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer gateway.Close()
	backend := gateway.ForRequest(context.Background(), "synthetic-platform-token")
	profile, err := backend.GetProfile(7)
	if err != nil || profile.Major != "程序设计" || profile.Revision != 1 {
		t.Fatalf("profile forwarding failed: %#v %v", profile, err)
	}
	model, err := backend.SaveModel(7, assistant.ModelSettingsUpdate{BaseURL: "https://example.invalid/v1", Model: "deepseek/deepseek-v4.1-flash", APIKey: "synthetic-model-key", Remember: true})
	if err != nil || !model.HasAPIKey || !model.APIKeySet || !model.Remember || model.Model != "deepseek/deepseek-v4.1-flash" {
		t.Fatalf("model forwarding or redaction failed: %#v %v", model, err)
	}
	created, err := backend.CreateConversation(7, "实验助手", "程序设计")
	if err != nil || created.ID != "conv_test123" || created.Workspace != "程序设计" {
		t.Fatalf("conversation create failed: %#v %v", created, err)
	}
	accepted, err := backend.BeginTurn(7, created.ID, assistant.TurnRequest{RequestID: "synthetic-turn", BaseVersion: created.Version, Text: "Hello"})
	if err != nil || accepted.State != "accepted" || accepted.Generation != 1 || accepted.Replayed {
		t.Fatalf("accepted turn failed: %#v %v", accepted, err)
	}
	archived, err := backend.ArchiveConversation(7, created.ID)
	if err != nil || archived.State != assistant.ConversationStateArchived || archived.Version != 4 {
		t.Fatalf("archive must return the complete conversation: %#v %v", archived, err)
	}
	if !gateway.Ready() {
		t.Fatal("the Agent /readyz endpoint must determine readiness")
	}
}

func TestAssistantServiceGatewayTypedErrorsAndIDBoundaries(t *testing.T) {
	t.Setenv("KADMIN_ASSISTANT_INSECURE_HTTP", "true")
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeTestJSON(t, w, http.StatusInternalServerError, map[string]any{
			"error":  "sensitive-upstream-body-not-for-public",
			"apiKey": "synthetic-secret-in-error-body",
		})
	}))
	defer server.Close()
	gateway, err := newAssistantServiceBackend(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	backend := gateway.ForRequest(context.Background(), "synthetic-platform-token")
	_, err = backend.GetProfile(7)
	var serviceErr *assistantServiceError
	if !errors.As(err, &serviceErr) || serviceErr.Code != "ASSISTANT_UNAVAILABLE" {
		t.Fatalf("upstream body must not become the public error: %T %v", err, err)
	}
	if strings.Contains(err.Error(), "synthetic-secret-in-error-body") {
		t.Fatalf("upstream credential leaked: %v", err)
	}
	before := calls.Load()
	_, err = backend.GetConversation(7, "../other")
	if !errors.Is(err, assistant.ErrInvalidInput) {
		t.Fatalf("invalid conversation id must fail closed: %v", err)
	}
	if calls.Load() != before {
		t.Fatalf("invalid ID reached the network")
	}
	_, err = gateway.ForRequest(context.Background(), "").GetProfile(7)
	if !errors.As(err, &serviceErr) || serviceErr.StatusCode != http.StatusUnauthorized {
		t.Fatalf("missing bearer must not reach agent data: %v", err)
	}
}

func TestAssistantServiceFactoryKeepsBearerResolver(t *testing.T) {
	t.Setenv("KADMIN_ASSISTANT_SERVICE_URL", "https://assistant.internal.invalid")
	backend, runner, closeBackend := newAssistantServiceGateway(true)
	defer closeBackend()
	if backend == nil || runner == nil {
		t.Fatal("enabled gateway requires an Agent backend and health adapter")
	}
	provider, ok := backend.(interface {
		ForRequest(context.Context, string) assistantBackend
	})
	if !ok {
		t.Fatalf("factory returned an unbindable request adapter: %T", backend)
	}
	bound, ok := provider.ForRequest(context.Background(), "  synthetic-request-token  ").(*assistantServiceRequest)
	if !ok || bound.token != "synthetic-request-token" || bound.parent == nil {
		t.Fatal("factory did not preserve per-request bearer binding")
	}
}

func writeTestJSON(t *testing.T, w http.ResponseWriter, status int, body any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		t.Error(err)
	}
}
