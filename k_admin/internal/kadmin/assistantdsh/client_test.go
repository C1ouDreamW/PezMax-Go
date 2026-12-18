package assistantdsh

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// TestRuntimeHelperProcess is a real subprocess with no external dependencies.
func TestRuntimeHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_DSH_HELPER") != "1" {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	write := func(value any) {
		encoded, _ := json.Marshal(value)
		fmt.Printf("%s\n", encoded)
	}
	for scanner.Scan() {
		var request struct {
			ID     uint64          `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result struct {
				Cancelled bool `json:"cancelled"`
			} `json:"result"`
		}
		if json.Unmarshal(scanner.Bytes(), &request) != nil {
			return
		}
		if request.Method == "" && request.Result.Cancelled {
			// A host reply is not a response to the next pending request ID.
			continue
		}
		server := "deepseek-harness-sdk-runtime"
		if os.Getenv("GO_DSH_WRONG_SERVER") == "1" {
			server = "other-runtime"
		}
		switch request.Method {
		case "initialize":
			write(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": map[string]any{"serverInfo": map[string]string{"name": server, "version": "0.0.1"}}})
		case "session/prompt":
			write(map[string]any{"jsonrpc": "2.0", "method": "session.event", "params": map[string]any{"sessionId": "another-session", "event": map[string]any{"seq": 1, "type": "assistant/message", "data": map[string]any{}}}})
			write(map[string]any{"jsonrpc": "2.0", "method": "session.event", "params": map[string]any{"sessionId": "session-one", "event": map[string]any{"seq": 2, "type": "tool/call", "data": map[string]any{"callId": "call-1", "name": "search_resources", "arguments": "{}"}}}})
			write(map[string]any{"jsonrpc": "2.0", "id": 99, "method": "user-question/ask", "params": map[string]any{"requestId": "question-1", "questions": []any{}}})
			write(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": map[string]any{"messageId": "message-1"}})
		case "session/resume", "session/wait", "shutdown":
			write(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": map[string]any{}})
			if request.Method == "shutdown" {
				if status := os.Getenv("GO_DSH_EXIT_STATUS"); status != "" {
					code, _ := strconv.Atoi(status)
					os.Exit(code)
				}
				return
			}
		}
	}
}

func TestRuntimeRoundTripAndInterleavedHostRequest(t *testing.T) {
	if os.Getenv("GO_WANT_DSH_HELPER") == "1" {
		return
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	runtime, err := Start(Config{NodePath: executable, CLIPath: executable, Home: filepath.Join(root, "home"), Workspace: filepath.Join(root, "workspace"), Environment: map[string]string{"GO_WANT_DSH_HELPER": "1"}, VersionCheck: func(string) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := runtime.Initialize(ctx, "fixture", "fixture-model", 4096); err != nil {
		t.Fatal(err)
	}
	seen := make(chan PublicEvent, 1)
	runtime.OnNotification = func(raw []byte) error {
		event, ok, err := NewProjector().Project(raw, "session-one")
		if err != nil {
			return err
		}
		if ok {
			seen <- event
		}
		return nil
	}
	if err := runtime.Prompt(ctx, "session-one", "find papers"); err != nil {
		t.Fatal(err)
	}
	if err := runtime.Resume(ctx, "session-one"); err != nil {
		t.Fatal(err)
	}
	if err := runtime.Close(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-seen:
		if event.Kind != "progress" || event.Code != "searching" {
			t.Fatalf("unexpected projected event: %#v", event)
		}
	default:
		t.Fatal("search notification was not delivered")
	}
}

func TestRuntimeInitializeRejectsWrongServer(t *testing.T) {
	if os.Getenv("GO_WANT_DSH_HELPER") == "1" {
		return
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := Start(Config{NodePath: executable, CLIPath: executable, Home: t.TempDir() + "/home", Workspace: t.TempDir() + "/work", Environment: map[string]string{"GO_WANT_DSH_HELPER": "1", "GO_DSH_WRONG_SERVER": "1"}, VersionCheck: func(string) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := runtime.Initialize(ctx, "fixture", "fixture-model", 4096); err == nil {
		t.Fatal("wrong server identity must reject initialization")
	}
	if err := runtime.Close(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestRuntimeCloseReturnsProcessExitFailure(t *testing.T) {
	if os.Getenv("GO_WANT_DSH_HELPER") == "1" {
		return
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	runtime, err := Start(Config{NodePath: executable, CLIPath: executable, Home: filepath.Join(root, "home"), Workspace: filepath.Join(root, "workspace"), Environment: map[string]string{"GO_WANT_DSH_HELPER": "1", "GO_DSH_EXIT_STATUS": "23"}, VersionCheck: func(string) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := runtime.Initialize(ctx, "fixture", "fixture-model", 4096); err != nil {
		t.Fatal(err)
	}
	if err := runtime.Close(ctx); err == nil {
		t.Fatal("a failed runtime process must not close successfully")
	}
}

func TestVerifyDSHVersionReadsActualPackage(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "package.json")
	if err := os.WriteFile(path, []byte(`{"name":"@deepseek-ai/dsh","version":"0.2.1-alpha.2"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := VerifyDSHVersion(filepath.Join(dir, "lib", "bin.js")); err == nil {
		t.Fatal("another installed runtime version must not satisfy the pin")
	}
	for _, name := range []string{"@deepseek-ai/dsh", "@deepseek-ai/dsh-desktop-host"} {
		if err := os.WriteFile(path, []byte(`{"name":"`+name+`","version":"`+PinnedDSHVersion+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := VerifyDSHVersion(filepath.Join(dir, "lib", "bin.js")); err != nil {
			t.Fatalf("exact package %s must satisfy the pin: %v", name, err)
		}
	}
	for _, version := range []string{"0.3.0-rc.3", "0.3.0-rc.5", "0.3.0", "latest"} {
		if err := os.WriteFile(path, []byte(`{"name":"@deepseek-ai/dsh-desktop-host","version":"`+version+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := VerifyDSHVersion(filepath.Join(dir, "lib", "bin.js")); err == nil {
			t.Fatalf("unapproved runtime version %q must fail", version)
		}
	}
	if err := os.WriteFile(path, []byte(`{"name":"@deepseek-ai/dsh-unapproved","version":"`+PinnedDSHVersion+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := VerifyDSHVersion(filepath.Join(dir, "lib", "bin.js")); err == nil {
		t.Fatal("an unrelated package with the same version must fail")
	}
}
