package kadmin

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/GoAdminGroup/go-admin/internal/kadmin/assistant"
)

type supervisorFixtureStore struct {
	assistantWorkerStore
	mu       sync.Mutex
	events   []assistant.EventInput
	finished []string
	wait     chan struct{}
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
	if generation != 1 {
		return assistant.PublicEvent{}, false, assistant.ErrStale
	}
	f.events = append(f.events, event)
	return assistant.PublicEvent{Seq: int64(len(f.events)), Payload: event.Payload}, true, nil
}
func (f *supervisorFixtureStore) FinishTurn(_ int64, _, _ string, _ int64, state string) (assistant.PublicEvent, error) {
	f.mu.Lock()
	f.finished = append(f.finished, state)
	f.mu.Unlock()
	select {
	case <-f.wait:
	default:
		close(f.wait)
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
func (w *supervisorFixtureWorker) Prompt(ctx context.Context, _ string, _ string) error {
	w.mu.Lock()
	w.prompts++
	w.mu.Unlock()
	close(w.started)
	_ = w.notified([]byte(`{"method":"session.event","params":{"sessionId":"fixture-session-c1","event":{"seq":1,"type":"tool/call","data":{"callId":"c1","name":"search_resources","arguments":"private-tool-arguments"}}}}`))
	_ = w.notified([]byte(`{"method":"session.event","params":{"sessionId":"fixture-session-c1","event":{"seq":2,"type":"assistant/message","data":{"message":{"content":[{"type":"text","text":"回答 fake-model-secret"}]}}}}}`))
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

func fixtureSupervisor(store assistantWorkerStore) *assistantSupervisor {
	return &assistantSupervisor{store: store, running: map[string]*assistantExecution{}, semaphore: make(chan struct{}, 4)}
}

func TestSupervisorProjectsToolsAndMessageBeforeFinishing(t *testing.T) {
	store := &supervisorFixtureStore{wait: make(chan struct{})}
	supervisor := fixtureSupervisor(store)
	worker := &supervisorFixtureWorker{started: make(chan struct{}), release: make(chan struct{})}
	supervisor.launch = func(context.Context, int64, string, assistant.Profile, assistant.WorkerModel, string, string) (assistantWorker, error) {
		return worker, nil
	}
	accepted := assistant.TurnAccepted{RequestID: "request1", Generation: 1, Version: 2}
	if err := supervisor.Start(7, "c1", accepted, "查真实课程", "fake-catalog-token"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-worker.started:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not start")
	}
	if err := supervisor.Start(7, "c1", accepted, "duplicate request", "fake-catalog-token"); err != assistant.ErrBusy {
		t.Fatalf("duplicate writer error = %v", err)
	}
	close(worker.release)
	select {
	case <-store.wait:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not finish")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.events) != 2 || store.events[0].Kind != assistant.EventKindProgress || store.events[1].Kind != assistant.EventKindMessage || store.events[1].Payload["text"] == "回答 fake-model-secret" {
		t.Fatalf("projected events = %#v", store.events)
	}
	if len(store.finished) != 1 || store.finished[0] != assistant.TurnStateCompleted || worker.prompts != 1 {
		t.Fatalf("outcomes = %#v prompts = %d", store.finished, worker.prompts)
	}
}

func TestSupervisorLateGenerationCannotStopCurrentWorker(t *testing.T) {
	store := &supervisorFixtureStore{wait: make(chan struct{})}
	supervisor := fixtureSupervisor(store)
	worker := &supervisorFixtureWorker{started: make(chan struct{}), release: make(chan struct{})}
	supervisor.launch = func(context.Context, int64, string, assistant.Profile, assistant.WorkerModel, string, string) (assistantWorker, error) {
		return worker, nil
	}
	if err := supervisor.Start(7, "c1", assistant.TurnAccepted{RequestID: "request1", Generation: 2}, "text", "catalog-token"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-worker.started:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not start")
	}
	if err := supervisor.Stop(8, "c1", 1); err != nil {
		t.Fatal(err)
	}
	select {
	case <-store.wait:
		t.Fatal("late stop cancelled current generation")
	default:
	}
	supervisor.close()
	supervisor.close()
	<-store.wait
}
