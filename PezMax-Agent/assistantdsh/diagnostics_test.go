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
