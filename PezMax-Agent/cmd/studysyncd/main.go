package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant"
	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant/identity"
	"github.com/PezMax/PezMax-Go/PezMax-Agent/studysync"
)

var (
	errStartupResolver = errors.New("studysyncd: platform resolver configuration failed")
	errStartupServer   = errors.New("studysyncd: study sync server setup failed")
	errStartupListen   = errors.New("studysyncd: HTTP listener failed")
	errStartupServe    = errors.New("studysyncd: HTTP server stopped unexpectedly")
)

// dependencies is the testable startup seam; production always constructs
// identity.PlatformResolver against the fixed /datum/user/getInfo endpoint.
type dependencies struct {
	lookup      func(string) string
	listen      func(network, addr string) (net.Listener, error)
	newResolver func(identity.PlatformConfig) (assistant.IdentityResolver, error)
}

func defaultDependencies() dependencies {
	return dependencies{
		lookup: os.Getenv,
		listen: net.Listen,
		newResolver: func(cfg identity.PlatformConfig) (assistant.IdentityResolver, error) {
			return identity.NewPlatformResolver(cfg)
		},
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		// Engine errors are fixed sentinels/config messages without URLs,
		// paths, tokens or upstream responses.
		log.Printf("studysyncd failed: %v", err)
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
	opts := studysync.Options{Enabled: false, DLCDir: cfg.DLCDir}
	if cfg.Enabled {
		resolver, err := deps.newResolver(identity.PlatformConfig{
			RootURL:           cfg.PlatformRoot,
			AllowInsecureHTTP: cfg.PlatformAllowInsecure,
		})
		if err != nil {
			return errStartupResolver
		}
		opts = studysync.Options{
			Enabled:  true,
			DataDir:  cfg.DataDir,
			DLCDir:   cfg.DLCDir,
			Resolver: resolver,
		}
	}
	server, err := studysync.NewServer(opts)
	if err != nil {
		return errStartupServer
	}
	listener, err := deps.listen("tcp", cfg.ListenAddr)
	if err != nil {
		return errStartupListen
	}
	return serveHTTP(ctx, listener, server)
}

func serveHTTP(ctx context.Context, listener net.Listener, handler http.Handler) error {
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		errCh <- server.Serve(listener)
	}()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			_ = server.Close()
		}
		serveErr := <-errCh
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			return errStartupServe
		}
		return nil
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return errStartupServe
		}
		return nil
	}
}
