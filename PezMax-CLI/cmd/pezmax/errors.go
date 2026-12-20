package main

import (
	"encoding/json"
	"fmt"
	"io"
)

// cliError is a bounded, user-facing error. Code is stable for scripts; Message
// may be shown to the user. Raw upstream bodies and credentials are never put
// into either field.
type cliError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Exit    int    `json:"-"`
}

func (e *cliError) Error() string { return e.Message }

func errf(code, message string) *cliError {
	return &cliError{Code: code, Message: message}
}

func errorExit(code string) int {
	switch code {
	case "INVALID_ARGUMENT", "CONFIG_ERROR":
		return 2
	case "AUTH_REQUIRED", "AUTH_EXPIRED":
		return 3
	case "NOT_FOUND":
		return 4
	case "DEST_EXISTS", "DEST_NOT_REGULAR":
		return 5
	case "NETWORK_ERROR", "UPSTREAM_ERROR", "UPSTREAM_INVALID":
		return 6
	default:
		return 1
	}
}

type errorEnvelope struct {
	OK    bool      `json:"ok"`
	Error *cliError `json:"error"`
}

func writeError(w io.Writer, err *cliError) {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(errorEnvelope{OK: false, Error: err})
}

func writeJSON(w io.Writer, value any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(value); err != nil {
		return errf("OUTPUT_ERROR", fmt.Sprintf("无法写出结果：%v", err))
	}
	return nil
}
