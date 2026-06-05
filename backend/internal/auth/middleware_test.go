package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"

	"novotron/backend/internal/db"
)

const (
	middlewareOrgA    = "1a000000-0000-0000-0000-000000000001"
	middlewareOrgB    = "1a000000-0000-0000-0000-000000000002"
	middlewareOutletA = "2a000000-0000-0000-0000-000000000001"
	middlewareOutletB = "2a000000-0000-0000-0000-000000000002"
	middlewareStaffA  = "4a000000-0000-0000-0000-000000000001"
	middlewareStaffB  = "4a000000-0000-0000-0000-000000000002"
)

func TestAuthMiddlewareLoadsPrincipalAndTenantContext(t *testing.T) {
	now := time.Date(2026, time.June, 6, 10, 0, 0, 0, time.UTC)
	service := newTestTokenService(t, now)
	token := issueTestAccessToken(t, service, Principal{
		UserID: "user_123",
		OrgID:  "org_456",
		Role:   RoleOwner,
	})

	handler := AuthMiddleware(service)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		principal, ok := PrincipalFromContext(r.Context())
		if !ok {
			t.Fatal("principal missing from context")
		}
		if principal.OrgID != "org_456" {
			t.Fatalf("principal.OrgID = %q, want org_456", principal.OrgID)
		}
		if tenant, ok := db.TenantFromContext(r.Context()); !ok || tenant != "org_456" {
			t.Fatalf("tenant context = %q, %t; want org_456, true", tenant, ok)
		}

		w.WriteHeader(http.StatusNoContent)
	}))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/protected", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNoContent)
	}
}

func TestAuthMiddlewareRejectsInvalidAuthorization(t *testing.T) {
	service := newTestTokenService(t, time.Date(2026, time.June, 6, 10, 0, 0, 0, time.UTC))
	handler := AuthMiddleware(service)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("protected handler should not run")
	}))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/protected", nil))

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}
}

func TestRequireOwnerAndManager(t *testing.T) {
	tests := []struct {
		name       string
		role       string
		middleware func(http.Handler) http.Handler
		wantStatus int
	}{
		{name: "owner allows owner", role: RoleOwner, middleware: RequireOwner, wantStatus: http.StatusNoContent},
		{name: "owner denies manager", role: RoleManager, middleware: RequireOwner, wantStatus: http.StatusForbidden},
		{name: "manager allows manager", role: RoleManager, middleware: RequireManager, wantStatus: http.StatusNoContent},
		{name: "manager allows owner", role: RoleOwner, middleware: RequireManager, wantStatus: http.StatusNoContent},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := ContextWithPrincipal(context.Background(), Principal{
				UserID: "user_123",
				OrgID:  "org_456",
				Role:   tt.role,
			})
			handler := tt.middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			}))

			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/protected", nil))

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
		})
	}
}

func TestAuthMiddlewareTenantIsolationRejectsSpoofedOrgBody(t *testing.T) {
	adminDSN := os.Getenv("DATABASE_URL")
	if adminDSN == "" {
		t.Skip("DATABASE_URL is not set")
	}
	appDSN := os.Getenv("APP_DATABASE_URL")
	if appDSN == "" {
		t.Skip("APP_DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	adminConn, err := sql.Open("pgx", adminDSN)
	if err != nil {
		t.Fatalf("open admin database: %v", err)
	}
	defer func() {
		if err := adminConn.Close(); err != nil {
			t.Fatalf("close admin database: %v", err)
		}
	}()
	if err := adminConn.PingContext(ctx); err != nil {
		t.Skipf("admin database unavailable: %v", err)
	}
	if !authMiddlewareSchemaReady(t, ctx, adminConn) {
		t.Skip("tenant RLS schema is not migrated")
	}

	cleanupAuthMiddlewareFixtures(t, ctx, adminConn)
	defer cleanupAuthMiddlewareFixtures(t, ctx, adminConn)
	seedAuthMiddlewareFixtures(t, ctx, adminConn)

	database, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer database.Close()

	service := newTestTokenService(t, time.Date(2026, time.June, 6, 10, 0, 0, 0, time.UTC))
	token := issueTestAccessToken(t, service, Principal{
		UserID: "user_123",
		OrgID:  middlewareOrgA,
		Role:   RoleOwner,
	})

	handler := AuthMiddleware(service)(spoofedBillLookupHandler(t, database))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(
		http.MethodPost,
		"/v1/test/spoofed-bills",
		strings.NewReader(fmt.Sprintf(`{"org_id":%q}`, middlewareOrgB)),
	)
	req.Header.Set("Authorization", "Bearer "+token)
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}

	var response struct {
		RequestedOrgID string `json:"requested_org_id"`
		TokenOrgID     string `json:"token_org_id"`
		VisibleBills   int    `json:"visible_bills"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if response.TokenOrgID != middlewareOrgA {
		t.Fatalf("TokenOrgID = %q, want %q", response.TokenOrgID, middlewareOrgA)
	}
	if response.RequestedOrgID != middlewareOrgB {
		t.Fatalf("RequestedOrgID = %q, want %q", response.RequestedOrgID, middlewareOrgB)
	}
	if response.VisibleBills != 0 {
		t.Fatalf("VisibleBills = %d, want 0", response.VisibleBills)
	}
}

func spoofedBillLookupHandler(t *testing.T, database *db.DB) http.Handler {
	t.Helper()

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			OrgID string `json:"org_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}

		principal, ok := PrincipalFromContext(r.Context())
		if !ok {
			http.Error(w, "principal missing", http.StatusUnauthorized)
			return
		}

		var visibleBills int
		err := database.Tx(r.Context(), func(txCtx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(txCtx, `SELECT count(*) FROM bills WHERE org_id = $1`, request.OrgID).Scan(&visibleBills)
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{
			"requested_org_id": request.OrgID,
			"token_org_id":     principal.OrgID,
			"visible_bills":    visibleBills,
		}); err != nil {
			t.Fatalf("encode response: %v", err)
		}
	})
}

func authMiddlewareSchemaReady(t *testing.T, ctx context.Context, conn *sql.DB) bool {
	t.Helper()

	var migrated bool
	if err := conn.QueryRowContext(ctx, `
		SELECT to_regclass('public.bills') IS NOT NULL
			AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'novotron_app')
	`).Scan(&migrated); err != nil {
		t.Fatalf("check auth middleware schema state: %v", err)
	}

	return migrated
}

func seedAuthMiddlewareFixtures(t *testing.T, ctx context.Context, conn *sql.DB) {
	t.Helper()

	execAuthMiddlewareSQL(t, ctx, conn, `
		INSERT INTO organizations (id, name, gstin)
		VALUES
			('1a000000-0000-0000-0000-000000000001', 'Middleware Org A', '29ABCDE1234F1Z7'),
			('1a000000-0000-0000-0000-000000000002', 'Middleware Org B', '29ABCDE1234F1Z8')
	`)
	execAuthMiddlewareSQL(t, ctx, conn, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES
			(
				'2a000000-0000-0000-0000-000000000001',
				'1a000000-0000-0000-0000-000000000001',
				'Middleware Outlet A',
				'Bengaluru',
				'29ABCDE1234F1Z7',
				'KA'
			),
			(
				'2a000000-0000-0000-0000-000000000002',
				'1a000000-0000-0000-0000-000000000002',
				'Middleware Outlet B',
				'Bengaluru',
				'29ABCDE1234F1Z8',
				'KA'
			)
	`)
	execAuthMiddlewareSQL(t, ctx, conn, `
		INSERT INTO staff (id, org_id, current_outlet_id, role, display_name, pin_hash, status)
		VALUES
			(
				'4a000000-0000-0000-0000-000000000001',
				'1a000000-0000-0000-0000-000000000001',
				'2a000000-0000-0000-0000-000000000001',
				'CASHIER',
				'Middleware Staff A',
				'hash-a',
				'ACTIVE'
			),
			(
				'4a000000-0000-0000-0000-000000000002',
				'1a000000-0000-0000-0000-000000000002',
				'2a000000-0000-0000-0000-000000000002',
				'CASHIER',
				'Middleware Staff B',
				'hash-b',
				'ACTIVE'
			)
	`)
	execAuthMiddlewareSQL(t, ctx, conn, `
		INSERT INTO bills (
			id,
			org_id,
			outlet_id,
			bill_number,
			staff_id,
			status,
			gross_minor,
			discount_minor,
			net_minor,
			value_before_minor,
			value_after_minor,
			place_of_supply
		)
		VALUES
			(
				'7a000000-0000-0000-0000-000000000001',
				'1a000000-0000-0000-0000-000000000001',
				'2a000000-0000-0000-0000-000000000001',
				'A-001',
				'4a000000-0000-0000-0000-000000000001',
				'PAID',
				1000,
				0,
				1000,
				1000,
				1000,
				'KA'
			),
			(
				'7a000000-0000-0000-0000-000000000002',
				'1a000000-0000-0000-0000-000000000002',
				'2a000000-0000-0000-0000-000000000002',
				'B-001',
				'4a000000-0000-0000-0000-000000000002',
				'PAID',
				2000,
				0,
				2000,
				2000,
				2000,
				'KA'
			)
	`)
}

func cleanupAuthMiddlewareFixtures(t *testing.T, ctx context.Context, conn *sql.DB) {
	t.Helper()

	for _, query := range []string{
		`DELETE FROM bills WHERE org_id IN ('1a000000-0000-0000-0000-000000000001', '1a000000-0000-0000-0000-000000000002')`,
		`DELETE FROM staff WHERE org_id IN ('1a000000-0000-0000-0000-000000000001', '1a000000-0000-0000-0000-000000000002')`,
		`DELETE FROM outlets WHERE org_id IN ('1a000000-0000-0000-0000-000000000001', '1a000000-0000-0000-0000-000000000002')`,
		`DELETE FROM organizations WHERE id IN ('1a000000-0000-0000-0000-000000000001', '1a000000-0000-0000-0000-000000000002')`,
	} {
		execAuthMiddlewareSQL(t, ctx, conn, query)
	}
}

func execAuthMiddlewareSQL(t *testing.T, ctx context.Context, conn *sql.DB, query string) {
	t.Helper()

	if _, err := conn.ExecContext(ctx, query); err != nil {
		t.Fatalf("execute auth middleware SQL: %v", err)
	}
}

func issueTestAccessToken(t *testing.T, service *TokenService, principal Principal) string {
	t.Helper()

	token, err := service.IssueAccessToken(principal)
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}

	return token
}
