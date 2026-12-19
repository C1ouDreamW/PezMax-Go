package assistantdsh

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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

func TestRuntimeKeepsSecretsOutOfArgumentsAndInEnvironmentOnly(t *testing.T) {
	if os.Getenv("GO_WANT_DSH_HELPER") == "1" {
		return
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const secretKey = "fixture-secret-model-api-key-91a7"
	const secretToken = "fixture-secret-platform-token-77b3"
	root := t.TempDir()
	runtime, err := Start(Config{
		NodePath:  executable,
		CLIPath:   executable,
		Home:      filepath.Join(root, "home"),
		Workspace: filepath.Join(root, "workspace"),
		Environment: map[string]string{
			"GO_WANT_DSH_HELPER":   "1",
			"PEZMAX_MODEL_API_KEY": secretKey,
			"PEZMAX_CATALOG_TOKEN": secretToken,
		},
		VersionCheck: func(string) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	arguments := strings.Join(runtime.cmd.Args, "\x00")
	if strings.Contains(arguments, secretKey) || strings.Contains(arguments, secretToken) {
		t.Fatal("runtime secrets must never be passed in process arguments")
	}
	environment := strings.Join(runtime.cmd.Env, "\x00")
	if !strings.Contains(environment, "PEZMAX_MODEL_API_KEY="+secretKey) || !strings.Contains(environment, "PEZMAX_CATALOG_TOKEN="+secretToken) {
		t.Fatal("explicit runtime secrets must be supplied through the child environment")
	}
	if strings.Contains(arguments, "--patch") {
		t.Fatal("unexpected patch argument in fixture runtime")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := runtime.Close(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestRuntimeEnvironmentIsScrubbedAndExplicitEnvIsBounded(t *testing.T) {
	t.Setenv("PEZMAX_CATALOG_TOKEN", "inherited-secret-token")
	t.Setenv("OPENAI_API_KEY", "inherited-secret-key")
	t.Setenv("DSH_HOME", "inherited-home-must-not-win")
	home := filepath.Join(t.TempDir(), "home")
	runtime := &Runtime{config: Config{Home: home, Environment: map[string]string{
		"PEZMAX_MODEL_API_KEY": "configured-key",
		"PEZMAX_CATALOG_TOKEN": "configured-token",
	}}}
	environment := runtime.environment()
	joined := strings.Join(environment, "\x00")
	for _, forbidden := range []string{"inherited-secret-token", "inherited-secret-key", "inherited-home-must-not-win"} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("scrubbed environment leaked inherited value %q", forbidden)
		}
	}
	for _, required := range []string{
		"DSH_HOME=" + home,
		"DSH_AGENTS_HOME=" + filepath.Join(home, "agents"),
		"DSH_TELEMETRY_DISABLED=1",
		"DSH_PERMISSION_MODE=read-only",
		"ELECTRON_RUN_AS_NODE=1",
		"PEZMAX_MODEL_API_KEY=configured-key",
		"PEZMAX_CATALOG_TOKEN=configured-token",
	} {
		if !strings.Contains(joined, required) {
			t.Errorf("runtime environment missing %q", required)
		}
	}
	provision := strings.Join(ProvisionEnvironment(home), "\x00")
	if strings.Contains(provision, "configured-key") || strings.Contains(provision, "configured-token") || strings.Contains(provision, "inherited-secret") {
		t.Fatal("provision environment must not expose runtime secrets")
	}
	if !strings.Contains(provision, "DSH_HOME="+home) {
		t.Fatal("provision environment must isolate the private home")
	}
}

func TestRuntimeInterruptKillsAndReapsHelperProcess(t *testing.T) {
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
	if err := runtime.Interrupt(); err != nil {
		t.Fatalf("interrupt failed: %v", err)
	}
	select {
	case <-runtime.done:
	default:
		t.Fatal("interrupted worker process was not reaped")
	}
	if err := runtime.Interrupt(); err != nil {
		t.Fatalf("repeated interrupt must be idempotent: %v", err)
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
