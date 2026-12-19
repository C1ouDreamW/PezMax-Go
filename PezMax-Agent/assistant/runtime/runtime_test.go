package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant"
)

type supervisorFixtureStore struct {
	mu       sync.Mutex
	events   []assistant.EventInput
	finished []string
	wait     chan struct{}
	signal   sync.Once
}

func (f *supervisorFixtureStore) GetProfile(int64) (assistant.Profile, error) {
	return assistant.Profile{Subjects: []string{"计算机视觉"}}, nil
}

func (f *supervisorFixtureStore) ModelForWorker(int64) (assistant.WorkerModel, error) {
	return assistant.WorkerModel{APIKey: "fake-model-secret", Model: "fixture-model", BaseURL: "https://fixture.invalid/v1"}, nil
}

func (f *supervisorFixtureStore) DSHSessionForWorker(_ int64, conversationID string) (string, error) {
	return "fixture-session-" + conversationID, nil
}

func (f *supervisorFixtureStore) Publish(_ int64, _, _ string, generation int64, event assistant.EventInput) (assistant.PublicEvent, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if generation <= 0 {
		return assistant.PublicEvent{}, false, assistant.ErrStale
	}
	f.events = append(f.events, event)
	return assistant.PublicEvent{Seq: int64(len(f.events)), Payload: event.Payload}, true, nil
}

func (f *supervisorFixtureStore) FinishTurn(_ int64, _, _ string, _ int64, state string) (assistant.PublicEvent, error) {
	f.mu.Lock()
	f.finished = append(f.finished, state)
	f.mu.Unlock()
	if f.wait != nil {
		f.signal.Do(func() { close(f.wait) })
	}
	return assistant.PublicEvent{}, nil
}

type supervisorFixtureWorker struct {
	notified  func([]byte) error
	started   chan struct{}
	release   chan struct{}
	mu        sync.Mutex
	prompts   int
	cancelled int
}

func (w *supervisorFixtureWorker) SetNotificationHandler(handler func([]byte) error) {
	w.notified = handler
}

func (w *supervisorFixtureWorker) Prompt(ctx context.Context, sessionID, _ string) error {
	w.mu.Lock()
	w.prompts++
	w.mu.Unlock()
	if w.started != nil {
		close(w.started)
	}
	notify := func(kind string, seq int64, data any) {
		raw, _ := json.Marshal(map[string]any{
			"method": "session.event",
			"params": map[string]any{
				"sessionId": sessionID,
				"event":     map[string]any{"type": kind, "seq": seq, "data": data},
			},
		})
		_ = w.notified(raw)
	}
	notify("tool/call", 1, map[string]any{"callId": "c1", "name": "search_resources", "arguments": "private-tool-arguments"})
	notify("assistant/message", 2, map[string]any{"message": map[string]any{
		"content": []map[string]string{{"type": "text", "text": "回答 fake-model-secret"}},
	}})
	select {
	case <-w.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w *supervisorFixtureWorker) Interrupt() error {
	w.mu.Lock()
	w.cancelled++
	w.mu.Unlock()
	return nil
}

func fixtureSupervisor(store WorkerStore) *supervisor {
	return &supervisor{store: store, running: map[runningKey]*execution{}, semaphore: make(chan struct{}, maxConcurrentWorkers)}
}

func TestSupervisorProjectsWhitelistedEventsBeforeFinishing(t *testing.T) {
	store := &supervisorFixtureStore{wait: make(chan struct{})}
	supervisor := fixtureSupervisor(store)
	fakeWorker := &supervisorFixtureWorker{started: make(chan struct{}), release: make(chan struct{})}
	supervisor.launch = func(context.Context, int64, string, assistant.Profile, assistant.WorkerModel, string, string) (worker, error) {
		return fakeWorker, nil
	}
	accepted := assistant.TurnAccepted{RequestID: "request1", Generation: 1, Version: 2}
	if err := supervisor.Start(7, "c1", accepted, "查真实课程", "fake-catalog-token"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-fakeWorker.started:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not start")
	}
	if err := supervisor.Start(7, "c1", accepted, "duplicate request", "fake-catalog-token"); err != assistant.ErrBusy {
		t.Fatalf("duplicate writer error = %v", err)
	}
	close(fakeWorker.release)
	select {
	case <-store.wait:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not finish")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.events) != 2 {
		t.Fatalf("projected events = %#v", store.events)
	}
	progress, message := store.events[0], store.events[1]
	if progress.Kind != assistant.EventKindProgress || len(progress.Payload) != 3 ||
		progress.Payload["code"] != "searching" || progress.Payload["state"] != "running" {
		t.Fatalf("progress payload must match the strict whitelist: %#v", progress)
	}
	if message.Kind != assistant.EventKindMessage || len(message.Payload) != 2 ||
		message.Payload["role"] != "assistant" || message.Payload["text"] == "回答 fake-model-secret" ||
		!strings.Contains(fmt.Sprint(message.Payload["text"]), "[已隐藏密钥]") {
		t.Fatalf("message payload must be redacted and whitelisted: %#v", message)
	}
	encoded, _ := json.Marshal(store.events)
	for _, forbidden := range []string{"fake-model-secret", "private-tool-arguments", "arguments"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Errorf("published events leaked %q", forbidden)
		}
	}
	if len(store.finished) != 1 || store.finished[0] != assistant.TurnStateCompleted || fakeWorker.prompts != 1 {
		t.Fatalf("outcomes = %#v prompts = %d", store.finished, fakeWorker.prompts)
	}
}

func TestSupervisorStopCancelsOnlyMatchingOwnerAndGeneration(t *testing.T) {
	store := &supervisorFixtureStore{wait: make(chan struct{})}
	supervisor := fixtureSupervisor(store)
	fakeWorker := &supervisorFixtureWorker{started: make(chan struct{}), release: make(chan struct{})}
	supervisor.launch = func(context.Context, int64, string, assistant.Profile, assistant.WorkerModel, string, string) (worker, error) {
		return fakeWorker, nil
	}
	if err := supervisor.Start(7, "c1", assistant.TurnAccepted{RequestID: "request1", Generation: 2}, "text", "catalog-token"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-fakeWorker.started:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not start")
	}
	// Wrong owner and older generation are both no-ops for the current worker.
	for _, stop := range []struct {
		owner int64
		gen   int64
	}{{8, 2}, {7, 1}} {
		if err := supervisor.Stop(stop.owner, "c1", stop.gen); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-store.wait:
		t.Fatal("non-matching stop cancelled current worker")
	default:
	}
	fakeWorker.mu.Lock()
	cancelled := fakeWorker.cancelled
	fakeWorker.mu.Unlock()
	if cancelled != 0 {
		t.Fatal("non-matching stop interrupted current worker")
	}
	if err := supervisor.Stop(7, "c1", 2); err != nil {
		t.Fatal(err)
	}
	select {
	case <-store.wait:
	case <-time.After(2 * time.Second):
		t.Fatal("matching stop did not finish worker")
	}
	fakeWorker.mu.Lock()
	defer fakeWorker.mu.Unlock()
	if fakeWorker.cancelled < 1 {
		t.Fatal("matching stop must interrupt the worker")
	}
	if len(store.finished) != 1 || store.finished[0] != assistant.TurnStateFailed {
		t.Fatalf("stopped outcome = %#v", store.finished)
	}
}

func TestSupervisorCloseCancelsAndLimitsConcurrentWorkers(t *testing.T) {
	store := &supervisorFixtureStore{wait: make(chan struct{})}
	supervisor := fixtureSupervisor(store)
	workers := make(map[string]*supervisorFixtureWorker)
	for i := range maxConcurrentWorkers {
		id := fmt.Sprintf("c%d", i)
		workers[id] = &supervisorFixtureWorker{started: make(chan struct{}), release: make(chan struct{})}
	}
	supervisor.launch = func(_ context.Context, _ int64, conversationID string, _ assistant.Profile, _ assistant.WorkerModel, _ string, _ string) (worker, error) {
		return workers[conversationID], nil
	}
	for i := range maxConcurrentWorkers {
		id := fmt.Sprintf("c%d", i)
		if err := supervisor.Start(7, id, assistant.TurnAccepted{RequestID: "r-" + id, Generation: 1}, "text", "token"); err != nil {
			t.Fatal(err)
		}
		select {
		case <-workers[id].started:
		case <-time.After(2 * time.Second):
			t.Fatalf("worker %s did not start", id)
		}
	}
	if err := supervisor.Start(7, "overflow", assistant.TurnAccepted{RequestID: "r-overflow", Generation: 1}, "text", "token"); err != assistant.ErrBusy {
		t.Fatalf("overflow error = %v, want ErrBusy", err)
	}
	if err := supervisor.Start(7, "c0", assistant.TurnAccepted{RequestID: "r-duplicate", Generation: 1}, "text", "token"); err != assistant.ErrBusy {
		t.Fatalf("duplicate error = %v, want ErrBusy", err)
	}
	supervisor.close()
	supervisor.close()
	if supervisor.Ready() {
		t.Fatal("closed supervisor must not be ready")
	}
	if err := supervisor.Start(7, "after-close", assistant.TurnAccepted{RequestID: "r-after", Generation: 1}, "text", "token"); err == nil {
		t.Fatal("closed supervisor must reject new work")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.finished) != maxConcurrentWorkers {
		t.Fatalf("closed supervisor finished %d workers, want %d", len(store.finished), maxConcurrentWorkers)
	}
	for id, worker := range workers {
		worker.mu.Lock()
		cancelled := worker.cancelled
		worker.mu.Unlock()
		if cancelled < 1 {
			t.Errorf("worker %s was not interrupted on close", id)
		}
	}
}

func TestNewValidatesConfigAndExposesLifecycle(t *testing.T) {
	root := t.TempDir()
	cfg := Config{
		NodePath:   filepath.Join(root, "node"),
		CLIPath:    filepath.Join(root, "cli", "bin.js"),
		BundleDir:  filepath.Join(root, "bundle"),
		StorageDir: filepath.Join(root, "storage"),
		CatalogURL: "http://127.0.0.1:9033",
	}
	store := &supervisorFixtureStore{}
	runner, closeFn, err := New(store, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if runner == nil || closeFn == nil || !runner.Ready() {
		t.Fatal("valid config must create a ready runner and close function")
	}
	if _, ok := runner.(*supervisor); !ok {
		t.Fatalf("unexpected runner type %T", runner)
	}
	closeFn()
	closeFn()
	if runner.Ready() {
		t.Fatal("runner must not be ready after close")
	}

	bad := []Config{
		{NodePath: "node", CLIPath: cfg.CLIPath, BundleDir: cfg.BundleDir, StorageDir: cfg.StorageDir, CatalogURL: cfg.CatalogURL},
		{NodePath: cfg.NodePath, CLIPath: "cli", BundleDir: cfg.BundleDir, StorageDir: cfg.StorageDir, CatalogURL: cfg.CatalogURL},
		{NodePath: cfg.NodePath, CLIPath: cfg.CLIPath, BundleDir: "bundle", StorageDir: cfg.StorageDir, CatalogURL: cfg.CatalogURL},
		{NodePath: cfg.NodePath, CLIPath: cfg.CLIPath, BundleDir: cfg.BundleDir, StorageDir: "storage", CatalogURL: cfg.CatalogURL},
		{NodePath: cfg.NodePath, CLIPath: cfg.CLIPath, BundleDir: cfg.BundleDir, StorageDir: cfg.StorageDir, CatalogURL: ""},
		{NodePath: cfg.NodePath, CLIPath: cfg.CLIPath, BundleDir: cfg.BundleDir, StorageDir: cfg.StorageDir, CatalogURL: "ftp://127.0.0.1/catalog"},
		{NodePath: cfg.NodePath, CLIPath: cfg.CLIPath, BundleDir: cfg.BundleDir, StorageDir: cfg.StorageDir, CatalogURL: "http://user:pass@127.0.0.1/catalog"},
		{NodePath: cfg.NodePath, CLIPath: cfg.CLIPath, BundleDir: cfg.BundleDir, StorageDir: cfg.StorageDir, CatalogURL: "http://127.0.0.1/catalog?x=1"},
	}
	for i, candidate := range bad {
		runner, closeFn, err := New(store, candidate)
		if err == nil || runner != nil || closeFn != nil {
			t.Errorf("invalid config %d must fail closed: runnerSet=%v closeSet=%v err=%v", i, runner != nil, closeFn != nil, err)
		}
	}
	if runner, closeFn, err := New(nil, cfg); err == nil || runner != nil || closeFn != nil {
		t.Fatal("nil store must fail closed")
	}
}

func TestPublicEventPayloadUsesStrictStoreWhitelist(t *testing.T) {
	message, err := publicEventPayload(assistantdshPublicEventMessage())
	if err != nil || len(message) != 2 || message["role"] != "assistant" || message["text"] != "ok" {
		t.Fatalf("message payload = %#v err=%v", message, err)
	}
	progress, err := publicEventPayload(assistantdshPublicEventProgress())
	if err != nil || len(progress) != 3 || progress["code"] != "searching" || progress["state"] != "running" {
		t.Fatalf("progress payload = %#v err=%v", progress, err)
	}
	if _, err := publicEventPayload(assistantdshPublicEventOther()); err == nil {
		t.Fatal("unknown public event kind must be rejected")
	}
}
