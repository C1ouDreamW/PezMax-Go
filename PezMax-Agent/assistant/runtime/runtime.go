// Package runtime supervises private DSH workers for the standalone assistant
// service. It owns no HTTP server and never starts the production assistant
// database schema; persistence is injected through WorkerStore.
package runtime

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant"
	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistantdsh"
)

const (
	// DSHProfile is the only reviewed DSH surface for assistant workers.
	DSHProfile = "sdk-minimal"
	// ModelProvider and ModelAPIKeyEnv keep the BYOK route on a stable provider
	// id and environment reference; key values are never written to argv or logs.
	ModelProvider  = "pezmax-byok"
	ModelAPIKeyEnv = "PEZMAX_MODEL_API_KEY"
	// CatalogTokenEnv is the fixed env reference consumed by the study bundle.
	CatalogTokenEnv = "PEZMAX_CATALOG_TOKEN"

	maxConcurrentWorkers = 4
	turnTimeout          = 3 * time.Minute
)

// Config is the complete deployment input for one standalone runtime. All
// paths must be absolute; the service chooses the fixed catalog endpoint.
type Config struct {
	NodePath   string
	CLIPath    string
	BundleDir  string
	StorageDir string
	CatalogURL string
}

func (c Config) validate() error {
	paths := []struct {
		name  string
		value string
	}{
		{"node", c.NodePath},
		{"cli", c.CLIPath},
		{"bundle", c.BundleDir},
		{"storage", c.StorageDir},
	}
	for _, entry := range paths {
		if entry.value == "" || !filepath.IsAbs(entry.value) {
			return fmt.Errorf("assistant %s path must be absolute", entry.name)
		}
	}
	catalog := strings.TrimSpace(c.CatalogURL)
	if catalog == "" || strings.ContainsAny(catalog, "\x00\r\n") {
		return errors.New("assistant catalog URL is required")
	}
	parsed, err := url.Parse(catalog)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" ||
		parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return errors.New("assistant catalog URL is invalid")
	}
	return nil
}

// WorkerStore matches the assistant store's package-level worker injection
// signatures, so the service can inject *assistant.Store without adding HTTP
// methods to persistence. All types are the shared PezMax-Agent contract types.
type WorkerStore interface {
	GetProfile(int64) (assistant.Profile, error)
	ModelForWorker(int64) (assistant.WorkerModel, error)
	DSHSessionForWorker(int64, string) (string, error)
	Publish(int64, string, string, int64, assistant.EventInput) (assistant.PublicEvent, bool, error)
	FinishTurn(int64, string, string, int64, string) (assistant.PublicEvent, error)
}

type worker interface {
	Prompt(context.Context, string, string) error
	Interrupt() error
	SetNotificationHandler(func([]byte) error)
}

type runningKey struct {
	ownerID        int64
	conversationID string
}

type execution struct {
	key        runningKey
	ctx        context.Context
	cancel     context.CancelFunc
	generation int64
	done       chan struct{}
}

type supervisor struct {
	store     WorkerStore
	config    Config
	mu        sync.Mutex
	running   map[runningKey]*execution
	closed    bool
	semaphore chan struct{}
	launch    func(context.Context, int64, string, assistant.Profile, assistant.WorkerModel, string, string) (worker, error)
}

// New validates the deployment configuration and returns the assistant.Runner
// plus an idempotent close function that cancels and waits for active workers.
func New(store WorkerStore, cfg Config) (assistant.Runner, func(), error) {
	if store == nil {
		return nil, nil, errors.New("assistant runtime requires a worker store")
	}
	if err := cfg.validate(); err != nil {
		return nil, nil, err
	}
	cfg.CatalogURL = strings.TrimSpace(cfg.CatalogURL)
	s := &supervisor{
		store:     store,
		config:    cfg,
		running:   make(map[runningKey]*execution),
		semaphore: make(chan struct{}, maxConcurrentWorkers),
	}
	s.launch = s.startWorker
	return s, s.close, nil
}

var _ assistant.Runner = (*supervisor)(nil)

func (s *supervisor) Ready() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closed
}

// Start deliberately uses a bounded background lifetime, not the browser's
// request context. Closing a page must not become a second cancellation channel.
func (s *supervisor) Start(ownerID int64, conversationID string, accepted assistant.TurnAccepted, text, platformToken string) error {
	key := runningKey{ownerID: ownerID, conversationID: conversationID}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("assistant runtime is not configured")
	}
	if len(s.running) >= cap(s.semaphore) {
		s.mu.Unlock()
		return assistant.ErrBusy
	}
	if _, exists := s.running[key]; exists {
		s.mu.Unlock()
		return assistant.ErrBusy
	}
	ctx, cancel := context.WithTimeout(context.Background(), turnTimeout)
	execution := &execution{key: key, ctx: ctx, cancel: cancel, generation: accepted.Generation, done: make(chan struct{})}
	s.running[key] = execution
	s.mu.Unlock()
	go s.execute(execution, accepted, text, platformToken)
	return nil
}

// Stop is generation-aware and owner-scoped: a replayed stop for an older
// generation or another owner must never cancel the current worker.
func (s *supervisor) Stop(ownerID int64, conversationID string, generation int64) error {
	key := runningKey{ownerID: ownerID, conversationID: conversationID}
	s.mu.Lock()
	execution := s.running[key]
	s.mu.Unlock()
	if execution == nil || execution.generation != generation {
		return nil
	}
	execution.cancel()
	return nil
}

func (s *supervisor) close() {
	s.mu.Lock()
	s.closed = true
	work := make([]*execution, 0, len(s.running))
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

func (s *supervisor) execute(execution *execution, accepted assistant.TurnAccepted, text, platformToken string) {
	defer close(execution.done)
	defer func() {
		s.mu.Lock()
		delete(s.running, execution.key)
		s.mu.Unlock()
	}()
	outcome := assistant.TurnStateFailed
	defer func() {
		_, _ = s.store.FinishTurn(execution.key.ownerID, execution.key.conversationID, accepted.RequestID, accepted.Generation, outcome)
	}()
	if execution.ctx.Err() != nil {
		log.Printf("assistant worker failed at stage=launch_context")
		return
	}
	model, err := s.store.ModelForWorker(execution.key.ownerID)
	if err != nil {
		log.Printf("assistant worker failed at stage=model_for_worker; details redacted")
		return
	}
	profile, err := s.store.GetProfile(execution.key.ownerID)
	if err != nil {
		log.Printf("assistant worker failed at stage=profile; details redacted")
		return
	}
	dshSession, err := s.store.DSHSessionForWorker(execution.key.ownerID, execution.key.conversationID)
	if err != nil {
		log.Printf("assistant worker failed at stage=session_lookup; details redacted")
		return
	}
	runtimeWorker, err := s.launch(execution.ctx, execution.key.ownerID, execution.key.conversationID, profile, model, platformToken, dshSession)
	if err != nil {
		log.Printf("assistant worker failed at stage=sdk.initialize; details redacted")
		return
	}
	defer runtimeWorker.Interrupt()
	projector := assistantdsh.NewProjector(model.APIKey, platformToken)
	runtimeWorker.SetNotificationHandler(func(raw []byte) error {
		event, ok, err := projector.Project(raw, dshSession)
		if err != nil || !ok || event.Kind == assistant.EventKindTurn {
			return err
		}
		payload, err := publicEventPayload(event)
		if err != nil {
			return err
		}
		_, _, err = s.store.Publish(
			execution.key.ownerID,
			execution.key.conversationID,
			accepted.RequestID,
			accepted.Generation,
			assistant.EventInput{SourceEventID: event.SourceEventID, Kind: event.Kind, Payload: payload},
		)
		return err
	})
	if err := runtimeWorker.Prompt(execution.ctx, dshSession, text); err != nil {
		log.Printf("assistant worker failed at stage=sdk.prompt; details redacted")
	} else {
		outcome = assistant.TurnStateCompleted
	}
}

// publicEventPayload emits only the exact whitelist keys accepted by the shared
// store. Earlier all-fields maps were rejected as invalid public events.
func publicEventPayload(event assistantdsh.PublicEvent) (map[string]any, error) {
	switch event.Kind {
	case assistant.EventKindMessage:
		return map[string]any{"role": event.Role, "text": event.Text}, nil
	case assistant.EventKindProgress:
		return map[string]any{"code": event.Code, "label": event.Label, "state": event.State}, nil
	default:
		return nil, fmt.Errorf("unsupported public event kind")
	}
}
