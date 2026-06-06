package observability

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClientPostsSentryStoreEvent(t *testing.T) {
	var capturedPath string
	var capturedPayload map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedPath = r.URL.RequestURI()
		if err := json.NewDecoder(r.Body).Decode(&capturedPayload); err != nil {
			t.Fatalf("decode event body: %v", err)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	dsn := strings.Replace(server.URL, "http://", "http://public-key@", 1) + "/42"
	client, err := NewClient(Config{
		DSN:         dsn,
		Environment: "test",
		Release:     "test-release",
	})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	err = client.Capture(context.Background(), Event{
		Message: "induced failure",
		Error:   "boom",
		Tags: map[string]string{
			"path": "/panic",
		},
	})
	if err != nil {
		t.Fatalf("capture event: %v", err)
	}

	if !strings.HasPrefix(capturedPath, "/api/42/store/") {
		t.Fatalf("path = %q, want Sentry store endpoint", capturedPath)
	}
	if !strings.Contains(capturedPath, "sentry_key=public-key") {
		t.Fatalf("path = %q, want sentry_key", capturedPath)
	}
	if capturedPayload["message"] != "induced failure" {
		t.Fatalf("message = %v, want induced failure", capturedPayload["message"])
	}
	if capturedPayload["environment"] != "test" {
		t.Fatalf("environment = %v, want test", capturedPayload["environment"])
	}
}

func TestRecoveryMiddlewareCapturesPanic(t *testing.T) {
	capturer := &recordingCapturer{}
	handler := RecoveryMiddleware(nil, capturer)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("induced panic")
	}))

	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/v1/induced", nil)
	handler.ServeHTTP(response, request)

	if response.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", response.Code)
	}
	if capturer.event.Message != "api panic" {
		t.Fatalf("captured message = %q, want api panic", capturer.event.Message)
	}
	if capturer.event.Tags["path"] != "/v1/induced" {
		t.Fatalf("captured path tag = %q, want /v1/induced", capturer.event.Tags["path"])
	}
	if len(capturer.event.Stack) == 0 {
		t.Fatal("captured stack is empty")
	}
}

type recordingCapturer struct {
	event Event
}

func (r *recordingCapturer) Capture(_ context.Context, event Event) error {
	r.event = event
	return nil
}
