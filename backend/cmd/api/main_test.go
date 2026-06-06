package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	httplog "novotron/backend/internal/httpx/log"
)

func TestHealthzReturnsOK(t *testing.T) {
	router := newRouter(discardLogger(), readinessFunc(func(ctx context.Context) error {
		return nil
	}), nil, nil, nil, nil, nil, nil, nil, nil, nil)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
}

func TestReadyzReturnsOKWhenDependenciesReady(t *testing.T) {
	router := newRouter(discardLogger(), readinessFunc(func(ctx context.Context) error {
		return nil
	}), nil, nil, nil, nil, nil, nil, nil, nil, nil)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
}

func TestReadyzReturnsUnavailableWhenDependencyFails(t *testing.T) {
	router := newRouter(discardLogger(), readinessFunc(func(ctx context.Context) error {
		return errors.New("database down")
	}), nil, nil, nil, nil, nil, nil, nil, nil, nil)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}
}

type readinessFunc func(ctx context.Context) error

func (f readinessFunc) Check(ctx context.Context) error {
	return f(ctx)
}

func discardLogger() *slog.Logger {
	return httplog.NewJSONLogger(io.Discard, slog.LevelError)
}
