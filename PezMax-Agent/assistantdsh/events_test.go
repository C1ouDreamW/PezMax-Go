package assistantdsh

import (
	"encoding/json"
	"strings"
	"testing"
)

func eventFixture(session, kind string, seq int64, data any) []byte {
	encoded, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "method": "session.event",
		"params": map[string]any{"sessionId": session, "event": map[string]any{"type": kind, "seq": seq, "time": 123, "data": data}},
	})
	return encoded
}

func TestProjectorPublishesOnlyPublicTextAndSearchProgress(t *testing.T) {
	projector := NewProjector("fixture-api-key", "fixture-platform-token")
	message := map[string]any{"message": map[string]any{
		"source": map[string]string{"kind": "model"},
		"content": []map[string]string{
			{"type": "reasoning", "text": "secret thought"},
			{"type": "text", "text": "找到两项 usable 资料，fixture-api-key"},
		},
	}}
	result, ok, err := projector.Project(eventFixture("session-1", "assistant/message", 3, message), "session-1")
	if err != nil || !ok {
		t.Fatalf("project assistant: ok=%v err=%v", ok, err)
	}
	if result.Kind != "message" || result.Role != "assistant" || strings.Contains(result.Text, "secret thought") || strings.Contains(result.Text, "fixture-api-key") {
		t.Fatalf("unsafe public message: %#v", result)
	}
	call, ok, err := projector.Project(eventFixture("session-1", "tool/call", 4, map[string]any{"callId": "c1", "name": "search_resources", "arguments": `{"token":"fixture-platform-token"}`}), "session-1")
	if err != nil || !ok || call.Label != "正在查找试卷、电子书和网课书签" {
		t.Fatalf("project search: %#v ok=%v err=%v", call, ok, err)
	}
	done, ok, err := projector.Project(eventFixture("session-1", "tool/result", 5, map[string]any{"message": map[string]any{"toolCallId": "c1"}}), "session-1")
	if err != nil || !ok || done.State != "done" {
		t.Fatalf("project result: %#v ok=%v err=%v", done, ok, err)
	}
	encoded, _ := json.Marshal([]PublicEvent{result, call, done})
	for _, forbidden := range []string{"secret thought", "fixture-platform-token", "fixture-api-key", `"arguments"`, `"apiKey"`} {
		if strings.Contains(string(encoded), forbidden) {
			t.Errorf("public projection leaked %q", forbidden)
		}
	}
}

func TestProjectorFiltersOtherSessionsAttemptsAndUnknownEvents(t *testing.T) {
	projector := NewProjector()
	data := map[string]any{"message": map[string]any{"content": []map[string]string{{"type": "text", "text": "other user"}}}}
	for _, test := range []struct {
		name    string
		session string
		kind    string
	}{{"other session", "session-2", "assistant/message"}, {"failed attempt", "session-1", "assistant/attempt"}, {"private header", "session-1", "request/header"}} {
		if _, ok, err := projector.Project(eventFixture(test.session, test.kind, 9, data), "session-1"); ok || err != nil {
			t.Errorf("%s: ok=%v err=%v", test.name, ok, err)
		}
	}
}

func TestProjectorBoundsToolFailureAndTurnOutcome(t *testing.T) {
	projector := NewProjector()
	result, ok, err := projector.Project(eventFixture("session-1", "tool/result", 2, map[string]any{"message": map[string]any{"toolCallId": "unknown"}, "error": map[string]string{"message": "private provider body"}}), "session-1")
	if err != nil || ok {
		t.Fatalf("unrelated result must be ignored: %#v %v %v", result, ok, err)
	}
	turn, ok, err := projector.Project(eventFixture("session-1", "turn/end", 3, map[string]any{"reason": map[string]string{"kind": "error"}, "error": "private"}), "session-1")
	if err != nil || !ok || turn.State != "failed" || strings.Contains(turn.Label, "private") {
		t.Fatalf("unsafe turn projection: %#v %v %v", turn, ok, err)
	}
}

func TestRuntimeConfigRejectsUnsafeIsolationInputs(t *testing.T) {
	config := Config{NodePath: "node", CLIPath: "relative/cli", Home: "/home", Workspace: "/workspace"}
	if err := config.validate(); err == nil {
		t.Fatal("relative runtime paths must not pass")
	}
	config = Config{NodePath: "/node", CLIPath: "/cli", Home: "/home", Workspace: "/workspace", Environment: map[string]string{"KEY": "line\nbreak"}}
	if err := config.validate(); err == nil {
		t.Fatal("newline in runtime environment must not pass")
	}
	config = Config{NodePath: "/node", CLIPath: "/cli", Home: "/home", Workspace: "/workspace", Profile: "desktop"}
	if err := config.validate(); err == nil {
		t.Fatal("non sdk-minimal profiles must not pass")
	}
	config = Config{NodePath: "/node", CLIPath: "/cli", Home: "/home", Workspace: "/workspace", PatchPaths: []string{"relative.json"}}
	if err := config.validate(); err == nil {
		t.Fatal("relative patch paths must not pass")
	}
}
