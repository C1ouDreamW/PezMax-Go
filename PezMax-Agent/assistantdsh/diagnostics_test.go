package assistantdsh

import (
	"bytes"
	"log"
	"strings"
	"testing"
)

func TestDiagnosticsRevealOnlyFixedClassifications(t *testing.T) {
	previous := log.Writer()
	var output bytes.Buffer
	log.SetOutput(&output)
	defer log.SetOutput(previous)
	input := strings.NewReader("no adapter available sk-fake-secret-marker\nHTTP 401 fake-credential\n")
	reportDiagnostics(input)
	text := output.String()
	if !strings.Contains(text, "model_adapter_missing") || !strings.Contains(text, "http_401") {
		t.Fatalf("missing fixed classification: %s", text)
	}
	if strings.Contains(text, "fake-secret-marker") || strings.Contains(text, "fake-credential") {
		t.Fatalf("raw provider diagnostic leaked: %s", text)
	}
	if !strings.Contains(output.String(), "assistant sdk diagnostic:") {
		t.Fatal("expected a structured internal classification")
	}
}

func TestRPCLabelAndCodeNeverIncludeProviderBodies(t *testing.T) {
	previous := log.Writer()
	var output bytes.Buffer
	log.SetOutput(&output)
	defer log.SetOutput(previous)
	reportRPCCode(-32603)
	if output.String() == "" || strings.Contains(output.String(), "apiKey") {
		t.Fatalf("unexpected RPC diagnostic: %s", output.String())
	}
}

func TestMissingArtifactOnlyDisclosesPublicPackageIdentifier(t *testing.T) {
	if got := diagnosticClass("Cannot find module '@deepseek-ai/dsh-example' with private-request-details"); got != "missing_@deepseek-ai/dsh-example" {
		t.Fatalf("public package identifier should be retained without surrounding text: %s", got)
	}
	if got := diagnosticClass("Cannot find module '/private/owner/better_sqlite3.node'"); got != "sqlite_native_artifact_missing" {
		t.Fatalf("native SQLite class must not include a private path: %s", got)
	}
	if got := diagnosticClass("Cannot find module '/private/owner/package.json'"); got != "missing_program_asset:package.json" {
		t.Fatalf("program asset basename should remain without the private directory: %s", got)
	}
}
