package assistantdsh

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const maxFrameBytes = 8 * 1024 * 1024
const PinnedDSHVersion = "0.3.0-rc.4"

// Config identifies one isolated runtime. The CLI and patch versions are
// deployment-owned, never inferred from the receiver's own DSH profile.
type Config struct {
	NodePath    string
	CLIPath     string
	Profile     string
	Home        string
	Workspace   string
	PatchPaths  []string
	Environment map[string]string
	// VersionCheck is an ordinary deployment/test seam. Production uses the
	// package's own manifest, not the SDK server's meaningless protocol version.
	VersionCheck func(string) error
}

type Runtime struct {
	config Config
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	// OnNotification runs only the small public projection write, never another RPC.
	// Reading blocks rather than dropping committed events when that write is busy.
	OnNotification func([]byte) error

	writeMu sync.Mutex
	callMu  sync.Mutex
	pending sync.Map
	nextID  atomic.Uint64
	done    chan struct{}
	exitErr error
	once    sync.Once
}

type rpcResult struct {
	result json.RawMessage
	err    error
}

// SetNotificationHandler is installed before the worker starts a turn. The
// single reader goroutine keeps each event's write ordering.
func (r *Runtime) SetNotificationHandler(handler func([]byte) error) {
	r.OnNotification = handler
}

type rpcFrame struct {
	ID     *uint64         `json:"id"`
	Method string          `json:"method"`
	Params any             `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code int `json:"code"`
	} `json:"error"`
}

func (c Config) validate() error {
	for name, value := range map[string]string{"node": c.NodePath, "cli": c.CLIPath, "home": c.Home, "workspace": c.Workspace} {
		if !filepath.IsAbs(value) {
			return fmt.Errorf("DSH %s requires an absolute path", name)
		}
	}
	for _, patch := range c.PatchPaths {
		if !filepath.IsAbs(patch) {
			return errors.New("DSH patch requires an absolute path")
		}
	}
	if c.Profile != "" && c.Profile != "sdk-minimal" {
		return errors.New("unsupported DSH profile")
	}
	for key, value := range c.Environment {
		if key == "" || strings.ContainsAny(key+value, "\x00\r\n") {
			return errors.New("invalid DSH environment setting")
		}
	}
	return nil
}

func Start(config Config) (*Runtime, error) {
	if err := config.validate(); err != nil {
		return nil, err
	}
	checkVersion := config.VersionCheck
	if checkVersion == nil {
		checkVersion = VerifyDSHVersion
	}
	if err := checkVersion(config.CLIPath); err != nil {
		return nil, err
	}
	for _, dir := range []string{config.Home, config.Workspace} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("prepare DSH storage: %w", err)
		}
	}
	profile := config.Profile
	if profile == "" {
		profile = "sdk-minimal"
	}
	arguments := []string{}
	// The explicit Go test helper re-executes the test binary as the SDK server.
	// It must stop Go's flag parser before the separate DSH CLI flags while the
	// real SDK command keeps its unchanged argv. No secret is placed here.
	if config.Environment["GO_WANT_DSH_HELPER"] == "1" && config.NodePath == config.CLIPath {
		arguments = append(arguments, "-test.run=^TestRuntimeHelperProcess$", "--")
	}
	arguments = append(arguments, config.CLIPath, "--profile", profile)
	for _, patch := range config.PatchPaths {
		arguments = append(arguments, "--patch", patch)
	}
	runtime := &Runtime{config: config, done: make(chan struct{})}
	runtime.cmd = exec.Command(config.NodePath, arguments...)
	runtime.cmd.Dir = config.Workspace
	runtime.cmd.Env = runtime.environment()
	stdout, err := runtime.cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("open DSH output: %w", err)
	}
	stderr, err := runtime.cmd.StderrPipe()
	if err != nil {
		return nil, fmt.Errorf("open DSH diagnostics: %w", err)
	}
	runtime.stdin, err = runtime.cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("open DSH input: %w", err)
	}
	if err = runtime.cmd.Start(); err != nil {
		return nil, fmt.Errorf("start DSH: %w", err)
	}
	go runtime.read(stdout)
	go reportDiagnostics(stderr) // Emit only configured classification codes.
	go func() { runtime.exitErr = runtime.cmd.Wait(); close(runtime.done) }()
	return runtime, nil
}

// ProvisionEnvironment is the same scrubbed environment used for the worker;
// it never exposes the controller's profile, tokens or provider credentials.
func ProvisionEnvironment(home string) []string {
	return (&Runtime{config: Config{Home: home}}).environment()
}

func (r *Runtime) environment() []string {
	allowed := []string{"PATH", "SYSTEMROOT", "SYSTEMDRIVE", "COMSPEC", "WINDIR", "HOME", "USERPROFILE", "LOCALAPPDATA", "APPDATA", "PROGRAMDATA", "TEMP", "TMP", "NO_PROXY", "no_proxy"}
	result := make([]string, 0, len(allowed)+len(r.config.Environment)+8)
	for _, key := range allowed {
		if value, ok := os.LookupEnv(key); ok {
			result = append(result, key+"="+value)
		}
	}
	result = append(result, "ELECTRON_RUN_AS_NODE=1", "DSH_HOME="+r.config.Home,
		"DSH_AGENTS_HOME="+filepath.Join(r.config.Home, "agents"),
		"DSH_TELEMETRY_DISABLED=1", "DSH_PERMISSION_MODE=read-only", "DSH_PRIMARY_RUNTIME=",
		"OTEL_SDK_DISABLED=true", "LANGSMITH_TRACING=false", "LANGCHAIN_TRACING_V2=false")
	for key, value := range r.config.Environment {
		result = append(result, key+"="+value)
	}
	return result
}

// VerifyDSHVersion rejects a runtime merely because it happens to reside on
// this machine. Sdk registrations and patch IDs are valid only for this exact pin.
func VerifyDSHVersion(cliPath string) error {
	contents, err := os.ReadFile(filepath.Join(filepath.Dir(cliPath), "..", "package.json"))
	if err != nil {
		return fmt.Errorf("read DSH package version: %w", err)
	}
	var manifest struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(contents, &manifest); err != nil {
		return errors.New("DSH runtime does not match the pinned version")
	}
	knownPackage := manifest.Name == "@deepseek-ai/dsh" || manifest.Name == "@deepseek-ai/dsh-desktop-host"
	if !knownPackage || manifest.Version != PinnedDSHVersion {
		return errors.New("DSH runtime does not match the pinned version")
	}
	return nil
}

func (r *Runtime) read(output io.Reader) {
	scanner := bufio.NewScanner(output)
	scanner.Buffer(make([]byte, 64*1024), maxFrameBytes)
	for scanner.Scan() {
		var frame rpcFrame
		if err := json.Unmarshal(scanner.Bytes(), &frame); err != nil {
			r.failAll(errors.New("invalid DSH JSON-RPC frame"))
			continue
		}
		if frame.ID == nil && r.OnNotification != nil {
			if err := r.OnNotification(scanner.Bytes()); err != nil {
				r.failAll(err)
			}
		}
		if frame.ID != nil {
			if frame.Method != "" {
				r.respondToHost(*frame.ID, frame.Method)
				continue
			}
			if waiter, ok := r.pending.LoadAndDelete(*frame.ID); ok {
				result := rpcResult{result: frame.Result}
				if frame.Error != nil {
					reportRPCCode(frame.Error.Code)
					result.err = errors.New("DSH request rejected")
				}
				waiter.(chan rpcResult) <- result
			}
		}
	}
	if err := scanner.Err(); err != nil {
		r.failAll(errors.New("DSH frame exceeds protocol limits"))
		return
	}
	r.failAll(errors.New("DSH runtime stopped"))
}

func (r *Runtime) failAll(err error) {
	r.pending.Range(func(key, value any) bool {
		r.pending.Delete(key)
		value.(chan rpcResult) <- rpcResult{err: err}
		return true
	})
}

func (r *Runtime) respondToHost(id uint64, method string) {
	var result any
	switch method {
	case "user-question/ask":
		result = map[string]bool{"cancelled": true}
	default:
		result = map[string]string{"outcome": "rejected"}
	}
	// With no browser/user interaction in v1, never leave a tool or approval
	// waiter pending. Explicit rejection is not an approval.
	_ = r.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (r *Runtime) write(value any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	encoded = append(encoded, '\n')
	_, err = r.stdin.Write(encoded)
	return err
}

func (r *Runtime) call(ctx context.Context, method string, params any, target any) error {
	r.callMu.Lock()
	defer r.callMu.Unlock()
	id := r.nextID.Add(1)
	waiter := make(chan rpcResult, 1)
	r.pending.Store(id, waiter)
	defer r.pending.Delete(id)
	payload := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if method != "shutdown" {
		payload["params"] = params
	}
	if err := r.write(payload); err != nil {
		return fmt.Errorf("send DSH request: %w", err)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case answer := <-waiter:
		if answer.err != nil {
			return answer.err
		}
		if target != nil {
			return json.Unmarshal(answer.result, target)
		}
		return nil
	}
}

func (r *Runtime) Initialize(ctx context.Context, provider, model string, maxTokens int) error {
	if provider == "" || model == "" || maxTokens < 1 || maxTokens > 65536 {
		return errors.New("invalid model route or output limit")
	}
	var result struct {
		ServerInfo struct {
			Name string `json:"name"`
		} `json:"serverInfo"`
	}
	params := map[string]any{"cwd": r.config.Workspace, "provider": provider, "model": model,
		"approvalRequests": false, "maxTokens": maxTokens}
	if err := r.call(ctx, "initialize", params, &result); err != nil {
		return err
	}
	if result.ServerInfo.Name != "deepseek-harness-sdk-runtime" {
		return errors.New("unexpected DSH SDK server identity")
	}
	return nil
}

func (r *Runtime) Resume(ctx context.Context, sessionID string) error {
	if sessionID == "" {
		return errors.New("session is required")
	}
	return r.call(ctx, "session/resume", map[string]string{"sessionId": sessionID}, nil)
}

func (r *Runtime) Prompt(ctx context.Context, sessionID, text string) error {
	if sessionID == "" || strings.TrimSpace(text) == "" {
		return errors.New("session and prompt are required")
	}
	params := map[string]any{"sessionId": sessionID, "contentBlocks": []map[string]string{{"type": "text", "text": text}}, "timeZone": "Asia/Shanghai"}
	if err := r.call(ctx, "session/prompt", params, nil); err != nil {
		return err
	}
	return r.call(ctx, "session/wait", map[string]string{"sessionId": sessionID}, nil)
}

// Close is for an idle runtime. Interrupt is explicit abandonment, not proof
// that the remote model call stopped billing or that its final event was committed.
func (r *Runtime) Close(ctx context.Context) error {
	closeErr := r.call(ctx, "shutdown", nil, nil)
	r.once.Do(func() { _ = r.stdin.Close() })
	select {
	case <-r.done:
		if closeErr != nil {
			return closeErr
		}
		return r.exitErr
	case <-ctx.Done():
		if processErr := r.cmd.Process.Kill(); processErr != nil && !errors.Is(processErr, os.ErrProcessDone) {
			return processErr
		}
		select {
		case <-r.done:
		case <-time.After(5 * time.Second):
		}
		return ctx.Err()
	}
}

func (r *Runtime) Interrupt() error {
	r.once.Do(func() { _ = r.stdin.Close() })
	select {
	case <-r.done:
		return nil
	default:
	}
	if r.cmd != nil && r.cmd.Process != nil {
		// A process that exited between the check and Kill reports a platform
		// specific error on Windows; the done wait below is the real proof.
		_ = r.cmd.Process.Kill()
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case <-r.done:
		return nil
	case <-timer.C:
		return errors.New("DSH worker did not exit after interruption")
	}
}
