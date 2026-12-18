package kadmin

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/GoAdminGroup/go-admin/internal/kadmin/assistant"
	"github.com/GoAdminGroup/go-admin/internal/kadmin/assistantdsh"
)

type assistantExecution struct {
	ctx        context.Context
	cancel     context.CancelFunc
	generation int64
	done       chan struct{}
}

type assistantSupervisor struct {
	store      assistantWorkerStore
	deployment assistantDeployment
	mu         sync.Mutex
	running    map[string]*assistantExecution
	closed     bool
	semaphore  chan struct{}
	launch     func(context.Context, int64, string, assistant.Profile, assistant.WorkerModel, string, string) (assistantWorker, error)
}

type assistantWorker interface {
	Prompt(context.Context, string, string) error
	Interrupt() error
	SetNotificationHandler(func([]byte) error)
}

type assistantWorkerStore interface {
	GetProfile(int64) (assistant.Profile, error)
	ModelForWorker(int64) (assistant.WorkerModel, error)
	DSHSessionForWorker(int64, string) (string, error)
	Publish(int64, string, string, int64, assistant.EventInput) (assistant.PublicEvent, bool, error)
	FinishTurn(int64, string, string, int64, string) (assistant.PublicEvent, error)
}

func newAssistantRuntime(store *assistant.Store) (assistantRunner, func()) {
	if !assistantEnabled() {
		return nil, nil
	}
	deployment, err := loadAssistantDeployment()
	supervisor := &assistantSupervisor{store: store, deployment: deployment, running: make(map[string]*assistantExecution), semaphore: make(chan struct{}, 4)}
	supervisor.closed = err != nil
	supervisor.launch = func(ctx context.Context, ownerID int64, conversationID string, profile assistant.Profile, model assistant.WorkerModel, token, session string) (assistantWorker, error) {
		return supervisor.startWorker(ctx, ownerID, conversationID, profile, model, token, session)
	}
	return supervisor, supervisor.close
}

func (s *assistantSupervisor) Ready() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closed
}

// Start deliberately uses a bounded background lifetime, not the browser's
// request context. Closing a page must not become a second cancellation channel.
func (s *assistantSupervisor) Start(ownerID int64, conversationID string, accepted assistant.TurnAccepted, text, platformToken string) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("assistant runtime is not configured")
	}
	if len(s.running) >= cap(s.semaphore) {
		s.mu.Unlock()
		return assistant.ErrBusy
	}
	if _, exists := s.running[conversationID]; exists {
		s.mu.Unlock()
		return assistant.ErrBusy
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	execution := &assistantExecution{ctx: ctx, cancel: cancel, generation: accepted.Generation, done: make(chan struct{})}
	s.running[conversationID] = execution
	s.mu.Unlock()
	go s.execute(execution, ownerID, conversationID, accepted, text, platformToken)
	return nil
}

func (s *assistantSupervisor) Stop(_ int64, conversationID string, generation int64) error {
	s.mu.Lock()
	execution := s.running[conversationID]
	s.mu.Unlock()
	if execution == nil || execution.generation != generation {
		return nil
	}
	execution.cancel()
	return nil
}

func (s *assistantSupervisor) close() {
	s.mu.Lock()
	s.closed = true
	work := make([]*assistantExecution, 0, len(s.running))
	for _, execution := range s.running {
		work = append(work, execution)
	}
	s.mu.Unlock()
	for _, execution := range work {
		execution.cancel()
	}
	for _, execution := range work {
		<-execution.done
	}
}

func (s *assistantSupervisor) execute(execution *assistantExecution, ownerID int64, conversationID string, accepted assistant.TurnAccepted, text, platformToken string) {
	defer close(execution.done)
	defer func() {
		s.mu.Lock()
		delete(s.running, conversationID)
		s.mu.Unlock()
	}()
	outcome := assistant.TurnStateFailed
	defer func() {
		_, _ = s.store.FinishTurn(ownerID, conversationID, accepted.RequestID, accepted.Generation, outcome)
	}()
	if execution.ctx.Err() != nil {
		return
	}
	model, err := s.store.ModelForWorker(ownerID)
	if err != nil {
		return
	}
	profile, err := s.store.GetProfile(ownerID)
	if err != nil {
		return
	}
	dshSession, err := s.store.DSHSessionForWorker(ownerID, conversationID)
	if err != nil {
		return
	}
	runtime, err := s.launch(execution.ctx, ownerID, conversationID, profile, model, platformToken, dshSession)
	if err != nil {
		return
	}
	defer runtime.Interrupt()
	projector := assistantdsh.NewProjector(model.APIKey, platformToken)
	runtime.SetNotificationHandler(func(raw []byte) error {
		event, ok, err := projector.Project(raw, dshSession)
		if err != nil || !ok || event.Kind == "turn" {
			return err
		}
		payload := map[string]any{"role": event.Role, "text": event.Text, "code": event.Code, "label": event.Label, "state": event.State}
		_, _, err = s.store.Publish(ownerID, conversationID, accepted.RequestID, accepted.Generation, assistant.EventInput{SourceEventID: event.SourceEventID, Kind: event.Kind, Payload: payload})
		return err
	})
	if err := runtime.Prompt(execution.ctx, dshSession, text); err == nil {
		outcome = assistant.TurnStateCompleted
	}
}
