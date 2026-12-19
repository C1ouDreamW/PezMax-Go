package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant"
	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant/identity"
	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant/runtime"
	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant/service"
	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant/transport"
)

var (
	errStartupDatabase = errors.New("assistantd: private database is unavailable")
	errStartupSchema   = errors.New("assistantd: private schema setup failed")
	errStartupPlatform = errors.New("assistantd: platform resolver configuration failed")
	errStartupRuntime  = errors.New("assistantd: assistant runtime is unavailable")
	errStartupService  = errors.New("assistantd: assistant service setup failed")
	errStartupListen   = errors.New("assistantd: HTTP listener failed")
	errStartupServe    = errors.New("assistantd: HTTP server stopped unexpectedly")
)

// dependencies is the testable startup seam: database connector, listener,
// resolver, runtime and readiness probe can be replaced without real sockets,
// production platform calls, or model processes.
type dependencies struct {
	lookup       func(string) string
	setenv       func(string, string) error
	newConnector func(transport.PostgresConfig) (transport.Connector, error)
	listen       func(string, string) (net.Listener, error)
	newRunner    func(runtime.WorkerStore, runtime.Config) (assistant.Runner, func(), error)
	newResolver  func(identity.PlatformConfig) (assistant.IdentityResolver, error)
	newProbe     func(runtime.ProbeConfig) runtime.Checker
}

func defaultDependencies() dependencies {
	return dependencies{
		lookup: os.Getenv,
		setenv: os.Setenv,
		newConnector: func(cfg transport.PostgresConfig) (transport.Connector, error) {
			return transport.NewPostgresConnector(cfg)
		},
		listen:    net.Listen,
		newRunner: runtime.New,
		newResolver: func(cfg identity.PlatformConfig) (assistant.IdentityResolver, error) {
			return identity.NewPlatformResolver(cfg)
		},
		newProbe: func(cfg runtime.ProbeConfig) runtime.Checker {
			return runtime.NewProbe(cfg)
		},
	}
}

// assistantOwnerStore adapts assistant.Store's existing
// EnsureOwner(ctx, Identity) to identity.OwnerStore's string-pair seam while
// preserving the shared store implementation as the single owner allocator.
type assistantOwnerStore struct {
	store *assistant.Store
}

func (a assistantOwnerStore) EnsureOwner(ctx context.Context, issuer, subject string) (int64, error) {
	return a.store.EnsureOwner(ctx, assistant.Identity{Issuer: issuer, Subject: subject})
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		// All startup errors are sanitized sentinels or config messages that
		// exclude secret values, DSNs, tokens and upstream diagnostics.
		log.Printf("assistantd failed: %v", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	return runWithDependencies(ctx, defaultDependencies())
}

func runWithDependencies(ctx context.Context, deps dependencies) error {
	if ctx == nil {
		ctx = context.Background()
	}
	cfg, err := LoadConfig(deps.lookup)
	if err != nil {
		return err
	}
	if !cfg.Enabled {
		// OFF mode opens no DB, worker, resolver or model resources. It still
		// serves /healthz (alive) and /readyz (disabled -> 503 report).
		svc, err := service.New(service.Options{Enabled: false})
		if err != nil {
			return errStartupService
		}
		listener, err := deps.listen("tcp", cfg.ListenAddr)
		if err != nil {
			return errStartupListen
		}
		return serveHTTP(ctx, listener, svc.Handler())
	}

	if err := applyMasterKeyBridge(deps.lookup, deps.setenv); err != nil {
		return err
	}
	connector, err := deps.newConnector(cfg.DB)
	if err != nil {
		return errStartupDatabase
	}
	database, err := connector.Connect(ctx)
	if err != nil {
		return errStartupDatabase
	}
	defer func() {
		_ = database.Close()
	}()
	if err := assistant.EnsureSchema(database); err != nil {
		return errStartupSchema
	}
	store, err := assistant.NewStore(database)
	if err != nil {
		return errStartupService
	}
	mapper, err := identity.NewOwnerMapper(assistantOwnerStore{store: store})
	if err != nil {
		return errStartupService
	}
	resolver, err := deps.newResolver(identity.PlatformConfig{
		RootURL: cfg.PlatformRoot, AllowInsecureHTTP: cfg.PlatformAllowInsecureHTTP,
	})
	if err != nil {
		return errStartupPlatform
	}
	runner, closeRunner, err := deps.newRunner(store, runtime.Config{
		NodePath:   cfg.NodePath,
		CLIPath:    filepath.Join(cfg.DSHPackage, "lib", "bin.js"),
		BundleDir:  cfg.BundleDir,
		StorageDir: cfg.DSHHome,
		CatalogURL: cfg.PlatformRoot,
	})
	if err != nil {
		return errStartupRuntime
	}
	if closeRunner != nil {
		// Registered after the database close defer so worker shutdown always
		// precedes closing the store's SQL connection (LIFO).
		defer closeRunner()
	}
	probe := deps.newProbe(runtime.ProbeConfig{
		Enabled: true, Database: database,
		DSHHome: cfg.DSHHome, BundleDir: cfg.BundleDir,
		DSHPackage: cfg.DSHPackage, NodePath: cfg.NodePath,
	})
	svc, err := service.New(service.Options{
		Backend: store, Subjects: store, Runner: runner,
		Resolver: resolver, OwnerMapper: mapper, Enabled: true, Probe: probe,
	})
	if err != nil {
		return errStartupService
	}
	listener, err := deps.listen("tcp", cfg.ListenAddr)
	if err != nil {
		return errStartupListen
	}
	return serveHTTP(ctx, listener, svc.Handler())
}

func serveHTTP(ctx context.Context, listener net.Listener, handler http.Handler) error {
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- server.Serve(listener)
	}()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		shutdownErr := server.Shutdown(shutdownCtx)
		cancel()
		if shutdownErr != nil {
			_ = server.Close()
		}
		err := <-serveErr
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return errStartupServe
		}
		return nil
	case err := <-serveErr:
		if err == nil || errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		_ = server.Close()
		return errStartupServe
	}
}
