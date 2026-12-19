package assistantdsh

import (
	"bufio"
	"io"
	"log"
	"regexp"
	"strings"
)

// Diagnostic stderr is untrusted provider text. Only fixed labels and numeric
// RPC codes may escape this boundary; raw stdout/stderr is never persisted.
var diagnosticHTTPCode = regexp.MustCompile(`\b(401|403|404|408|409|413|415|429|500|502|503|504)\b`)
var publicPackageSpecifier = regexp.MustCompile(`@(?:deepseek-ai|pezmax)/[a-zA-Z0-9][a-zA-Z0-9._/-]{0,120}`)
var programAssetPath = regexp.MustCompile(`[A-Za-z0-9_@.+-][A-Za-z0-9_@./+\\-]{1,239}\.(?:mjs|cjs|json|ya?ml|node|js)`)
var credentialLikeFilename = regexp.MustCompile(`(?i)(?:api[-_]?key|token|secret|auth|[0-9a-f]{16,})`)

func reportDiagnostics(source io.Reader) {
	scanner := bufio.NewScanner(source)
	scanner.Buffer(make([]byte, 64*1024), 128*1024)
	for scanner.Scan() {
		if kind := diagnosticClass(scanner.Text()); kind != "" {
			log.Printf("assistant sdk diagnostic: %s", kind)
		}
	}
}

func diagnosticClass(line string) string {
	lower := strings.ToLower(line)
	if strings.Contains(lower, "no adapter") || (strings.Contains(lower, "adapter") && (strings.Contains(lower, "not found") || strings.Contains(lower, "not registered"))) {
		return "model_adapter_missing"
	}
	if match := diagnosticHTTPCode.FindStringSubmatch(lower); len(match) == 2 {
		return "http_" + match[1]
	}
	if strings.Contains(lower, "node:sqlite") {
		return "builtin_sqlite_missing"
	}
	if strings.Contains(lower, "sqlite") && strings.Contains(lower, ".node") {
		return "sqlite_native_artifact_missing"
	}
	if strings.Contains(lower, "cannot find module") || strings.Contains(lower, "enoent") {
		if name := publicPackageSpecifier.FindString(line); name != "" {
			return "missing_" + name
		}
		if name := missingProgramAsset(line); name != "" {
			return "missing_program_asset:" + name
		}
	}
	if strings.Contains(lower, "unauthorized") || strings.Contains(lower, "invalid api key") || strings.Contains(lower, "invalid_api_key") {
		return "provider_auth_rejected"
	}
	if strings.Contains(lower, "cannot find module") || strings.Contains(lower, "module_not_found") || strings.Contains(lower, "enoent") {
		return "missing_artifact"
	}
	if strings.Contains(lower, "unknown option") || strings.Contains(lower, "unknown argument") || strings.Contains(lower, "invalid option") {
		return "cli_usage"
	}
	if strings.Contains(lower, "syntaxerror") || strings.Contains(lower, "unexpected token") || strings.Contains(lower, "invalid json") {
		return "malformed_data"
	}
	if strings.Contains(lower, "typeerror") || strings.Contains(lower, "referenceerror") || strings.Contains(lower, "rangeerror") {
		return "sdk_internal_type_error"
	}
	if strings.Contains(lower, "econnrefused") || strings.Contains(lower, "enotfound") || strings.Contains(lower, "econnreset") || strings.Contains(lower, "timeout") {
		return "network_error"
	}
	return ""
}

func missingProgramAsset(line string) string {
	for _, candidate := range programAssetPath.FindAllString(line, -1) {
		if !strings.ContainsAny(candidate, "/\\") {
			continue
		}
		segments := strings.FieldsFunc(candidate, func(r rune) bool { return r == '/' || r == '\\' })
		if len(segments) == 0 {
			continue
		}
		name := segments[len(segments)-1]
		if credentialLikeFilename.MatchString(name) {
			continue
		}
		return name
	}
	return ""
}

func reportRPCCode(code int) {
	log.Printf("assistant sdk rpc code=%d", code)
}
