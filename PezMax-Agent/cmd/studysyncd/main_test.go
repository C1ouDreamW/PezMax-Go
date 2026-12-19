package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant"
	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant/identity"
)

type fakeIdentityResolver struct {
	lastToken string
}

func (f *fakeIdentityResolver) Resolve(ctx context.Context, token string) (assistant.Identity, error) {
	f.lastToken = token
	if token == "secret-rejected-token" {
		return assistant.Identity{}, errors.New("upstream secret body " + token)
	}
	return assistant.Identity{Issuer: "https://platform.example", Subject: "101"}, nil
}

func httpGet(t *testing.T, url, bearer string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, data
}

func TestRunDisabledServesHealthAndNotReady(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	resolverCalled := false
	deps := dependencies{
		lookup: lookupFrom(map[string]string{enabledEnv: "false"}),
		listen: func(network, addr string) (net.Listener, error) {
			return listener, nil
		},
		newResolver: func(identity.PlatformConfig) (assistant.IdentityResolver, error) {
			resolverCalled = true
			return &fakeIdentityResolver{}, nil
		},
	}
	done := make(chan error, 1)
	go func() { done <- runWithDependencies(ctx, deps) }()
	base := "http://" + listener.Addr().String()
	if status, body := httpGet(t, base+"/healthz", ""); status != http.StatusOK || !strings.Contains(string(body), `"ok"`) {
		t.Fatalf("healthz status=%d body=%s", status, body)
	}
	if status, body := httpGet(t, base+"/readyz", ""); status != http.StatusServiceUnavailable || !strings.Contains(string(body), `"disabled"`) {
		t.Fatalf("readyz status=%d body=%s", status, body)
	}
	if status, body := httpGet(t, base+"/v1/study/memory", ""); status != http.StatusServiceUnavailable {
		t.Fatalf("disabled API status=%d body=%s", status, body)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("runWithDependencies did not stop after cancel")
	}
	if resolverCalled {
		t.Fatal("disabled startup constructed a platform resolver")
	}
}

func TestRunEnabledUsesInjectedResolverAndServesAuthenticatedAPI(t *testing.T) {
	dir := t.TempDir()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fake := &fakeIdentityResolver{}
	var gotPlatform identity.PlatformConfig
	deps := dependencies{
		lookup: lookupFrom(map[string]string{
			enabledEnv:     "true",
			dataDirEnv:     dir,
			platformURLEnv: "https://platform.example/api",
		}),
		listen: func(network, addr string) (net.Listener, error) {
			return listener, nil
		},
		newResolver: func(cfg identity.PlatformConfig) (assistant.IdentityResolver, error) {
			gotPlatform = cfg
			return fake, nil
		},
	}
	done := make(chan error, 1)
	go func() { done <- runWithDependencies(ctx, deps) }()
	base := "http://" + listener.Addr().String()
	if status, body := httpGet(t, base+"/readyz", ""); status != http.StatusOK || !strings.Contains(string(body), `"ready"`) {
		t.Fatalf("readyz status=%d body=%s", status, body)
	}
	// Missing bearer => 401 fixed code; valid fake bearer => memory document.
	status, body := httpGet(t, base+"/v1/study/memory", "")
	if status != http.StatusUnauthorized || !strings.Contains(string(body), "AUTH_REQUIRED") {
		t.Fatalf("unauth status=%d body=%s", status, body)
	}
	status, body = httpGet(t, base+"/v1/study/memory", "good-token")
	if status != http.StatusOK {
		t.Fatalf("auth memory status=%d body=%s", status, body)
	}
	var doc struct {
		Enabled  bool  `json:"enabled"`
		Revision int64 `json:"revision"`
	}
	if err := json.Unmarshal(body, &doc); err != nil || !doc.Enabled || doc.Revision != 0 {
		t.Fatalf("memory body=%s err=%v", body, err)
	}
	if fake.lastToken != "good-token" {
		t.Fatalf("resolver got token %q", fake.lastToken)
	}
	// Resolver error carrying token/secret must not leak.
	status, body = httpGet(t, base+"/v1/study/memory", "secret-rejected-token")
	if status != http.StatusUnauthorized || strings.Contains(string(body), "secret-rejected-token") ||
		strings.Contains(string(body), "upstream secret") {
		t.Fatalf("resolver error leaked status=%d body=%s", status, body)
	}
	if cfg := gotPlatform; cfg.RootURL != "https://platform.example/api" || cfg.AllowInsecureHTTP {
		t.Fatalf("platform config mismatch: %+v", gotPlatform)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("runWithDependencies did not stop after cancel")
	}
}

func TestRunResolverFactoryFailureSanitized(t *testing.T) {
	deps := dependencies{
		lookup: lookupFrom(map[string]string{
			enabledEnv:     "true",
			dataDirEnv:     t.TempDir(),
			platformURLEnv: "https://platform.example",
		}),
		listen: func(network, addr string) (net.Listener, error) {
			t.Fatal("listen should not be called when resolver fails")
			return nil, nil
		},
		newResolver: func(identity.PlatformConfig) (assistant.IdentityResolver, error) {
			return nil, errors.New("raw upstream secret diagnostic with token")
		},
	}
	err := runWithDependencies(context.Background(), deps)
	if !errors.Is(err, errStartupResolver) {
		t.Fatalf("err=%v want errStartupResolver", err)
	}
	if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "token") {
		t.Fatalf("startup error leaked diagnostics: %v", err)
	}
}
