package log

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRequestIDPropagatesIncomingHeader(t *testing.T) {
	const expected = "req-incoming"

	var got string
	handler := RequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = RequestIDFromContext(r.Context())
		w.WriteHeader(http.StatusNoContent)
	}))

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.Header.Set(RequestIDHeader, expected)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if got != expected {
		t.Fatalf("context request ID = %q, want %q", got, expected)
	}
	if rec.Header().Get(RequestIDHeader) != expected {
		t.Fatalf("response request ID = %q, want %q", rec.Header().Get(RequestIDHeader), expected)
	}
}

func TestRequestIDGeneratesMissingHeader(t *testing.T) {
	var got string
	handler := RequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = RequestIDFromContext(r.Context())
		w.WriteHeader(http.StatusNoContent)
	}))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))

	if got == "" {
		t.Fatal("context request ID is empty")
	}
	if rec.Header().Get(RequestIDHeader) != got {
		t.Fatalf("response request ID = %q, want %q", rec.Header().Get(RequestIDHeader), got)
	}
}

func TestNewJSONLoggerWritesJSON(t *testing.T) {
	var buf bytes.Buffer
	logger := NewJSONLogger(&buf, slog.LevelDebug)

	logger.Info("test message", "request_id", "req-1")

	var entry map[string]any
	if err := json.Unmarshal(buf.Bytes(), &entry); err != nil {
		t.Fatalf("log output is not json: %v", err)
	}
	if entry["msg"] != "test message" {
		t.Fatalf("msg = %v, want test message", entry["msg"])
	}
	if entry["request_id"] != "req-1" {
		t.Fatalf("request_id = %v, want req-1", entry["request_id"])
	}
}

func TestParseLevel(t *testing.T) {
	tests := map[string]slog.Level{
		"debug":   slog.LevelDebug,
		"info":    slog.LevelInfo,
		"warning": slog.LevelWarn,
		"warn":    slog.LevelWarn,
		"error":   slog.LevelError,
	}

	for input, want := range tests {
		got, err := ParseLevel(input)
		if err != nil {
			t.Fatalf("ParseLevel(%q): %v", input, err)
		}
		if got != want {
			t.Fatalf("ParseLevel(%q) = %v, want %v", input, got, want)
		}
	}
}
