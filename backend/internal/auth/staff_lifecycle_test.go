package auth

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	_ "github.com/jackc/pgx/v5/stdlib"

	"novotron/backend/internal/db"
)

const (
	staffLifecycleOrgID       = "1d000000-0000-0000-0000-000000000001"
	staffLifecycleOtherOrgID  = "1d000000-0000-0000-0000-000000000002"
	staffLifecycleOutletAID   = "2d000000-0000-0000-0000-000000000001"
	staffLifecycleOutletBID   = "2d000000-0000-0000-0000-000000000002"
	staffLifecycleOtherOutlet = "2d000000-0000-0000-0000-000000000003"
	staffLifecycleOwnerID     = "3d000000-0000-0000-0000-000000000001"
	staffLifecycleOtherOwner  = "3d000000-0000-0000-0000-000000000002"
)

func TestStaffLifecycleStableIDsHistoryAndTenantIsolation(t *testing.T) {
	adminDSN := os.Getenv("DATABASE_URL")
	if adminDSN == "" {
		t.Skip("DATABASE_URL is not set")
	}
	appDSN := os.Getenv("APP_DATABASE_URL")
	if appDSN == "" {
		t.Skip("APP_DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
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
	if !staffLifecycleSchemaReady(t, ctx, adminConn) {
		t.Skip("staff lifecycle schema is not migrated")
	}

	cleanupStaffLifecycleFixtures(t, ctx, adminConn)
	defer cleanupStaffLifecycleFixtures(t, ctx, adminConn)
	seedStaffLifecycleFixtures(t, ctx, adminConn)

	database, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer database.Close()

	now := time.Date(2026, time.June, 6, 10, 0, 0, 0, time.UTC)
	tokenService := newTestTokenService(t, now)
	service := NewService(database, tokenService)
	service.now = func() time.Time {
		return now
	}
	router := staffLifecycleTestRouter(service, tokenService)
	ownerToken := issueTestAccessToken(t, tokenService, Principal{
		UserID: staffLifecycleOwnerID,
		OrgID:  staffLifecycleOrgID,
		Role:   RoleOwner,
	})
	otherOwnerToken := issueTestAccessToken(t, tokenService, Principal{
		UserID: staffLifecycleOtherOwner,
		OrgID:  staffLifecycleOtherOrgID,
		Role:   RoleOwner,
	})

	created := staffLifecyclePost[StaffLifecycleResponse](t, router, ownerToken, "/v1/staff/", http.StatusCreated, map[string]string{
		"display_name": "  Main   Cashier  ",
		"role":         "cashier",
		"pin":          "2468",
		"outlet_id":    staffLifecycleOutletAID,
	})
	staffID := created.Staff.ID
	if staffID == "" {
		t.Fatal("created staff has empty id")
	}
	if created.Staff.DisplayName != "Main Cashier" {
		t.Fatalf("DisplayName = %q, want Main Cashier", created.Staff.DisplayName)
	}
	if created.Staff.CurrentOutletID == nil || *created.Staff.CurrentOutletID != staffLifecycleOutletAID {
		t.Fatalf("CurrentOutletID after create = %v, want %s", created.Staff.CurrentOutletID, staffLifecycleOutletAID)
	}
	if created.Staff.Status != activeStaffStatus {
		t.Fatalf("Status after create = %q, want %q", created.Staff.Status, activeStaffStatus)
	}
	if created.Staff.ConsentGivenAt == nil {
		t.Fatal("ConsentGivenAt is nil after create")
	}
	if len(created.History) != 1 || created.History[0].OutletID != staffLifecycleOutletAID || created.History[0].ToTS != nil {
		t.Fatalf("create history = %+v, want one open outlet A assignment", created.History)
	}

	staffLifecycleRequest(t, router, otherOwnerToken, http.MethodGet, "/v1/staff/"+staffID, nil, http.StatusNotFound)

	staffLifecyclePost[StaffLifecycleResponse](t, router, ownerToken, "/v1/staff/"+staffID+"/transfer", http.StatusBadRequest, map[string]string{
		"outlet_id": staffLifecycleOutletAID,
	})
	assertOpenStaffHistoryCount(t, ctx, adminConn, staffID, 1)

	transferred := staffLifecyclePost[StaffLifecycleResponse](t, router, ownerToken, "/v1/staff/"+staffID+"/transfer", http.StatusOK, map[string]string{
		"outlet_id": staffLifecycleOutletBID,
	})
	if transferred.Staff.ID != staffID {
		t.Fatalf("transferred staff ID = %q, want %q", transferred.Staff.ID, staffID)
	}
	if transferred.Staff.CurrentOutletID == nil || *transferred.Staff.CurrentOutletID != staffLifecycleOutletBID {
		t.Fatalf("CurrentOutletID after transfer = %v, want %s", transferred.Staff.CurrentOutletID, staffLifecycleOutletBID)
	}
	if len(transferred.History) != 2 {
		t.Fatalf("history length after transfer = %d, want 2", len(transferred.History))
	}
	if transferred.History[0].OutletID != staffLifecycleOutletAID || transferred.History[0].ToTS == nil {
		t.Fatalf("first transfer history = %+v, want closed outlet A assignment", transferred.History[0])
	}
	if transferred.History[1].OutletID != staffLifecycleOutletBID || transferred.History[1].ToTS != nil {
		t.Fatalf("second transfer history = %+v, want open outlet B assignment", transferred.History[1])
	}

	deactivated := staffLifecyclePost[StaffLifecycleResponse](t, router, ownerToken, "/v1/staff/"+staffID+"/deactivate", http.StatusOK, nil)
	if deactivated.Staff.ID != staffID {
		t.Fatalf("deactivated staff ID = %q, want %q", deactivated.Staff.ID, staffID)
	}
	if deactivated.Staff.Status != inactiveStaffStatus {
		t.Fatalf("Status after deactivate = %q, want %q", deactivated.Staff.Status, inactiveStaffStatus)
	}
	if deactivated.Staff.CurrentOutletID != nil {
		t.Fatalf("CurrentOutletID after deactivate = %v, want nil", *deactivated.Staff.CurrentOutletID)
	}
	if len(deactivated.History) != 2 || deactivated.History[1].ToTS == nil {
		t.Fatalf("history after deactivate = %+v, want current assignment closed", deactivated.History)
	}
	assertOpenStaffHistoryCount(t, ctx, adminConn, staffID, 0)

	reactivated := staffLifecyclePost[StaffLifecycleResponse](t, router, ownerToken, "/v1/staff/"+staffID+"/reactivate", http.StatusOK, map[string]string{
		"outlet_id": staffLifecycleOutletAID,
	})
	if reactivated.Staff.ID != staffID {
		t.Fatalf("reactivated staff ID = %q, want %q", reactivated.Staff.ID, staffID)
	}
	if reactivated.Staff.Status != activeStaffStatus {
		t.Fatalf("Status after reactivate = %q, want %q", reactivated.Staff.Status, activeStaffStatus)
	}
	if reactivated.Staff.CurrentOutletID == nil || *reactivated.Staff.CurrentOutletID != staffLifecycleOutletAID {
		t.Fatalf("CurrentOutletID after reactivate = %v, want %s", reactivated.Staff.CurrentOutletID, staffLifecycleOutletAID)
	}
	if len(reactivated.History) != 3 || reactivated.History[2].OutletID != staffLifecycleOutletAID || reactivated.History[2].ToTS != nil {
		t.Fatalf("history after reactivate = %+v, want reopened outlet A assignment", reactivated.History)
	}

	assertStaffLifecycleAuditActions(t, ctx, adminConn, staffID)
}

func staffLifecycleTestRouter(service *Service, tokenService *TokenService) http.Handler {
	router := chi.NewRouter()
	router.Route("/v1/staff", func(r chi.Router) {
		r.Use(AuthMiddleware(tokenService))
		r.Use(RequireOwner)
		r.Post("/", service.HandleCreateStaff)
		r.Get("/{id}", service.HandleGetStaff)
		r.Post("/{id}/deactivate", service.HandleDeactivateStaff)
		r.Post("/{id}/reactivate", service.HandleReactivateStaff)
		r.Post("/{id}/transfer", service.HandleTransferStaff)
	})

	return router
}

func staffLifecyclePost[T any](t *testing.T, handler http.Handler, token string, path string, wantStatus int, payload any) T {
	t.Helper()

	rec := staffLifecycleRequest(t, handler, token, http.MethodPost, path, payload, wantStatus)
	if wantStatus < 200 || wantStatus >= 300 {
		var zero T
		return zero
	}

	return decodeStaffLifecycleJSON[T](t, rec)
}

func staffLifecycleRequest(t *testing.T, handler http.Handler, token string, method string, path string, payload any, wantStatus int) *httptest.ResponseRecorder {
	t.Helper()

	var body bytes.Buffer
	if payload != nil {
		if err := json.NewEncoder(&body).Encode(payload); err != nil {
			t.Fatalf("encode staff lifecycle request: %v", err)
		}
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, &body)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Request-ID", "staff-lifecycle-test")
	handler.ServeHTTP(rec, req)
	if rec.Code != wantStatus {
		t.Fatalf("%s %s status = %d, want %d; body=%s", method, path, rec.Code, wantStatus, rec.Body.String())
	}

	return rec
}

func decodeStaffLifecycleJSON[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()

	var response T
	if err := json.NewDecoder(rec.Body).Decode(&response); err != nil {
		t.Fatalf("decode staff lifecycle response: %v", err)
	}

	return response
}

func staffLifecycleSchemaReady(t *testing.T, ctx context.Context, conn *sql.DB) bool {
	t.Helper()

	var migrated bool
	if err := conn.QueryRowContext(ctx, `
		SELECT to_regclass('public.staff') IS NOT NULL
			AND to_regclass('public.staff_outlet_history') IS NOT NULL
			AND to_regclass('public.audit_events') IS NOT NULL
	`).Scan(&migrated); err != nil {
		t.Fatalf("check staff lifecycle schema state: %v", err)
	}

	return migrated
}

func seedStaffLifecycleFixtures(t *testing.T, ctx context.Context, conn *sql.DB) {
	t.Helper()

	execStaffLifecycleSQL(t, ctx, conn, `
		INSERT INTO organizations (id, name, gstin)
		VALUES
			($1, 'Staff Lifecycle Org', '29ABCDE1234F1S1'),
			($2, 'Other Staff Lifecycle Org', '29ABCDE1234F1S2')
	`, staffLifecycleOrgID, staffLifecycleOtherOrgID)
	execStaffLifecycleSQL(t, ctx, conn, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES
			($1, $2, 'Staff Lifecycle Outlet A', 'Bengaluru', '29ABCDE1234F1S1', 'KA'),
			($3, $2, 'Staff Lifecycle Outlet B', 'Bengaluru', '29ABCDE1234F1S1', 'KA'),
			($4, $5, 'Other Staff Lifecycle Outlet', 'Mysuru', '29ABCDE1234F1S2', 'KA')
	`, staffLifecycleOutletAID, staffLifecycleOrgID, staffLifecycleOutletBID, staffLifecycleOtherOutlet, staffLifecycleOtherOrgID)
	execStaffLifecycleSQL(t, ctx, conn, `
		INSERT INTO users (id, org_id, role, email, password_hash, status)
		VALUES
			($1, $2, 'OWNER', 'staff-lifecycle-owner@example.test', 'owner-hash', 'ACTIVE'),
			($3, $4, 'OWNER', 'staff-lifecycle-other@example.test', 'other-owner-hash', 'ACTIVE')
	`, staffLifecycleOwnerID, staffLifecycleOrgID, staffLifecycleOtherOwner, staffLifecycleOtherOrgID)
}

func cleanupStaffLifecycleFixtures(t *testing.T, ctx context.Context, conn *sql.DB) {
	t.Helper()

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin staff lifecycle cleanup: %v", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()
	if _, err := tx.ExecContext(ctx, `SET LOCAL app.audit_maintenance = 'on'`); err != nil {
		t.Fatalf("enable staff lifecycle audit cleanup: %v", err)
	}

	for _, query := range []string{
		`DELETE FROM audit_events WHERE org_id IN ('1d000000-0000-0000-0000-000000000001', '1d000000-0000-0000-0000-000000000002')`,
		`DELETE FROM staff_outlet_history WHERE org_id IN ('1d000000-0000-0000-0000-000000000001', '1d000000-0000-0000-0000-000000000002')`,
		`DELETE FROM staff WHERE org_id IN ('1d000000-0000-0000-0000-000000000001', '1d000000-0000-0000-0000-000000000002')`,
		`DELETE FROM users WHERE org_id IN ('1d000000-0000-0000-0000-000000000001', '1d000000-0000-0000-0000-000000000002')`,
		`DELETE FROM outlets WHERE org_id IN ('1d000000-0000-0000-0000-000000000001', '1d000000-0000-0000-0000-000000000002')`,
		`DELETE FROM organizations WHERE id IN ('1d000000-0000-0000-0000-000000000001', '1d000000-0000-0000-0000-000000000002')`,
	} {
		if _, err := tx.ExecContext(ctx, query); err != nil {
			t.Fatalf("execute staff lifecycle cleanup SQL: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit staff lifecycle cleanup: %v", err)
	}
}

func assertOpenStaffHistoryCount(t *testing.T, ctx context.Context, conn *sql.DB, staffID string, want int) {
	t.Helper()

	var got int
	if err := conn.QueryRowContext(ctx, `
		SELECT count(*)
		FROM staff_outlet_history
		WHERE org_id = $1
			AND staff_id = $2
			AND to_ts IS NULL
	`, staffLifecycleOrgID, staffID).Scan(&got); err != nil {
		t.Fatalf("load open staff history count: %v", err)
	}
	if got != want {
		t.Fatalf("open staff history count = %d, want %d", got, want)
	}
}

func assertStaffLifecycleAuditActions(t *testing.T, ctx context.Context, conn *sql.DB, staffID string) {
	t.Helper()

	rows, err := conn.QueryContext(ctx, `
		SELECT action
		FROM audit_events
		WHERE org_id = $1
			AND actor_user_id = $2
			AND target_type = 'staff'
			AND target_id = $3
			AND request_id = 'staff-lifecycle-test'
		ORDER BY created_at, action
	`, staffLifecycleOrgID, staffLifecycleOwnerID, staffID)
	if err != nil {
		t.Fatalf("load staff lifecycle audit actions: %v", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			t.Fatalf("close staff lifecycle audit action rows: %v", err)
		}
	}()

	got := map[string]int{}
	for rows.Next() {
		var action string
		if err := rows.Scan(&action); err != nil {
			t.Fatalf("scan staff lifecycle audit action: %v", err)
		}
		got[action]++
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate staff lifecycle audit actions: %v", err)
	}

	for _, action := range []string{
		staffCreatedAuditAction,
		staffTransferredAuditAction,
		staffDeactivatedAuditAction,
		staffReactivatedAuditAction,
	} {
		if got[action] != 1 {
			t.Fatalf("audit action %s count = %d, want 1; all actions=%v", action, got[action], got)
		}
	}
}

func execStaffLifecycleSQL(t *testing.T, ctx context.Context, conn *sql.DB, query string, args ...any) {
	t.Helper()

	if _, err := conn.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("execute staff lifecycle SQL: %v", err)
	}
}
