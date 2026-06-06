package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"novotron/backend/internal/auth"
	"novotron/backend/internal/config"
	"novotron/backend/internal/db"
	"novotron/backend/internal/dpdp"
	httplog "novotron/backend/internal/httpx/log"
	"novotron/backend/internal/subscriptions"
	syncsvc "novotron/backend/internal/sync"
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

func TestV1RoutesHaveExplicitSecurityGate(t *testing.T) {
	router, tokenService := securityRouter(t)
	routes, ok := router.(chi.Routes)
	if !ok {
		t.Fatalf("router type %T does not expose chi routes", router)
	}

	type securityKind string
	const (
		publicRoute securityKind = "public"
		roleRoute   securityKind = "role"
		deviceRoute securityKind = "device"
	)
	type routeExpectation struct {
		kind securityKind
		path string
	}
	cases := map[string]routeExpectation{
		"POST /v1/auth/login":            {kind: publicRoute},
		"POST /v1/auth/logout":           {kind: publicRoute},
		"POST /v1/auth/refresh":          {kind: publicRoute},
		"POST /v1/devices/pair":          {kind: publicRoute},
		"POST /v1/subscriptions/webhook": {kind: publicRoute},
		"GET /v1/alerts":                 {kind: roleRoute},
		"GET /v1/alerts/{id}":            {kind: roleRoute, path: "/v1/alerts/00000000-0000-4000-8000-000000000001"},
		"POST /v1/alerts/{id}/review":    {kind: roleRoute, path: "/v1/alerts/00000000-0000-4000-8000-000000000001/review"},
		"GET /v1/bills":                  {kind: roleRoute},
		"GET /v1/bills/{id}":             {kind: roleRoute, path: "/v1/bills/00000000-0000-4000-8000-000000000002"},
		"GET /v1/digest":                 {kind: roleRoute},
		"GET /v1/ingredients":            {kind: roleRoute},
		"POST /v1/ingredients":           {kind: roleRoute},
		"GET /v1/ingredients/{id}":       {kind: roleRoute, path: "/v1/ingredients/00000000-0000-4000-8000-000000000003"},
		"PATCH /v1/ingredients/{id}":     {kind: roleRoute, path: "/v1/ingredients/00000000-0000-4000-8000-000000000003"},
		"DELETE /v1/ingredients/{id}":    {kind: roleRoute, path: "/v1/ingredients/00000000-0000-4000-8000-000000000003"},
		"POST /v1/gst/reports":           {kind: roleRoute},
		"GET /v1/menu-items":             {kind: roleRoute},
		"POST /v1/menu-items":            {kind: roleRoute},
		"POST /v1/menu-items/seed-demo":  {kind: roleRoute},
		"GET /v1/menu-items/{id}":        {kind: roleRoute, path: "/v1/menu-items/00000000-0000-4000-8000-000000000004"},
		"PATCH /v1/menu-items/{id}":      {kind: roleRoute, path: "/v1/menu-items/00000000-0000-4000-8000-000000000004"},
		"DELETE /v1/menu-items/{id}":     {kind: roleRoute, path: "/v1/menu-items/00000000-0000-4000-8000-000000000004"},
		"GET /v1/menu-items/{id}/recipe": {kind: roleRoute, path: "/v1/menu-items/00000000-0000-4000-8000-000000000004/recipe"},
		"PUT /v1/menu-items/{id}/recipe": {kind: roleRoute, path: "/v1/menu-items/00000000-0000-4000-8000-000000000004/recipe"},
		"POST /v1/purchases":             {kind: roleRoute},
		"POST /v1/devices/pair-code":     {kind: roleRoute},
		"POST /v1/devices/{id}/revoke":   {kind: roleRoute, path: "/v1/devices/00000000-0000-4000-8000-000000000005/revoke"},
		"GET /v1/staff/{id}":             {kind: roleRoute, path: "/v1/staff/00000000-0000-4000-8000-000000000006"},
		"POST /v1/staff/":                {kind: roleRoute, path: "/v1/staff/"},
		"POST /v1/staff/{id}/deactivate": {kind: roleRoute, path: "/v1/staff/00000000-0000-4000-8000-000000000006/deactivate"},
		"GET /v1/staff/{id}/dpdp-export": {kind: roleRoute, path: "/v1/staff/00000000-0000-4000-8000-000000000006/dpdp-export"},
		"POST /v1/staff/{id}/erase-pii":  {kind: roleRoute, path: "/v1/staff/00000000-0000-4000-8000-000000000006/erase-pii"},
		"POST /v1/staff/{id}/reactivate": {kind: roleRoute, path: "/v1/staff/00000000-0000-4000-8000-000000000006/reactivate"},
		"POST /v1/staff/{id}/transfer":   {kind: roleRoute, path: "/v1/staff/00000000-0000-4000-8000-000000000006/transfer"},
		"GET /v1/subscription/status":    {kind: roleRoute},
		"POST /v1/tasks":                 {kind: roleRoute},
		"GET /v1/tasks":                  {kind: roleRoute},
		"POST /v1/tasks/{id}/cancel":     {kind: roleRoute, path: "/v1/tasks/00000000-0000-4000-8000-000000000007/cancel"},
		"POST /v1/tasks/{id}/complete":   {kind: roleRoute, path: "/v1/tasks/00000000-0000-4000-8000-000000000007/complete"},
		"GET /v1/vendor-prices":          {kind: roleRoute},
		"GET /v1/vendors":                {kind: roleRoute},
		"POST /v1/vendors":               {kind: roleRoute},
		"POST /v1/shifts/open":           {kind: deviceRoute},
		"POST /v1/shifts/{id}/close":     {kind: deviceRoute, path: "/v1/shifts/00000000-0000-4000-8000-000000000008/close"},
		"POST /v1/staff/clock-in":        {kind: deviceRoute},
		"GET /v1/sync/pull":              {kind: deviceRoute},
		"POST /v1/sync/push":             {kind: deviceRoute},
	}

	actual := map[string]struct{}{}
	if err := chi.Walk(routes, func(method string, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if !strings.HasPrefix(route, "/v1/") {
			return nil
		}
		key := method + " " + route
		actual[key] = struct{}{}
		if _, ok := cases[key]; !ok {
			return fmt.Errorf("missing security expectation for %s", key)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	for key := range cases {
		if _, ok := actual[key]; !ok {
			t.Fatalf("security expectation %s does not match a registered route", key)
		}
	}

	lowPrivilegeToken, err := tokenService.IssueAccessToken(auth.Principal{
		UserID: "00000000-0000-4000-8000-00000000a001",
		OrgID:  "00000000-0000-4000-8000-00000000b001",
		Role:   "STAFF",
	})
	if err != nil {
		t.Fatalf("issue low privilege token: %v", err)
	}

	keys := make([]string, 0, len(cases))
	for key := range cases {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	for index, key := range keys {
		tt := cases[key]
		if tt.kind == publicRoute {
			continue
		}
		method, route, _ := strings.Cut(key, " ")
		path := tt.path
		if path == "" {
			path = route
		}
		req := httptest.NewRequest(method, path, nil)
		req.RemoteAddr = fmt.Sprintf("198.51.100.%d:4321", index+1)
		if tt.kind == roleRoute {
			req.Header.Set("Authorization", "Bearer "+lowPrivilegeToken)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		wantStatus := http.StatusForbidden
		if tt.kind == deviceRoute {
			wantStatus = http.StatusUnauthorized
		}
		if rec.Code != wantStatus {
			t.Fatalf("%s status = %d, want %d", key, rec.Code, wantStatus)
		}
	}
}

type readinessFunc func(ctx context.Context) error

func (f readinessFunc) Check(ctx context.Context) error {
	return f(ctx)
}

func discardLogger() *slog.Logger {
	return httplog.NewJSONLogger(io.Discard, slog.LevelError)
}

func securityRouter(t *testing.T) (http.Handler, *auth.TokenService) {
	t.Helper()

	database := db.NewDB(nil)
	tokenService, err := auth.NewTokenService("test-secret-with-enough-entropy-for-local-use")
	if err != nil {
		t.Fatalf("new token service: %v", err)
	}
	authService := auth.NewService(database, tokenService)
	subscriptionService := subscriptions.NewService(database, config.SubscriptionConfig{Provider: "stub"})

	router := newRouter(discardLogger(), readinessFunc(func(ctx context.Context) error {
		return nil
	}), database, authService, syncsvc.NewService(database), tokenService, nil, nil, subscriptionService, dpdp.NewService(database, 30), nil)

	return router, tokenService
}
