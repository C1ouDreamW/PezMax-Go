package main

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant"
	"github.com/PezMax/PezMax-Go/PezMax-Agent/assistant/identity"
)

func TestRunEnabledWiresDLCConfigAndServesRawCatalog(t *testing.T) {
	dataDir := t.TempDir()
	dlcDir := t.TempDir()
	rawCatalog := []byte("{\"keyId\":\"lab-2026\",\"signature\":\"AA==\",\"payload\":\"{\\\"schema\\\":1,\\\"packages\\\":[]}\"}\n")
	if err := os.WriteFile(filepath.Join(dlcDir, "catalog.json"), rawCatalog, 0o644); err != nil {
		t.Fatalf("write catalog: %v", err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	deps := dependencies{
		lookup: lookupFrom(map[string]string{
			enabledEnv:     "true",
			dataDirEnv:     dataDir,
			dlcDirEnv:      dlcDir,
			platformURLEnv: "https://platform.example/api",
		}),
		listen: func(network, addr string) (net.Listener, error) {
			return listener, nil
		},
		newResolver: func(identity.PlatformConfig) (assistant.IdentityResolver, error) {
			return &fakeIdentityResolver{}, nil
		},
	}
	done := make(chan error, 1)
	go func() { done <- runWithDependencies(ctx, deps) }()
	base := "http://" + listener.Addr().String()

	if status, body := httpGet(t, base+"/readyz", ""); status != http.StatusOK || !strings.Contains(string(body), `"ready"`) {
		t.Fatalf("readyz status=%d body=%s", status, body)
	}
	if status, body := httpGet(t, base+"/v1/dlc/catalog", ""); status != http.StatusUnauthorized {
		t.Fatalf("unauth catalog status=%d body=%s", status, body)
	}
	status, body := httpGet(t, base+"/v1/dlc/catalog", "good-token")
	if status != http.StatusOK || string(body) != string(rawCatalog) {
		t.Fatalf("catalog status=%d body=%q want=%q", status, body, rawCatalog)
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
