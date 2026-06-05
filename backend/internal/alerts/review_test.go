package alerts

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

	_ "github.com/jackc/pgx/v5/stdlib"

	"novotron/backend/internal/auth"
	"novotron/backend/internal/db"
)

func TestReviewAlertUpdatesStatusAndPrecision(t *testing.T) {
	adminDSN := os.Getenv("DATABASE_URL")
	if adminDSN == "" {
		t.Skip("DATABASE_URL is not set")
	}
	appDSN := os.Getenv("APP_DATABASE_URL")
	if appDSN == "" {
		t.Skip("APP_DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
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
	if !alertReviewSchemaReady(t, ctx, adminConn) {
		t.Skip("alert review schema is not migrated")
	}

	fixture := seedAlertEvidenceFixture(t, ctx, adminConn)
	userID := seedAlertReviewOwner(t, ctx, adminConn, fixture.OrgID)

	database, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer database.Close()

	alertID := createAlertQueryFixtureAlert(t, ctx, database, fixture)

	tokenService := newAlertQueryTokenService(t)
	router := alertQueryTestRouter(database, tokenService)
	ownerToken := issueAlertQueryTokenForUser(t, tokenService, fixture.OrgID, userID, auth.RoleOwner)

	response := postAlertReview(t, router, ownerToken, alertID, map[string]any{
		"decision": "useful",
		"note":     "Confirmed with bill timeline.",
	}, http.StatusOK)

	if response.Alert.ID != alertID || response.Alert.Status != "USEFUL" {
		t.Fatalf("reviewed alert = %+v, want ID %s status USEFUL", response.Alert, alertID)
	}
	if response.Alert.ReviewedBy == nil || *response.Alert.ReviewedBy != userID {
		t.Fatalf("reviewed_by = %v, want %s", response.Alert.ReviewedBy, userID)
	}
	if response.Alert.ReviewedAt == nil {
		t.Fatal("reviewed_at was not set")
	}
	if response.Alert.ReviewNote == nil || *response.Alert.ReviewNote != "Confirmed with bill timeline." {
		t.Fatalf("review_note = %v", response.Alert.ReviewNote)
	}
	if response.Precision == nil {
		t.Fatal("precision was not returned")
	}
	if response.Precision.RuleKey != "post_payment_edit" || response.Precision.ReviewedCount != 1 || response.Precision.UsefulCount != 1 {
		t.Fatalf("precision = %+v, want one useful post_payment_edit review", response.Precision)
	}
	assertAlertReviewPersisted(t, ctx, adminConn, fixture.OrgID, alertID, userID)
	assertAlertRulePrecision(t, ctx, adminConn, fixture.OrgID, "post_payment_edit", 1, 1, 1)
}

func TestReviewAlertNeedsFollowupCanCreateTask(t *testing.T) {
	adminDSN := os.Getenv("DATABASE_URL")
	if adminDSN == "" {
		t.Skip("DATABASE_URL is not set")
	}
	appDSN := os.Getenv("APP_DATABASE_URL")
	if appDSN == "" {
		t.Skip("APP_DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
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
	if !alertReviewSchemaReady(t, ctx, adminConn) {
		t.Skip("alert review schema is not migrated")
	}

	fixture := seedAlertEvidenceFixture(t, ctx, adminConn)
	userID := seedAlertReviewOwner(t, ctx, adminConn, fixture.OrgID)

	database, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer database.Close()

	alertID := createAlertQueryFixtureAlert(t, ctx, database, fixture)

	tokenService := newAlertQueryTokenService(t)
	router := alertQueryTestRouter(database, tokenService)
	ownerToken := issueAlertQueryTokenForUser(t, tokenService, fixture.OrgID, userID, auth.RoleOwner)

	dueAt := time.Date(2026, time.June, 7, 10, 0, 0, 0, time.UTC)
	response := postAlertReview(t, router, ownerToken, alertID, map[string]any{
		"decision": "needs_followup",
		"note":     "Ask manager to verify cash drawer.",
		"task": map[string]any{
			"assignee_staff_id": fixture.StaffID,
			"title":             "Verify cash drawer",
			"detail":            "Check the register against the alert evidence.",
			"due_at":            dueAt.Format(time.RFC3339),
		},
	}, http.StatusOK)

	if response.Alert.Status != "NEEDS_FOLLOWUP" {
		t.Fatalf("reviewed status = %q, want NEEDS_FOLLOWUP", response.Alert.Status)
	}
	if response.Task == nil {
		t.Fatal("task was not returned")
	}
	if response.Task.AlertID != alertID || response.Task.AssigneeStaffID != fixture.StaffID || response.Task.Status != "OPEN" {
		t.Fatalf("task = %+v, want linked OPEN task assigned to %s", response.Task, fixture.StaffID)
	}
	if response.Task.DueAt == nil || !response.Task.DueAt.Equal(dueAt) {
		t.Fatalf("task due_at = %v, want %s", response.Task.DueAt, dueAt)
	}
	assertAlertReviewTaskPersisted(t, ctx, adminConn, fixture.OrgID, alertID, fixture.StaffID)
}

func TestReviewAlertRejectsInvalidOrHiddenRequests(t *testing.T) {
	adminDSN := os.Getenv("DATABASE_URL")
	if adminDSN == "" {
		t.Skip("DATABASE_URL is not set")
	}
	appDSN := os.Getenv("APP_DATABASE_URL")
	if appDSN == "" {
		t.Skip("APP_DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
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
	if !alertReviewSchemaReady(t, ctx, adminConn) {
		t.Skip("alert review schema is not migrated")
	}

	fixture := seedAlertEvidenceFixture(t, ctx, adminConn)
	userID := seedAlertReviewOwner(t, ctx, adminConn, fixture.OrgID)

	database, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer database.Close()

	alertID := createAlertQueryFixtureAlert(t, ctx, database, fixture)

	tokenService := newAlertQueryTokenService(t)
	router := alertQueryTestRouter(database, tokenService)
	ownerToken := issueAlertQueryTokenForUser(t, tokenService, fixture.OrgID, userID, auth.RoleOwner)
	postAlertReview(t, router, ownerToken, alertID, map[string]any{"decision": "maybe"}, http.StatusBadRequest)

	managerToken := issueAlertQueryTokenForUser(t, tokenService, fixture.OrgID, userID, auth.RoleManager)
	postAlertReview(t, router, managerToken, alertID, map[string]any{"decision": "resolved"}, http.StatusForbidden)

	otherOrgID := randomAlertTestUUID(t)
	otherUserID := randomAlertTestUUID(t)
	otherOrgToken := issueAlertQueryTokenForUser(t, tokenService, otherOrgID, otherUserID, auth.RoleOwner)
	postAlertReview(t, router, otherOrgToken, alertID, map[string]any{"decision": "resolved"}, http.StatusNotFound)
}

func TestNormalizeReviewAlertRequest(t *testing.T) {
	request, err := normalizeReviewAlertRequest(ReviewAlertRequest{
		Decision: "false-alarm",
		Note:     "  reviewed  ",
	})
	if err != nil {
		t.Fatalf("normalize review request: %v", err)
	}
	if request.Decision != "FALSE_ALARM" || request.Note != "reviewed" {
		t.Fatalf("normalized request = %+v", request)
	}

	if _, err := normalizeReviewAlertRequest(ReviewAlertRequest{Decision: "useful", Task: &ReviewAlertTaskRequest{AssigneeStaffID: randomAlertTestUUID(t)}}); err == nil {
		t.Fatal("task on non-followup decision accepted")
	}
	if _, err := normalizeReviewAlertRequest(ReviewAlertRequest{Decision: "needs_followup", Task: &ReviewAlertTaskRequest{AssigneeStaffID: "bad"}}); err == nil {
		t.Fatal("invalid task assignee accepted")
	}
}

func alertReviewSchemaReady(t *testing.T, ctx context.Context, conn *sql.DB) bool {
	t.Helper()

	var migrated bool
	if err := conn.QueryRowContext(ctx, `
		SELECT to_regclass('public.alerts') IS NOT NULL
			AND to_regclass('public.tasks') IS NOT NULL
			AND to_regclass('public.rule_precision') IS NOT NULL
			AND EXISTS (
				SELECT 1
				FROM information_schema.columns
				WHERE table_schema = 'public'
				  AND table_name = 'alerts'
				  AND column_name = 'review_note'
			)
			AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'novotron_app')
	`).Scan(&migrated); err != nil {
		t.Fatalf("check alert review schema state: %v", err)
	}

	return migrated
}

func seedAlertReviewOwner(t *testing.T, ctx context.Context, conn *sql.DB, orgID string) string {
	t.Helper()

	userID := randomAlertTestUUID(t)
	execAlertEvidenceSQL(t, ctx, conn, `
		INSERT INTO users (id, org_id, role, email, password_hash, status)
		VALUES ($1, $2, 'OWNER', $3, 'hashed-password', 'ACTIVE')
	`, userID, orgID, "owner-"+userID+"@example.test")

	return userID
}

func issueAlertQueryTokenForUser(t *testing.T, service *auth.TokenService, orgID string, userID string, role string) string {
	t.Helper()

	token, err := service.IssueAccessToken(auth.Principal{
		UserID: userID,
		OrgID:  orgID,
		Role:   role,
	})
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}

	return token
}

func postAlertReview(t *testing.T, handler http.Handler, token string, alertID string, payload any, wantStatus int) AlertReviewResponse {
	t.Helper()

	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal review payload: %v", err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/alerts/"+alertID+"/review", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(rec, req)
	if rec.Code != wantStatus {
		t.Fatalf("review status = %d, want %d; body=%s", rec.Code, wantStatus, rec.Body.String())
	}
	if wantStatus != http.StatusOK {
		return AlertReviewResponse{}
	}

	var response AlertReviewResponse
	if err := json.NewDecoder(rec.Body).Decode(&response); err != nil {
		t.Fatalf("decode alert review response: %v", err)
	}

	return response
}

func assertAlertReviewPersisted(t *testing.T, ctx context.Context, conn *sql.DB, orgID string, alertID string, userID string) {
	t.Helper()

	var status string
	var reviewedBy string
	var reviewedAt time.Time
	var note string
	if err := conn.QueryRowContext(ctx, `
		SELECT status, reviewed_by::text, reviewed_at, review_note
		FROM alerts
		WHERE org_id = $1
		  AND id = $2
	`, orgID, alertID).Scan(&status, &reviewedBy, &reviewedAt, &note); err != nil {
		t.Fatalf("load reviewed alert: %v", err)
	}
	if status != "USEFUL" || reviewedBy != userID || reviewedAt.IsZero() || note != "Confirmed with bill timeline." {
		t.Fatalf("reviewed alert status/by/at/note = %q/%q/%s/%q", status, reviewedBy, reviewedAt, note)
	}
}

func assertAlertRulePrecision(t *testing.T, ctx context.Context, conn *sql.DB, orgID string, ruleKey string, wantReviewed int, wantUseful int, wantPrecision float64) {
	t.Helper()

	var reviewed int
	var useful int
	var precision float64
	if err := conn.QueryRowContext(ctx, `
		SELECT reviewed_count, useful_count, precision::double precision
		FROM rule_precision
		WHERE org_id = $1
		  AND rule_key = $2
	`, orgID, ruleKey).Scan(&reviewed, &useful, &precision); err != nil {
		t.Fatalf("load rule precision: %v", err)
	}
	if reviewed != wantReviewed || useful != wantUseful || precision != wantPrecision {
		t.Fatalf("rule precision = reviewed %d useful %d precision %.6f, want %d/%d/%.6f", reviewed, useful, precision, wantReviewed, wantUseful, wantPrecision)
	}
}

func assertAlertReviewTaskPersisted(t *testing.T, ctx context.Context, conn *sql.DB, orgID string, alertID string, staffID string) {
	t.Helper()

	var count int
	if err := conn.QueryRowContext(ctx, `
		SELECT count(*)
		FROM tasks
		WHERE org_id = $1
		  AND alert_id = $2
		  AND assignee_staff_id = $3
		  AND status = 'OPEN'
		  AND title = 'Verify cash drawer'
	`, orgID, alertID, staffID).Scan(&count); err != nil {
		t.Fatalf("count alert review task: %v", err)
	}
	if count != 1 {
		t.Fatalf("alert review task count = %d, want 1", count)
	}
}
